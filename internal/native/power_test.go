package native

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"
)

func TestKeepAwakeLifecycle(t *testing.T) {
	s := testService(t)
	held, created := 0, 0
	var done chan struct{}
	s.power.acquire = func(context.Context) (powerLease, error) {
		held++
		created++
		done = make(chan struct{})
		return powerLease{release: func() { held-- }, done: done}, nil
	}
	const path = "settings/keep-awake"
	if state := agentAPI(t, s, "GET", path, nil, 200); state["enabled"] != false || state["active"] != false ||
		created != 0 {
		t.Fatal(state)
	}
	for range 2 {
		state := agentAPI(t, s, "PUT", path, M{"enabled": true}, 200)
		if state["active"] != true || state["enabled"] != true || created != 1 {
			t.Fatal(state)
		}
	}
	close(done)
	if state := agentAPI(t, s, "GET", path, nil, 200); state["active"] != false || str(state, "problem") == "" ||
		held != 0 {
		t.Fatal(state, held)
	}
	s.restorePower()
	if held != 1 || created != 2 {
		t.Fatal(held, created)
	}
	req := WithClientLocation(httptest.NewRequest("PUT", "/api/"+path, nil), false, true)
	if _, e := s.powerSettings(req, M{"enabled": false}); !errors.Is(e, noAccess) {
		t.Fatal(e)
	}
	if held != 1 {
		t.Fatal("remote modified state")
	}
	agentAPI(t, s, "PUT", path, M{"enabled": false}, 200)
	if held != 0 {
		t.Fatal("released incorrectly")
	}
	s.power.acquire = func(context.Context) (powerLease, error) { return powerLease{}, errors.New("fixture unavailable") }
	agentAPI(t, s, "PUT", path, M{"enabled": true}, 400)
	if s.get(powerSetting, false) != false {
		t.Fatal("persisted failed setting")
	}
}
