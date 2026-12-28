package main

import (
	"context"
	"time"

	"bqtrain/frontend"
	"bqtrain/internal/workbench"

	"bqtrain/internal/gateway"
	"bqtrain/internal/hostenv"
	"bqtrain/internal/native"
)

var errWorkspaceOwner = workbench.ErrOwner

type localSession struct {
	native      *native.Service
	bench       *workbench.Workbench
	ownerLocked bool
}

func (a *App) startLocal(ctx context.Context, root string, cfg hostenv.Config) (*localSession, error) {
	b, err := workbench.Open(ctx, root, cfg, frontend.Assets(), a.log)
	if err != nil {
		return nil, err
	}
	b.ConfirmTurn = func(mode string) bool {
		warning := a.label("只为本轮自动批准所选工具。系统沙盒保持开启。联网工具和 MCP 可能向外发送数据。")
		switch mode {
		case "software":
			warning = a.label("本轮 Python 和终端将在系统沙盒外运行，每条命令仍会询问。命令可以访问本机账号的文件和网络。")
		case "full":
			warning = a.label("完全访问会让模型在系统沙盒外自动执行本轮命令。它可读取、删除或外发账号能访问的文件。恶意提示可能造成数据丢失或泄露。")
		case "automatic":
		default:
			return false
		}
		approved, e := a.Confirm(warning, a.label("确认本轮工具权限"))
		return e == nil && approved
	}
	n := b.Owner
	n.SaveTraining = nil
	l := &localSession{native: n, bench: b}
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
	b.Start()
	gate, err := gateway.OpenLocalAt(b.Desktop, a.desktopPort())
	if err != nil {
		b.Close()
		return nil, err
	}
	if err := b.AutoStart(); err != nil {
		a.log("网页服务启动失败: " + err.Error())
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
func (l *localSession) close() { l.bench.Close() }
