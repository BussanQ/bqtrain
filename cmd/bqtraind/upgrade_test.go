package main

import (
	"slices"
	"testing"

	"bqtrain/internal/workbench"
)

func TestServiceUpdateFlags(t *testing.T) {
	options := workbench.Options{
		Listen:     "127.0.0.1:8110",
		PublicURL:  "https://example.invalid",
		AllowTools: true,
		Cert:       "trusted filename.pem",
		Key:        "relative.key",
		AutoStart:  true,
	}
	want := []string{
		"-listen",
		options.Listen,
		"-origin",
		options.PublicURL,
		"-tls-cert",
		options.Cert,
		"-tls-key",
		options.Key,
		"-allow-remote-tools",
	}
	if got := listenerArgs(options); !slices.Equal(got, want) {
		t.Fatal(got)
	}
	if got := listenerArgs(workbench.Options{Listen: ":0", AllowHTTP: true}); !slices.Equal(
		got,
		[]string{"-listen", ":0", "-allow-http-lan"},
	) {
		t.Fatal(got)
	}
}
