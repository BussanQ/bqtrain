package workbench

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"bqtrain/internal/native"
)

func TestTurnReauthentication(t *testing.T) {
	b := testApp(t, t.TempDir())
	setup, e := b.Owner.IssueSetup(native.OwnerID, "Admin")
	if e != nil {
		t.Fatal(e)
	}
	const password = "test password owner"
	a, e := b.Owner.SignIn("Admin", password, field(setup, "code"))
	if e != nil {
		t.Fatal(e)
	}
	r := httptest.NewRequest("POST", "/api/access/tool-permit", nil)
	if !b.verifyTurnOwner(r, a, password) || b.verifyTurnOwner(r, a, "bad") ||
		b.verifyTurnOwner(r, native.Identity{ID: "member"}, password) {
		t.Fatal("owner confirmation")
	}
	a.Version++
	if b.verifyTurnOwner(r, a, password) {
		t.Fatal("stale identity")
	}
	for _, remote := range []bool{false, true} {
		req := httptest.NewRequest(
			"POST",
			"/api/access/tool-permit",
			strings.NewReader(`{"confirmed":true,"mode":"full","password":"test password owner","request":{}}`),
		)
		req.Header.Set("Content-Type", "application/json")
		req = req.WithContext(context.WithValue(req.Context(), accessKey{}, webAccess{remote: remote}))
		out := httptest.NewRecorder()
		b.dispatch(out, req, a, false)
		if out.Code != 403 || strings.Contains(out.Body.String(), password) {
			t.Fatal("invalid access response", out.Code)
		}
	}
}
