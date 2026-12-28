package native

import (
	"net/http/httptest"
	"os"
	"runtime"
	"testing"
	"time"

	"bqtrain/internal/hostenv"
)

func TestPrivateTrainingSelection(t *testing.T) {
	s := testService(t)
	r := httptest.NewRequest("POST", "/", nil)
	s.SaveTraining = func(py, key string) error { return hostenv.Config{Python: py, TrainingBackend: key}.Save(s.root) }
	m := M{"confirmed": true, "action": "activate", "choice": "training-99"}
	for _, flags := range [][2]bool{{true, false}, {false, true}, {true, true}} {
		if _, e := s.trainingEnvironment(WithClientLocation(r, flags[0], flags[1]), m); e != noAccess {
			t.Fatal("client mismatch", e)
		}
	}
	flavor := s.training.device
	if _, e := hostenv.ResolveTrainingFlavor(flavor); e != nil {
		t.Skip("no matching packaged environment")
	}
	dir := join(s.root, "envs", "training-99")
	bin := join(dir, "bin")
	name := "python"
	if runtime.GOOS == "windows" {
		bin = join(dir, "Scripts")
		name = "python.exe"
	}
	if e := os.MkdirAll(bin, 0700); e != nil {
		t.Fatal(e)
	}
	py := join(bin, name)
	if e := os.WriteFile(py, []byte("fixture"), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(join(dir, "bqtraining"), []byte(flavor), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := s.trainingEnvironment(r, m); e != nil {
		t.Fatal(e)
	}
	deadline := time.Now().Add(3 * time.Second)
	for s.Busy() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond * 5)
	}
	status := agentAPI(t, s, "GET", "settings/training-environment", nil, 200)
	if status["current"] != py || status["selected"] != py || obj(status["job"])["state"] != "completed" {
		t.Fatal(status)
	}
}
