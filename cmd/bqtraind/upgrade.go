package main

import (
	"context"

	"bqtrain/internal/hostenv"
	"bqtrain/internal/workbench"
)

// Carry only listener settings. One-shot flags (password reset, installer,
// and temporary public tunnel) must never be replayed on upgrade.
func listenerArgs(o workbench.Options) []string {
	args := []string{"-listen", o.Listen}
	for _, entry := range [][2]string{{"-origin", o.PublicURL}, {"-tls-cert", o.Cert}, {"-tls-key", o.Key}} {
		if entry[1] != "" {
			args = append(args, entry[:]...)
		}
	}
	if o.AllowHTTP {
		args = append(args, "-allow-http-lan")
	}
	if o.AllowTools {
		args = append(args, "-allow-remote-tools")
	}
	return args
}
func switchService(installation hostenv.ApplicationInstall, o workbench.Options) error {
	if e := installation.Verify(context.Background()); e != nil {
		return e
	}
	return startSuccessor(installation.Executable, listenerArgs(o))
}
