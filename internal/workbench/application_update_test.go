package workbench

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"bqtrain/internal/hostenv"
	"bqtrain/internal/native"
)

func TestApplicationUpdateWorkflow(t *testing.T) {
	b := testApp(t, t.TempDir())
	u := &b.updates
	checks := 0
	u.lookup = func(context.Context) (hostenv.ApplicationRelease, error) {
		checks++
		return hostenv.ApplicationRelease{Tag: "v6.0.0", Newer: true}, nil
	}
	if e := b.queryRelease(t.Context(), true, false); e != nil || checks != 0 {
		t.Fatal("unexpected automatic network probe")
	}
	if e := b.changeUpdate(true, M{"action": "preferences", "interval": "daily"}); e != nil {
		t.Fatal(e)
	}
	for range 2 {
		if e := b.queryRelease(t.Context(), true, false); e != nil {
			t.Fatal(e)
		}
	}
	if checks != 1 || b.Owner.ReleasePreferences(false).Interval != "off" {
		t.Fatal("frequency or component isolation")
	}
	if e := b.changeUpdate(true, M{"action": "skip", "tag": "v6.0.0"}); e != nil ||
		b.Owner.ReleasePreferences(true).Ignored != "v6.0.0" {
		t.Fatal(e)
	}
	if e := b.changeUpdate(true, M{"action": "undo"}); e != nil || b.Owner.ReleasePreferences(true).Ignored != "" {
		t.Fatal(e)
	}
	u.pkg = &hostenv.ApplicationPackage{Name: "test", Desktop: true, Tag: "v6.0.0", SHA256: "fixture", Size: 100}
	started := make(chan struct{})
	u.stage = func(ctx context.Context, p hostenv.ApplicationPackage, root string, progress hostenv.ApplicationProgress) (hostenv.ApplicationInstall, error) {
		progress("downloading", 52, 100)
		close(started)
		<-ctx.Done()
		return hostenv.ApplicationInstall{}, ctx.Err()
	}
	for _, m := range []M{{"action": "install", "tag": "v6.0.0", "sha256": "fixture"}, {"action": "install", "tag": "v6.0.1", "confirmed": true, "sha256": "fixture"}, {"action": "install", "tag": "v6.0.0", "confirmed": true, "sha256": "stale"}} {
		if e := b.changeUpdate(true, m); !errors.Is(e, updateConflict) {
			t.Fatal("stale update", m, e)
		}
	}
	start := M{"action": "install", "tag": "v6.0.0", "sha256": "fixture", "confirmed": true}
	if e := b.changeUpdate(true, start); e != nil {
		t.Fatal(e)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("not started")
	}
	if !b.Busy() || b.updateSnapshot(true)["done"] != int64(52) {
		t.Fatal("missing progress")
	}
	if e := b.changeUpdate(true, start); e == nil {
		t.Fatal("duplicate download")
	}
	if e := b.changeUpdate(true, M{"action": "cancel", "tag": "old"}); e == nil {
		t.Fatal("cancelled wrong release")
	}
	if e := b.changeUpdate(true, M{"action": "cancel", "tag": "v6.0.0"}); e != nil {
		t.Fatal(e)
	}
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline) && b.Busy(); {
		time.Sleep(time.Millisecond)
	}
	if status := b.updateSnapshot(true); status["phase"] != "cancelled" || status["running"] == true {
		t.Fatal(status)
	}
	if _, e := b.InstalledApplication(t.Context(), "v6.0.0", true); e == nil {
		t.Fatal("no verified package")
	}
}

func TestApplicationUpdateGate(t *testing.T) {
	b := testApp(t, t.TempDir())
	for _, row := range []struct {
		owner, desktop, remote bool
		want                   int
	}{
		{true, true, false, 200}, {false, true, false, 403}, {true, true, true, 403}, {true, false, false, 403},
	} {
		r := httptest.NewRequest("POST", "/api/access/application", strings.NewReader(`{"action":"due"}`))
		r.Header.Set("Content-Type", "application/json")
		r = r.WithContext(context.WithValue(r.Context(), accessKey{}, webAccess{remote: row.remote}))
		w := httptest.NewRecorder()
		b.dispatch(w, r, native.Identity{Owner: row.owner, ID: native.OwnerID}, row.desktop)
		if w.Code != row.want {
			t.Fatal(w.Code, w.Body.String())
		}
	}
}
