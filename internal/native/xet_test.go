package native

import (
	"context"
	"os"
	"slices"
	"testing"
	"time"
)

func TestXetPublicFixture(t *testing.T) {
	if os.Getenv("BQTRAIN_XET_TEST") != "1" {
		t.Skip("public Xet test fixture, no credentials")
	}
	t.Setenv("HF_HUB_OFFLINE", "0")
	s := testService(t)
	o := modelOrigin{repo: "hf-internal-testing/tiny-random-bert", source: "huggingface", endpoint: recipeHub}
	if ready, reason := s.xetReady(); !ready {
		t.Fatal(reason)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	manifest, err := o.manifest(ctx)
	if err != nil {
		t.Fatal(err)
	}
	idx := slices.IndexFunc(manifest.Siblings, func(f file) bool { return f.Name == "onnx/model.onnx" })
	if idx < 0 {
		t.Fatal("missing test artifact")
	}
	f := manifest.Siblings[idx]
	if f.Size < 1 || f.Size > 2<<20 || !hashRE.MatchString(f.LFS.SHA256) {
		t.Fatal("tiny fixture changed")
	}
	root, e := os.OpenRoot(s.root)
	if e != nil {
		t.Fatal(e)
	}
	defer root.Close()
	if e = cacheDir(root, join("tiny", ".bq-part")); e != nil {
		t.Fatal(e)
	}
	d := &download{owner: "hub", repo: o.repo, source: o.source, transport: "xet"}
	if e = s.fetchFile(ctx, d, root, o.endpoint, "", manifest.SHA, "tiny", f); e != nil {
		t.Fatal(e)
	}
	if !d.xetUsed || d.bytes != f.Size || d.xetFallback {
		t.Fatal(d.status())
	}
	fd, e := root.Open(join("tiny", "snapshots", manifest.SHA, f.Name))
	if e != nil {
		t.Fatal(e)
	}
	defer fd.Close()
	if e = verify(ctx, fd, f); e != nil {
		t.Fatal(e)
	}
	t.Log("Xet verified", f.Size)
}
