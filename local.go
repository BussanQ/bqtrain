package main

import (
	"context"
	"errors"
	"net/http"
	"time"

	"bqtrain/internal/gateway"
	"bqtrain/internal/hostenv"
	"bqtrain/internal/native"
)

var errWorkspaceOwner = errors.New("无法确认旧工作区归属，请恢复原有 local.key 或使用新的 BQTRAIN_HOME")

type localSession struct {
	native      *native.Service
	ownerLocked bool
}

func (a *App) startLocal(ctx context.Context, root string, cfg hostenv.Config) (*localSession, error) {
	if hostenv.WorkspaceLocked(root) {
		return nil, errWorkspaceOwner
	}
	l := &localSession{}
	n, err := native.New(ctx, root, cfg, a.log)
	if err != nil {
		return nil, err
	}
	l.native = n
	n.OwnerActive = func() bool {
		a.mu.Lock()
		defer a.mu.Unlock()
		return a.local == l && a.state.Phase == "running" && !l.ownerLocked
	}
	n.SaveLlamaDir = func(path string) error {
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.local != l || a.state.Phase != "running" || l.ownerLocked {
			return errWorkspaceOwner
		}
		cfg := a.state.Config
		cfg.LlamaDir = path
		if err := cfg.Save(root); err != nil {
			return err
		}
		a.state.Config = cfg
		return nil
	}
	n.StartScheduler(n.OwnerActive)
	gate, err := gateway.OpenLocal(func(w http.ResponseWriter, r *http.Request) {
		if !n.OwnerActive() {
			http.Error(w, errWorkspaceOwner.Error(), http.StatusUnauthorized)
			return
		}
		if !n.Handle(w, r) {
			http.NotFound(w, r)
		}
	})
	if err != nil {
		n.Close()
		return nil, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if ctx.Err() == nil {
		a.local = l
		a.gate = gate
		a.state.Base = gate.Base
		a.state.Phase = "running"
		a.state.Started = time.Now().Unix()
	} else {
		gate.Close()
	}
	return l, nil
}
func (l *localSession) close() { l.native.Close() }
