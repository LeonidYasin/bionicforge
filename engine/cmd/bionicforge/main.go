package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"bionicforge/internal/agent"
	"bionicforge/internal/config"
	"bionicforge/internal/memory"
	"bionicforge/internal/server"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "serve":
		runServe(os.Args[2:])
	case "ask":
		runAsk(os.Args[2:])
	case "version":
		fmt.Printf("%s v%s (%s)\n", config.AppName, config.AppVersion, config.PackageID)
	default:
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "Usage:")
	fmt.Fprintln(os.Stderr, "  bionicforge serve [--data-dir PATH] [--bind 127.0.0.1:8790] [--workspace PATH] [--variant NAME]")
	fmt.Fprintln(os.Stderr, "  bionicforge ask [--data-dir PATH] [--model MODEL] <prompt>")
	fmt.Fprintln(os.Stderr, "  bionicforge version")
}

func runServe(args []string) {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	dataDir := fs.String("data-dir", "", "App data directory")
	bindAddr := fs.String("bind", "", "HTTP listen address (default 127.0.0.1:8790)")
	workspace := fs.String("workspace", "", "Default workspace directory")
	variant := fs.String("variant", "bionic-arm64", "Build variant label")
	_ = fs.Parse(args)

	cfg, err := config.Load(*dataDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "config load error: %v\n", err)
		os.Exit(1)
	}
	if *bindAddr != "" {
		cfg.BindAddr = *bindAddr
	}
	if *workspace != "" {
		cfg.WorkspaceDir = *workspace
	}
	if cfg.ExtraPath != "" {
		_ = os.Setenv("PATH", cfg.ExtraPath+":"+os.Getenv("PATH"))
	}
	if raw := strings.TrimSpace(os.Getenv("BIONICFORGE_INSTALLED_VERSION")); raw != "" {
		if idx := strings.IndexByte(raw, ':'); idx > 0 {
			if code, err := strconv.ParseInt(strings.TrimSpace(raw[:idx]), 10, 64); err == nil {
				cfg.InstalledVersionCode = code
			}
			cfg.InstalledVersion = strings.TrimSpace(raw[idx+1:])
		} else if code, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64); err == nil {
			cfg.InstalledVersionCode = code
		}
	}
	_, _ = config.EnsureSSHKey(&cfg, false)
	_ = config.Save(cfg)

	store, err := memory.NewStore(cfg.DataDir, cfg.EmbedBaseURL)
	if err != nil {
		fmt.Fprintf(os.Stderr, "memory store error: %v\n", err)
		os.Exit(1)
	}
	store.SetBackupDir("/storage/emulated/0/Documents/BionicForgeBackup")

	srv := server.New(cfg, store, *variant)
	httpSrv := &http.Server{
		Addr:              cfg.BindAddr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 15 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		fmt.Printf("BionicForge listening on http://%s (workspace=%s)\n", cfg.BindAddr, cfg.WorkspaceDir)
		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			errCh <- err
		}
	}()

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)

	select {
	case err := <-errCh:
		fmt.Fprintf(os.Stderr, "server error: %v\n", err)
		os.Exit(1)
	case <-sigCh:
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(ctx)
	}
}

func runAsk(args []string) {
	fs := flag.NewFlagSet("ask", flag.ExitOnError)
	dataDir := fs.String("data-dir", "", "App data directory")
	model := fs.String("model", "auto", "Model selector (auto, pc/<id>, phone/<id>)")
	_ = fs.Parse(args)

	prompt := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if prompt == "" {
		fmt.Fprintln(os.Stderr, "error: prompt is required")
		os.Exit(2)
	}

	cfg, err := config.Load(*dataDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "config load error: %v\n", err)
		os.Exit(1)
	}
	store, err := memory.NewStore(cfg.DataDir, cfg.EmbedBaseURL)
	if err != nil {
		fmt.Fprintf(os.Stderr, "memory store error: %v\n", err)
		os.Exit(1)
	}
	store.SetBackupDir("/storage/emulated/0/Documents/BionicForgeBackup")

	sess := &memory.Session{Workspace: cfg.WorkspaceDir}
	err = agent.RunTurn(context.Background(), cfg, store, sess, prompt, nil, *model, map[string]bool{}, func(ev agent.Event) {
		switch ev.Type {
		case "meta":
			fmt.Fprintf(os.Stderr, "[%s · %s | ~%d/%d tok]\n", ev.Backend, ev.Model, ev.Tokens, ev.Window)
		case "content":
			fmt.Print(ev.Text)
		case "tool_start":
			fmt.Fprintf(os.Stderr, "\n[tool:%s] %s\n", ev.Tool, ev.Args)
		case "tool_end":
			fmt.Fprintf(os.Stderr, "[tool:%s done]\n", ev.Tool)
		case "error":
			fmt.Fprintf(os.Stderr, "\n[error] %s\n", ev.Text)
		}
	})
	fmt.Println()
	if err != nil {
		fmt.Fprintf(os.Stderr, "run error: %v\n", err)
		os.Exit(1)
	}
}
