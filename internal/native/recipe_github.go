package native

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"slices"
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

var githubSeedColumns = []string{
	"item_type",
	"repo",
	"number",
	"title",
	"body",
	"state",
	"author",
	"created_at",
	"closed_at",
	"url",
	"labels",
	"comments",
}

type githubReader struct {
	get    func(*http.Request) (*http.Response, error)
	token  string
	emit   func(M)
	status M
	wait   func(context.Context, time.Duration) error
}

func (j *recipeJob) seedProgress(info M) {
	j.mu.Lock()
	defer j.mu.Unlock()
	prior := str(j.sourceProgress, "status")
	j.sourceProgress = maps.Clone(info)
	next := str(info, "status")
	if next != prior || next == "rate_limited" {
		j.event(str(info, "message"))
	}
}
func (g *githubReader) publish(status, message string) {
	g.status["status"] = status
	g.status["message"] = message
	if g.emit != nil {
		g.emit(maps.Clone(g.status))
	}
}

func githubRetry(response *http.Response, now time.Time, attempt int) (time.Duration, bool) {
	code := response.StatusCode
	if code != http.StatusForbidden && code != http.StatusTooManyRequests {
		return 0, false
	}
	retry := response.Header.Get("Retry-After")
	if seconds, e := strconv.ParseInt(retry, 10, 32); e == nil && seconds >= 0 {
		return max(time.Second, time.Duration(seconds)*time.Second), true
	}
	if date, e := http.ParseTime(retry); e == nil {
		return max(time.Second, date.Sub(now)), true
	}
	if response.Header.Get("X-RateLimit-Remaining") == "0" {
		if epoch, e := strconv.ParseInt(response.Header.Get("X-RateLimit-Reset"), 10, 64); e == nil {
			return max(time.Second, time.Unix(epoch, 0).Add(time.Second).Sub(now)), true
		}
	}
	raw, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
	if code == 429 || strings.Contains(strings.ToLower(string(raw)), "rate limit") {
		return time.Minute << min(attempt, 4), true
	}
	return 0, false
}

// Only send the GitHub token to the fixed API origin. All comment URLs are
// built from checked repository names and integer issue numbers.
func (g *githubReader) page(ctx context.Context, route string, count, page int) ([]M, error) {
	query := fmt.Sprintf("?per_page=%d&page=%d", count, page)
	if strings.HasSuffix(route, "/issues") || strings.HasSuffix(route, "/pulls") {
		query += "&state=all"
	}
	for attempt := 0; ; attempt++ {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		delete(g.status, "retry_at")
		g.status["page"] = page
		g.publish("fetching", "正在读取 GitHub 数据")
		timed, cancel := context.WithTimeout(ctx, 45*time.Second)
		req, err := http.NewRequestWithContext(timed, "GET", "https://api.github.com/repos/"+route+query, nil)
		if err != nil {
			cancel()
			return nil, err
		}
		req.Header.Set("Accept", "application/vnd.github+json")
		if g.token != "" {
			req.Header.Set("Authorization", "Bearer "+g.token)
		}
		response, e := g.get(req)
		if e != nil {
			cancel()
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, errors.New("无法连接 GitHub")
		}
		if n, e := strconv.Atoi(response.Header.Get("X-RateLimit-Remaining")); e == nil {
			g.status["rate_remaining"] = n
		}
		g.status["requests"] = num(g.status, "requests") + 1
		if response.StatusCode == 200 {
			var items []M
			e = json.NewDecoder(io.LimitReader(response.Body, 16<<20)).Decode(&items)
			response.Body.Close()
			cancel()
			if e != nil {
				return nil, errors.New("无法读取 GitHub 数据，请缩小采集范围")
			}
			return items, nil
		}
		now := time.Now()
		delay, limited := githubRetry(response, now, attempt)
		response.Body.Close()
		cancel()
		if !limited {
			return nil, fmt.Errorf("GitHub 返回 HTTP %d，请检查仓库和访问权限", response.StatusCode)
		}
		if attempt >= 4 {
			return nil, errors.New("GitHub 多次返回限流，请稍后重试")
		}
		g.status["retry_at"] = now.Add(delay).UnixMilli()
		g.publish("rate_limited", "等待 GitHub 恢复请求额度")
		if g.wait != nil {
			if e = g.wait(ctx, delay); e != nil {
				return nil, e
			}
		} else {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(delay):
			}
		}
	}
}

func (g *githubReader) seeds(ctx context.Context, src M, want int) (result []M, err error) {
	g.status = M{"provider": "github", "fetched": 0, "comments_fetched": 0, "requests": 0}
	defer func() {
		delete(g.status, "retry_at")
		switch {
		case ctx.Err() != nil:
			g.publish("cancelled", "已取消 GitHub 采集")
		case err != nil:
			g.publish("failed", "GitHub 采集未完成")
		default:
			g.publish("completed", "GitHub 采集完成")
		}
	}()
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
	total := len(list(src["repos"])) * len(list(src["item_types"])) * perType
	if want > 0 {
		total = min(total, want)
	}
	g.status["target"] = total
	for _, entry := range list(src["repos"]) {
		repo, _ := entry.(string)
		if !validRepo(repo) {
			return nil, errors.New("GitHub 仓库应为 owner/repo")
		}
		for _, kind := range list(src["item_types"]) {
			collection, _ := kind.(string)
			if !slices.Contains([]string{"commits", "pulls", "issues"}, collection) {
				return nil, errors.New("无效的 GitHub 条目类型")
			}
			g.status["repo"], g.status["resource"] = repo, collection
			added := 0
			pageSize := min(100, perType)
			if want > 0 {
				pageSize = min(pageSize, want)
			}
			for page := 1; added < perType && page <= 200; page++ {
				items, e := g.page(ctx, repo+"/"+collection, pageSize, page)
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
					row := M{
						"item_type":  strings.TrimSuffix(collection, "s"),
						"repo":       repo,
						"number":     strconv.Itoa(num(item, "number")),
						"title":      str(item, "title"),
						"body":       str(item, "body"),
						"state":      str(item, "state"),
						"url":        str(item, "html_url"),
						"author":     str(obj(item["user"]), "login"),
						"created_at": str(item, "created_at"),
						"closed_at":  str(item, "closed_at"),
						"comments":   "",
						"labels":     labels,
					}
					if kind == "commits" {
						commit := obj(item["commit"])
						title, body, _ := strings.Cut(str(commit, "message"), "\n")
						row["number"], row["title"], row["body"] = str(item, "sha"), title, strings.TrimSpace(body)
						row["author"], row["created_at"] = str(
							obj(commit["author"]),
							"name",
						), str(
							obj(commit["author"]),
							"date",
						)
					} else if src["include_comments"] != false && comments > 0 && item["comments"] != float64(0) {
						var lines []string
						for n := 1; len(lines) < comments; n++ {
							limit := min(100, comments)
							batch, e := g.page(ctx, repo+"/issues/"+str(row, "number")+"/comments", limit, n)
							if e != nil {
								return nil, e
							}
							for _, comment := range batch {
								g.status["comments_fetched"] = num(g.status, "comments_fetched") + 1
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
					g.status["fetched"] = len(out)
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
