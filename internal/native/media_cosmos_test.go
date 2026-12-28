package native

import (
	"os"
	"testing"
)

func TestCosmosScope(t *testing.T) {
	s := testService(t)
	if got := agentAPI(t, s, "GET", cosmosBase, nil, 200); got["ready"] != false || len(list(got["models"])) != 2 {
		t.Fatal(got)
	}
	agentAPI(t, s, "POST", cosmosBase+"/install", M{"version": "0.3.2", "confirmed": false}, 400)
	g := guardRepos[0]
	x := manifest{}
	for _, n := range append([]string{"aegis/no.bin", "video_content_safety_filter/other.pt", "run.py", "blocklist/inject.py"}, g.required...) {
		x.Siblings = append(x.Siblings, file{Name: n})
	}
	names, e := g.files(x)
	if e != nil || len(names) != len(g.required) {
		t.Fatal(names, e)
	}
}
func TestCosmosAddon(t *testing.T) {
	if os.Getenv("BQTRAIN_COSMOS_TEST") != "1" {
		t.Skip("opt-in install to disposable addon overlay")
	}
	t.Setenv("HOME", t.TempDir())
	s := testService(t)
	if got := agentAPI(t, s, "POST", cosmosBase+"/install", M{"version": "0.3.2", "confirmed": true}, 200); got["installed"] != true {
		t.Fatal(got)
	}
	if got := agentAPI(t, s, "GET", cosmosBase, nil, 200); got["installed"] != true || got["ready"] != false {
		t.Fatal(got)
	}
	for _, g := range guardRepos {
		m := agentAPI(t, s, "POST", cosmosBase+"/plan", M{"id": g.id}, 200)
		if num(m, "bytes") < 1<<20 {
			t.Fatal("no weights in guard plan")
		}
		t.Log(g.name, m["revision"], num(m, "bytes"), len(list(m["files"])))
	}
}
