package native

import (
	"os"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestToolOutputLimit(t *testing.T) {
	t.Setenv(toolLimitEnv, "")
	s := testService(t)
	const api = "settings/tool-result-limit"
	if n := num(agentAPI(t, s, "GET", api, nil, 200), "max_chars"); n != defaultToolChars {
		t.Fatal(n)
	}
	agentAPI(t, s, "PUT", api, M{"max_chars": 150.9}, 400)
	agentAPI(t, s, "PUT", api, M{"max_chars": 65536}, 200)
	if n, locked := s.toolCharLimit(true); locked || n != defaultToolChars {
		t.Fatal(n)
	}
	if n, locked := s.toolCharLimit(false); locked || n != 65536 {
		t.Fatal(n)
	}
	t.Setenv(toolLimitEnv, "256")
	if n, locked := s.toolCharLimit(true); !locked || n != 256 {
		t.Fatal(n)
	}
	agentAPI(t, s, "PUT", api, M{"max_chars": 300}, 400)
	if got := agentAPI(t, s, "GET", api, nil, 200); got["locked_by_environment"] != true || num(got, "max_chars") != 256 {
		t.Fatal(got)
	}
}

func TestToolOutputFiles(t *testing.T) {
	root, e := os.OpenRoot(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer root.Close()
	const maxN = 128
	for _, values := range []struct {
		size     int
		truncate bool
	}{{maxN, false}, {maxN + 1, false}, {scratchLimit/3 + 1, true}} {
		buf := gitBuffer{left: scratchLimit}
		buf.Write([]byte(strings.Repeat("汉", values.size)))
		preview, e := codeOutput(root, &buf, nil, maxN)
		if e != nil || utf8.RuneCountInString(preview) != maxN || !utf8.ValidString(preview) {
			t.Fatal(e, preview)
		}
		if values.size <= maxN {
			if preview != buf.String() {
				t.Fatal(preview)
			}
			continue
		}
		_, tail, ok := strings.Cut(preview, "tool-output-")
		name, _, end := strings.Cut(tail, ".txt")
		if !ok || !end {
			t.Fatal(preview)
		}
		saved, _ := scratchRead(root, "tool-output-"+name+".txt")
		if len(saved.data) > scratchLimit || !utf8.Valid(saved.data) ||
			!strings.HasPrefix(string(saved.data), strings.Repeat("汉", maxN)) {
			t.Fatal(len(saved.data))
		}
		if strings.Contains(string(saved.data), "4 MiB") != values.truncate {
			t.Fatal("overflow marker")
		}
	}
}
