// bqtraind runs the embedded Vue application and Go services without Wails.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"bqtrain/frontend"
	"bqtrain/internal/agentcli"
	"bqtrain/internal/hostenv"
	"bqtrain/internal/native"
	"bqtrain/internal/workbench"
)

func clientCommand(name string, args []string) error {
	if name == "agents" {
		return agentcli.List(os.Stdout)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if name == "agent-tool" {
		return agentcli.RunTool(ctx, os.Stdin, os.Stdout)
	}
	root, e := hostenv.Root()
	if e != nil {
		return e
	}
	self, e := os.Executable()
	if e != nil {
		return e
	}
	runner := agentcli.Runner{Binary: self, StateRoot: root, In: os.Stdin, Out: os.Stdout, Err: os.Stderr}
	runner.Start = func(ctx context.Context, opt agentcli.Options) (agentcli.Target, func(), error) {
		return native.StartClientModel(ctx, root, opt, func(line string) { log.Print(hostenv.SafeLine(line)) })
	}
	return runner.Run(ctx, args)
}
func run() error {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "version", "-version", "--version":
			fmt.Println("bqtraind", hostenv.AppVersion)
			return nil
		case "agents", "agent-tool", "start":
			return clientCommand(os.Args[1], os.Args[2:])
		}
	}
	var opt workbench.Options
	workspaceHome := flag.String("home", "", "工作区绝对目录，默认读取 BQTRAIN_HOME")
	flag.StringVar(&opt.Listen, "listen", "127.0.0.1:8110", "工作台 IP 与端口，端口为 0 时自动分配")
	flag.StringVar(&opt.PublicURL, "origin", "", "受信任的外部 HTTPS 源，如 https://train.example.org")
	flag.StringVar(&opt.Cert, "tls-cert", "", "TLS 证书链文件")
	flag.StringVar(&opt.Key, "tls-key", "", "TLS 私钥文件")
	flag.BoolVar(&opt.AllowHTTP, "allow-http-lan", false, "显式允许局域网明文 HTTP，登录与数据将以明文传输")
	flag.BoolVar(&opt.AllowTools, "allow-remote-tools", false, "允许远程属主会话管理主机工具、文件和训练")
	tunnel := flag.Bool("tunnel", false, "以 cloudflared 启动临时 HTTPS 链接，需已有属主密码")
	reset := flag.Bool("reset-owner", false, "作废属主密码并签发新设置码")
	alias := flag.String("owner", "", "首次设置或重置时使用的登录名")
	installer := flag.String("install-training", "", "先安装独立训练环境再启动，可选 auto、mlx、cuda、cuda128、rocm、xpu、cpu")
	flag.Parse()
	if *workspaceHome != "" {
		if e := os.Setenv("BQTRAIN_HOME", *workspaceHome); e != nil {
			return e
		}
	}
	root, e := hostenv.Root()
	if e != nil {
		return e
	}
	cfg, e := hostenv.Load(root)
	if e != nil {
		return e
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if requested := *installer; requested != "" {
		lock, err := hostenv.LockWorkspace(root)
		if err != nil {
			return err
		}
		err = hostenv.InstallAndSelect(
			ctx,
			root,
			requested,
			func(line string) { log.Print(hostenv.SafeLine(line)) },
			func(py, backend string) error {
				cfg.Python, cfg.TrainingBackend = py, backend
				return cfg.Save(root)
			},
		)
		_ = lock.Close()
		if err != nil {
			return err
		}
		cfg, e = hostenv.Load(root)
		if e != nil {
			return e
		}
	}
	b, e := workbench.Open(ctx, root, cfg, frontend.Assets(), func(line string) { log.Print(hostenv.SafeLine(line)) })
	if e != nil {
		return e
	}
	defer b.Close()
	b.RequestShutdown = stop
	upgrade := make(chan hostenv.ApplicationInstall, 1)
	b.RequestUpgrade = func(installation hostenv.ApplicationInstall) bool {
		select {
		case upgrade <- installation:
			return true
		default:
			return false
		}
	}
	ready, e := b.Owner.LoginEnabled(native.OwnerID)
	if e != nil {
		return e
	}
	b.Start()
	url, e := b.Listen(opt)
	if e != nil {
		return e
	}
	if !ready || *reset {
		login, e := b.Owner.IssueSetup(native.OwnerID, *alias)
		if e != nil {
			return e
		}
		fmt.Fprintf(os.Stderr, "属主登录名 %s\n一次性设置码 %s （20 分钟内有效，请妥善保管）\n", login["alias"], login["code"])
	}
	if *tunnel {
		if err := b.StartTemporaryLink(opt.AllowTools); err != nil {
			return err
		}
	}
	fmt.Fprintf(os.Stderr, "BQTrain 网页工作台 %s\n", url)
	<-ctx.Done()
	b.Close()
	select {
	case installation := <-upgrade:
		stop()
		return switchService(installation, opt)
	default:
		return nil
	}
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}
