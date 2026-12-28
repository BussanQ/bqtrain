package native

import (
	"strings"
	"testing"
)

func TestEngineDiagnosticLines(t *testing.T) {
	var lines []string
	s := Service{Diagnostic: func(key, text string) {
		if key != "engine" {
			t.Fatal(key)
		}
		lines = append(lines, text)
	}}
	out := s.engineLog(&server{engine: "mock", key: "unlisted-value"})
	for _, chunk := range []string{"ready\nunlisted-", "value\nAuthori", "zation: unmasked-would-be-bad\n", strings.Repeat("a", 17000), "overflow-tail\n", "last part"} {
		out.Write([]byte(chunk))
	}
	out.flush()
	if len(lines) != 5 || !strings.Contains(out.message(), "last part") {
		t.Fatal(lines)
	}
	for _, hidden := range []string{"unlisted", "value", "unmasked", "overflow-tail"} {
		if strings.Contains(strings.Join(lines, " ")+out.message(), hidden) {
			t.Fatal("sensitive content", hidden)
		}
	}
}
