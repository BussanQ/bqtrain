package workbench

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"bqtrain/internal/native"
)

func (b *Workbench) dispatch(w http.ResponseWriter, r *http.Request, a native.Identity, desktop bool) {
	p := r.URL.Path
	policy := access(r)
	limited := policy.limited && a.Owner
	if r.Method == "GET" {
		switch p {
		case "/api/session":
			reply(w, 200, M{"user": a, "desktop": desktop, "restricted": limited, "remote": policy.remote})
			return
		case "/api/session/state":
			copy := a
			if limited {
				copy.Owner = false
			}
			reply(w, 200, b.state(copy))
			return
		case "/api/capabilities":
			reply(
				w,
				200,
				M{
					"platform":        runtime.GOOS,
					"arch":            runtime.GOARCH,
					"desktop":         desktop,
					"owner":           a.Owner,
					"fileDialogs":     desktop,
					"serverPaths":     a.Owner && !limited,
					"manageAccounts":  a.Owner && !limited,
					"manageListener":  desktop,
					"shutdown":        !policy.remote && a.Owner && !limited && b.RequestShutdown != nil,
					"training":        !limited,
					"memberWorkspace": !a.Owner,
				},
			)
			return
		}
	}
	if limited {
		b.Owner.RestrictedRequest(w, r)
		return
	}
	if strings.HasPrefix(p, "/api/access/") {
		if !a.Owner {
			fail(w, 403, errors.New("仅属主可管理访问权限"))
			return
		}
		switch p {
		case "/api/access/application":
			b.applicationUpdate(w, r, a, desktop)
			return
		case "/api/access/tool-permit":
			b.permitToolTurn(w, native.WithClientLocation(r, desktop, policy.remote), a, desktop)
			return
		case "/api/access/shutdown":
			if r.Method != "POST" || desktop || policy.remote || b.RequestShutdown == nil {
				fail(w, 403, errors.New("仅限服务本机属主会话"))
				return
			}
			data, e := read(r, 2048)
			if e != nil || data["confirmed"] != true {
				fail(w, 400, errors.New("请确认要停止独立服务"))
				return
			}
			if b.Busy() && data["interrupt_tasks"] != true {
				fail(w, 409, errors.New("当前仍有任务在运行，请确认是否中断"))
				return
			}
			reply(w, 200, M{"stopping": true})
			_ = http.NewResponseController(w).Flush()
			b.RequestShutdown()
			return
		case "/api/access/tunnel":
			b.manageTunnel(w, r, !policy.remote)
			return
		case "/api/access/previews":
			b.preview(w, r)
			return
		case "/api/access/folder":
			if r.Method == "POST" {
				data, e := read(r, 8192)
				if e != nil {
					fail(w, 400, e)
					return
				}
				lease, e := b.Owner.GrantFolder(field(data, "path"))
				if e != nil {
					fail(w, 400, e)
					return
				}
				reply(w, 200, M{"lease": lease})
				return
			}
		case "/api/access/diagnostics", "/api/access/diagnostics.zip":
			b.diagnostics(w, r, strings.HasSuffix(p, ".zip"))
			return
		case "/api/access/logs":
			if r.Method == "GET" {
				b.logMu.Lock()
				logs := append([]string{}, b.logs...)
				b.logMu.Unlock()
				reply(w, 200, M{"lines": logs})
				return
			}
		case "/api/access/web":
			b.webSettings(w, r, desktop)
			return
		case "/api/access/logins":
			if r.Method == "GET" {
				logins, e := b.Owner.Logins()
				if e != nil {
					fail(w, 500, e)
					return
				}
				reply(w, 200, M{"logins": logins, "sessions": b.sessions.list()})
				return
			}
		case "/api/access/setup", "/api/access/disable", "/api/access/revoke":
			if r.Method == "POST" {
				m, err := read(r, 4096)
				if err != nil {
					fail(w, 400, err)
					return
				}
				id := field(m, "id")
				result := M{"ok": true}
				switch p {
				case "/api/access/setup":
					if id == native.OwnerID && !desktop {
						fail(w, 403, errors.New("属主设置码只能在本机签发"))
						return
					}
					result, err = b.Owner.IssueSetup(id, field(m, "alias"))
					if err == nil {
						b.sessions.revokeID(id)
					}
				case "/api/access/disable":
					if id == "" {
						fail(w, 400, errors.New("未指定成员"))
						return
					}
					err = b.Owner.DisableLogin(id)
					if err == nil {
						b.sessions.revokeID(id)
						b.releaseMember(id, false)
					}
				case "/api/access/revoke":
					b.sessions.revoke(field(m, "session"))
				}
				if err != nil {
					fail(w, 400, err)
					return
				}
				reply(w, 200, result)
				return
			}
		}
		http.NotFound(w, r)
		return
	}
	svc, e := b.workspace(a)
	if e != nil {
		fail(w, 500, errors.New("无法打开此账号的工作区"))
		return
	}
	if p == "/api/credentials/seal" && r.Method == "POST" {
		value, e := read(r, 65536)
		if e != nil {
			fail(w, 400, e)
			return
		}
		sealed, e := svc.EncryptCredential(field(value, "value"))
		if e != nil {
			fail(w, 400, e)
			return
		}
		reply(w, 200, M{"sealed": sealed})
		return
	}
	if !a.Owner {
		svc.MemberRequest(w, r, a)
		return
	}
	prefix := "/api/auth/accounts/"
	accountID := strings.TrimPrefix(p, prefix)
	accountEdit := strings.HasPrefix(p, prefix) && len(accountID) == 48 && filepath.IsLocal(accountID) &&
		filepath.Base(accountID) == accountID &&
		(r.Method == "PATCH" || r.Method == "DELETE")
	existed := false
	if accountEdit {
		existed, _ = svc.HasMember(accountID)
	}
	if !svc.Handle(w, native.WithClientLocation(r, desktop, policy.remote)) {
		http.NotFound(w, r)
	}
	if accountEdit && existed {
		if !svc.MemberEnabled(accountID) {
			b.sessions.revokeID(accountID)
			present, err := svc.HasMember(accountID)
			b.releaseMember(accountID, r.Method == "DELETE" && err == nil && !present)
		} else if svc.MemberWorkspaceEnabled(accountID) {
			if _, err := b.workspace(native.Identity{ID: accountID}); err != nil {
				b.log("未能启动已启用的成员任务：" + err.Error())
			}
		}
	}
}

func (b *Workbench) releaseMember(id string, retire bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	if svc := b.members[id]; svc != nil {
		svc.Close()
		delete(b.members, id)
	}
	if !retire {
		return
	}
	accounts := filepath.Join(b.root, "accounts")
	if st, err := os.Lstat(accounts); err != nil || !st.IsDir() {
		return
	}
	dir, err := os.OpenRoot(accounts)
	if err != nil {
		b.log("未能打开用户目录：" + err.Error())
		return
	}
	defer dir.Close()
	if err = dir.Rename(id, ".retired-"+time.Now().UTC().Format("20060102-150405")+"-"+id); err != nil &&
		!os.IsNotExist(err) {
		b.log("账号已撤销，原目录未能移入归档：" + err.Error())
	}
}
