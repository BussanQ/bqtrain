package native

import (
	"bytes"
	"fmt"
	"strings"

	"bqtrain/internal/hostenv"
)

// Engine writes can split in the middle of a key. Only publish complete
// lines, and drop oversized lines instead of printing a secret fragment.
type engineOutput struct {
	name, key string
	sink      func(string, string)
	partial   []byte
	recent    []string
	overflow  bool
}

func (s *Service) engineLog(srv *server) *engineOutput {
	return &engineOutput{name: srv.engine, key: srv.key, sink: s.Diagnostic}
}
func (t *engineOutput) Write(b []byte) (int, error) {
	total := len(b)
	for len(b) > 0 {
		part, rest, end := bytes.Cut(b, []byte{'\n'})
		if !t.overflow && len(t.partial)+len(part) <= 16384 {
			t.partial = append(t.partial, part...)
		} else {
			t.overflow = true
		}
		if end {
			t.flush()
		}
		b = rest
	}
	return total, nil
}
func (t *engineOutput) flush() {
	line := string(t.partial)
	if t.overflow {
		line = "[已省略过长的引擎日志]"
	}
	if t.key != "" {
		line = strings.ReplaceAll(line, t.key, "***")
	}
	if safe := hostenv.SafeLine(line); safe != "" {
		t.recent = append(t.recent, safe)
		if len(t.recent) > 4 {
			t.recent = t.recent[1:]
		}
		if t.sink != nil {
			t.sink("engine", "["+t.name+"] "+safe)
		}
	}
	t.overflow = false
	t.partial = t.partial[:0]
}

func (t *engineOutput) message() string { return strings.Join(t.recent, "\n") }

func (s *Service) workerLog(op string, rank int, text string) {
	if s.Diagnostic == nil || s.member != nil {
		return
	}
	stream := "training"
	switch op {
	case "export", "compress", "compression-probe":
		stream = "export"
	case "render",
		"transcribe",
		"media-convert",
		"upscale",
		"transfer",
		"voice",
		"audio",
		"image",
		"video",
		"segment",
		"diffusers",
		"speaker",
		"guard",
		"interpolate":
		stream = "media"
	}
	if line := hostenv.SafeLine(text); line != "" {
		s.Diagnostic(stream, fmt.Sprintf("[%s · %d] %s", op, rank, line))
	}
}
