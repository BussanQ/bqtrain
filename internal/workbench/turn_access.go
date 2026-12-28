package workbench

import (
	"errors"
	"net/http"

	"bqtrain/internal/native"
)

func (b *Workbench) permitToolTurn(w http.ResponseWriter, r *http.Request, a native.Identity, desktop bool) {
	if r.Method != "POST" || !a.Owner || a.ID != native.OwnerID || access(r).remote || access(r).limited {
		fail(w, 403, errors.New("仅限服务本机属主会话"))
		return
	}
	data, e := read(r, 8<<20)
	if e != nil || data["confirmed"] != true {
		fail(w, 400, errors.New("请明确确认本轮工具权限"))
		return
	}
	req, _ := data["request"].(M)
	mode := field(data, "mode")
	password := field(data, "password")
	delete(data, "password")
	result, e := b.Owner.GrantPersonalTurn(r.Context(), mode, req, func() bool {
		if desktop {
			return b.ConfirmTurn != nil && b.ConfirmTurn(mode)
		}
		return b.verifyTurnOwner(r, a, password)
	})
	if e != nil {
		fail(w, 403, e)
		return
	}
	reply(w, 200, result)
}

func (b *Workbench) verifyTurnOwner(r *http.Request, a native.Identity, password string) bool {
	if !a.Owner || a.ID != native.OwnerID || password == "" || r.Context().Err() != nil || access(r).remote ||
		!b.sessions.limit(r.RemoteAddr) {
		return false
	}
	select {
	case b.sessions.expensive <- struct{}{}:
		defer func() { <-b.sessions.expensive }()
	default:
		return false
	}
	signed, e := b.Owner.SignIn(a.Alias, password, "")
	return e == nil && signed.Owner && signed.ID == a.ID && signed.Version == a.Version
}
