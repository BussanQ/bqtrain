package native

import (
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
)

// Build the hosting site's review form. Never copy credentials into a URL,
// contact an origin while inspecting a project, or publish in the background.
func reviewURL(addr, base, branch string) string {
	if !safeGitURL(addr) || branch == "" || base == "" || base == branch {
		return ""
	}
	if !strings.Contains(addr, "://") {
		server, path, _ := strings.Cut(addr, ":")
		addr = "ssh://" + server + "/" + path
	}
	u, e := url.Parse(addr)
	if e != nil || u.Port() != "" {
		return ""
	}
	parts := strings.Split(strings.TrimSuffix(strings.Trim(u.Path, "/"), ".git"), "/")
	if len(parts) < 2 {
		return ""
	}
	for _, part := range parts {
		if part == "." || part == ".." || !projectGitRemote.MatchString(part) {
			return ""
		}
	}
	path := strings.Join(parts, "/")
	switch strings.ToLower(u.Hostname()) {
	case "github.com":
		if len(parts) != 2 {
			return ""
		}
		return "https://github.com/" + path + "/compare/" + url.PathEscape(
			base,
		) + "..." + url.PathEscape(
			branch,
		) + "?quick_pull=1"
	case "gitlab.com":
		params := url.Values{}
		params.Set("merge_request[source_branch]", branch)
		params.Set("merge_request[target_branch]", base)
		return "https://gitlab.com/" + path + "/-/merge_requests/new?" + params.Encode()
	}
	return ""
}

func (g *projectRepo) reviewState(state M, remote, target string) {
	if g.head == "" || g.branch == "" {
		return
	}
	prefix := "refs/remotes/" + remote + "/"
	alias := g.value("symbolic-ref", "--quiet", prefix+"HEAD")
	base := strings.TrimPrefix(alias, prefix)
	if base == "" || !g.validBranch(base) {
		for _, id := range []string{"main", "master"} {
			if g.value("rev-parse", "--verify", "--quiet", prefix+id) != "" {
				base = id
				break
			}
		}
	}
	if base == "" {
		base = "main"
	}
	state["mainBranch"] = base
	state["published"] = g.head == g.value("rev-parse", "--verify", "--quiet", prefix+g.branch)
	if link := reviewURL(target, base, g.branch); link != "" {
		state["reviewURL"] = link
	}
}

// The preview is the exact text the composer can send, with the same
// private/large-file exclusions as the bulk selector. It never invokes Git
// hooks, fetches a branch, or calls a provider.
func (g *projectRepo) draftSummary(m M) (M, error) {
	if str(m, "head") != g.head {
		return nil, errGitHead
	}
	paths, _, e := g.paths(m)
	if e != nil {
		return nil, e
	}
	if len(paths) > 200 {
		return nil, errors.New("请分批选择最多 200 个文件生成说明")
	}
	changes, args, e := g.changes("uncommitted", "")
	if e != nil {
		return nil, e
	}
	var summary strings.Builder
	excluded := 0
	cut := false
	for _, c := range changes {
		name, old := str(c, "path"), str(c, "oldPath")
		if !slices.Contains(paths, name) {
			continue
		}
		private, big := g.sensitive(name)
		if old != "" {
			a, b := g.sensitive(old)
			private = private || a
			big = big || b
		}
		if private || big {
			excluded++
			continue
		}
		if summary.Len() > 60<<10 {
			cut = true
			break
		}
		fmt.Fprintln(&summary, str(c, "status"), name)
		if m["includeDiff"] == true {
			patch, e := g.changeDiff(changes, slices.Clone(args), name)
			if e != nil {
				return nil, e
			}
			data := str(patch, "diff")
			if len(data) > 8192 {
				data = excerpt(data, 2048)
				cut = true
			}
			if patch["truncated"] == true {
				cut = true
			}
			if patch["binary"] != true {
				summary.WriteString(data)
				summary.WriteByte('\n')
			}
		}
	}
	if summary.Len() == 0 {
		return nil, errors.New("没有适合起草说明的常规变更")
	}
	return M{"text": summary.String(), "excluded": excluded, "truncated": cut}, nil
}
