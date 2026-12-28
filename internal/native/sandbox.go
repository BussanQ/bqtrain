package native

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"runtime"
	"strconv"

	"bqtrain/internal/isolate"
)

type clientLocation struct{ Desktop, Remote bool }
type locationKey struct{}

// The workbench adds this after session and origin validation. Browser input
// cannot impersonate the local desktop with a header or a JSON field.
func WithClientLocation(r *http.Request, desktop, remote bool) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), locationKey{}, clientLocation{desktop, remote}))
}
func location(ctx context.Context) clientLocation {
	client, _ := ctx.Value(locationKey{}).(clientLocation)
	return client
}

const sandboxKey = "bq_sandbox_limits"

func sandboxOptions(db reader) (isolate.Options, M, error) {
	opts := isolate.Default()
	stored := settingMap(db, sandboxKey)
	if e := json.Unmarshal([]byte(encode(stored)), &opts); e != nil {
		return opts, nil, e
	}
	locked := M{}
	for key, field := range map[string]*int{"memoryMiB": &opts.MemoryMiB, "fileMiB": &opts.FileMiB, "seconds": &opts.Seconds} {
		variable := "BQTRAIN_SANDBOX_" + map[string]string{"memoryMiB": "MEMORY_MIB", "fileMiB": "FILE_MIB", "seconds": "SECONDS"}[key]
		if raw, ok := os.LookupEnv(variable); ok {
			value, e := strconv.Atoi(raw)
			if e != nil {
				return opts, nil, fmt.Errorf("请检查环境变量 %s", variable)
			}
			*field = value
			locked[key] = variable
		}
	}
	return opts, locked, opts.Check()
}
func (s *Service) sandboxHTTP(r *http.Request, action string, m M) (any, error) {
	if !s.owner() || s.member != nil || r.Context().Value(limitedRemoteKey{}) == true {
		return nil, noAccess
	}
	if action == "trusted" {
		return s.trustedFolders(r, m)
	}
	local := !location(r.Context()).Remote
	opts, locked, e := sandboxOptions(s.db)
	if e != nil {
		return nil, e
	}
	result := M{
		"backend":  isolate.Backend(),
		"system":   runtime.GOOS,
		"tools":    s.cfg.Tools,
		"local":    local,
		"locked":   locked,
		"defaults": isolate.Default(),
	}
	result["hostTools"] = local && s.cfg.Tools && hostToolsAllowed()
	if runtime.GOOS == "windows" {
		_, e := isolate.CheckMXC(s.root)
		result["installed"] = e == nil
		result["canInstall"] = local && (runtime.GOARCH == "amd64" || runtime.GOARCH == "arm64")
	}
	switch r.Method + " " + action {
	case "GET ":
	case "PUT ":
		if !local {
			return nil, noAccess
		}
		next := opts
		if json.Unmarshal([]byte(encode(m["options"])), &next) != nil || next.Check() != nil {
			return nil, errors.New("请检查资源上限和平台设置")
		}
		if next.WindowsFallback && !opts.WindowsFallback && m["confirmFallback"] != true {
			return nil, noAccess
		}
		if locked["memoryMiB"] != nil {
			next.MemoryMiB = opts.MemoryMiB
		}
		if locked["fileMiB"] != nil {
			next.FileMiB = opts.FileMiB
		}
		if locked["seconds"] != nil {
			next.Seconds = opts.Seconds
		}
		if e = s.set(sandboxKey, next); e != nil {
			return nil, e
		}
		opts = next
		s.revoke("sandbox")
	case "POST probe":
		if !local || !s.cfg.Tools {
			return nil, noAccess
		}
		checks := []isolate.Probe{}
		for _, tool := range []string{"terminal", "python"} {
			checks = append(checks, isolate.ProbeTool(r.Context(), s.root, tool, opts))
		}
		result["checks"] = checks
	case "POST install":
		if !local || m["confirmed"] != true || result["canInstall"] != true {
			return nil, noAccess
		}
		if e = isolate.InstallMXC(r.Context(), s.root); e != nil {
			return nil, e
		}
		result["installed"] = true
	default:
		return nil, pass
	}
	result["options"] = opts
	return result, nil
}
