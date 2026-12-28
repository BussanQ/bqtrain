package native

import (
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

func TestReviewedModelCode(t *testing.T) {
	s := testService(t)
	dir := t.TempDir()
	save := func(name, text string) {
		t.Helper()
		if e := os.WriteFile(join(dir, name), []byte(text), 0600); e != nil {
			t.Fatal(e)
		}
	}
	save("config.json", `{"auto_map":{"AutoConfig":"sample.CustomConfig"}}`)
	save("sample.py", "class CustomConfig: pass\n")
	scan := func() M { return agentAPI(t, s, "POST", "models/remote-code-scan", M{"model_name": dir}, 200) }
	view := scan()
	if view["approvable"] != true {
		t.Fatal(view)
	}
	fingerprint := str(view, "fingerprint")
	grant := M{"model_name": dir, "trust_remote_code": true, "approved_remote_code_fingerprint": fingerprint}
	if s.trainingCode(grant) == nil {
		t.Fatal("scanning should not approve execution")
	}
	agentAPI(t, s, "POST", "models/remote-code-approval", M{"fingerprint": fingerprint, "confirm": true}, 200)
	if e := s.trainingCode(grant); e != nil {
		t.Fatal(e)
	}
	if _, e := s.workerReview("train", grant, ""); e != nil {
		t.Fatal(e)
	}
	if _, e := s.workerReview("train", M{"model_name": dir, "_code_review": M{}, "trust_remote_code": true}, ""); e == nil {
		t.Fatal("untyped grant accepted")
	}
	if s.checkCode(M{"trust_remote_code": true, "approved_remote_code_fingerprint": fingerprint}, dir+"/other") == nil {
		t.Fatal("wrong version")
	}
	agentAPI(t, s, "DELETE", "models/remote-code-approval", M{"fingerprint": fingerprint}, 200)
	if _, e := s.workerReview("train", grant, ""); e == nil {
		t.Fatal("revocation bypass")
	}
	save("sample.py", "class NewConfig: pass\n")
	if scan()["fingerprint"] == fingerprint {
		t.Fatal("changed code matched")
	}
	save("config.json", `{"auto_map":{"AutoConfig":"other/repo--sample.CustomConfig"}}`)
	if scan()["security_blocked"] != true {
		t.Fatal("cross-repo reference accepted")
	}
	save("config.json", `{"auto_map":{"AutoConfig":"sample.CustomConfig"}}`)
	key := str(scan(), "fingerprint")
	s.reviews.Lock()
	s.reviews.entries[key].expires = time.Now().Add(-time.Second)
	s.reviews.Unlock()
	if _, e := s.authorizeCode(httptest.NewRequest("POST", "/", nil), M{"fingerprint": key, "confirm": true}); e == nil {
		t.Fatal("expired review")
	}
}
