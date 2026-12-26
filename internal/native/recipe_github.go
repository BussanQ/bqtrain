package native

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

func githubSeedToken() string {
	if token := strings.TrimSpace(os.Getenv("GH_TOKEN")); token != "" {
		return token
	}
	return strings.TrimSpace(os.Getenv("GITHUB_TOKEN"))
}

var githubSeedColumns = []string{"item_type", "repo", "number", "title", "body", "state", "author", "created_at", "closed_at", "url", "labels", "comments"}

// Use a fixed origin and construct comment paths from validated numeric IDs,
// never from an arbitrary redirect, URL in a response or an imported recipe.
func githubSeedPage(ctx context.Context, route string, count, page int) ([]M, error) {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	query := fmt.Sprintf("?per_page=%d&page=%d", count, page)
	if strings.HasSuffix(route, "/issues") || strings.HasSuffix(route, "/pulls") {
		query += "&state=all"
	}
	req, err := http.NewRequestWithContext(ctx, "GET", "https://api.github.com/repos/"+route+query, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	if token := githubSeedToken(); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := providerClient.Do(req)
	if err != nil {
		return nil, errors.New("无法连接 GitHub")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub 返回 HTTP %d，请检查访问权限和请求额度", res.StatusCode)
	}
	var values []M
	err = json.NewDecoder(io.LimitReader(res.Body, 16<<20)).Decode(&values)
	return values, err
}

func githubSeeds(ctx context.Context, src M, want int) ([]M, error) {
	out := []M{}
	budget := 128 << 20
	perType, comments := 100, 30
	if src["limit"] != nil {
		perType = num(src, "limit")
	}
	if src["max_comments_per_item"] != nil {
		comments = num(src, "max_comments_per_item")
	}
	if len(list(src["repos"])) > 100 {
		return nil, errors.New("一次最多读取 100 个 GitHub 仓库")
	}
	for _, entry := range list(src["repos"]) {
		repo, _ := entry.(string)
		if !validRepo(repo) {
			return nil, errors.New("GitHub 仓库应为 owner/repo")
		}
		for _, kind := range list(src["item_types"]) {
			collection := kind.(string)
			added := 0
			pageSize := min(100, perType)
			if want > 0 {
				pageSize = min(pageSize, want)
			}
			for page := 1; added < perType && page <= 200; page++ {
				items, e := githubSeedPage(ctx, repo+"/"+collection, pageSize, page)
				if e != nil {
					return nil, e
				}
				for _, item := range items {
					if kind == "issues" && item["pull_request"] != nil {
						continue
					}
					labels := []any{}
					for _, label := range list(item["labels"]) {
						labels = append(labels, str(obj(label), "name"))
					}
					row := M{"item_type": strings.TrimSuffix(collection, "s"), "repo": repo, "number": strconv.Itoa(num(item, "number")), "title": str(item, "title"), "body": str(item, "body"), "state": str(item, "state"), "url": str(item, "html_url"), "author": str(obj(item["user"]), "login"), "created_at": str(item, "created_at"), "closed_at": str(item, "closed_at"), "comments": "", "labels": labels}
					if kind == "commits" {
						commit := obj(item["commit"])
						title, body, _ := strings.Cut(str(commit, "message"), "\n")
						row["number"], row["title"], row["body"] = str(item, "sha"), title, strings.TrimSpace(body)
						row["author"], row["created_at"] = str(obj(commit["author"]), "name"), str(obj(commit["author"]), "date")
					} else if src["include_comments"] != false && comments > 0 && item["comments"] != float64(0) {
						var lines []string
						for n := 1; len(lines) < comments; n++ {
							limit := min(100, comments)
							batch, e := githubSeedPage(ctx, repo+"/issues/"+str(row, "number")+"/comments", limit, n)
							if e != nil {
								return nil, e
							}
							for _, comment := range batch {
								lines = append(lines, str(obj(comment["user"]), "login")+": "+str(comment, "body"))
								if len(lines) >= comments {
									break
								}
							}
							if len(batch) < limit {
								break
							}
						}
						row["comments"] = strings.Join(lines, "\n")
					}
					budget -= len(encode(row))
					if budget < 0 {
						return nil, documentTooLarge
					}
					out = append(out, row)
					if want > 0 && len(out) >= want {
						return out, nil
					}
					added++
					if added >= perType {
						break
					}
				}
				if len(items) < pageSize {
					break
				}
			}
		}
	}
	return out, nil
}
