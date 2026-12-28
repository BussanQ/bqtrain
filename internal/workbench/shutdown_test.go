package workbench

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"bqtrain/internal/native"
)

func TestStandaloneStopBoundary(t *testing.T) {
	b := testApp(t, t.TempDir())
	count := 0
	call := func(owner, desktop, remote, confirm bool, status int) {
		t.Helper()
		body := `{"confirmed":false}`
		if confirm {
			body = `{"confirmed":true}`
		}
		r := httptest.NewRequest("POST", "/api/access/shutdown", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r = r.WithContext(context.WithValue(r.Context(), accessKey{}, webAccess{remote: remote}))
		w := httptest.NewRecorder()
		b.dispatch(w, r, native.Identity{Owner: owner}, desktop)
		if w.Code != status {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	call(true, false, false, true, 403)
	b.RequestShutdown = func() { count++ }
	call(false, false, false, true, 403)
	call(true, true, false, true, 403)
	call(true, false, true, true, 403)
	call(true, false, false, false, 400)
	if count != 0 {
		t.Fatal("stop without local owner confirmation")
	}
	call(true, false, false, true, 200)
	if count != 1 {
		t.Fatal(count)
	}
}
