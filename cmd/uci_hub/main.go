// Command uci_hub runs one of the three profiles: shell, node, gateway.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"uci_hub/internal/config"
	"uci_hub/internal/gateway"
	"uci_hub/internal/node"
	"uci_hub/internal/protocol"
	"uci_hub/internal/shell"
)

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	switch os.Args[1] {
	case "shell":
		runShell(ctx, os.Args[2:], log)
	case "node":
		runNode(ctx, os.Args[2:], log)
	case "gateway":
		runGateway(ctx, os.Args[2:], log)
	case "version", "-v", "--version":
		fmt.Println(protocol.Agent + " (" + protocol.Version + ")")
	case "help", "-h", "--help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "unknown profile %q\n\n", os.Args[1])
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprintf(os.Stderr, `uci_hub — cloud UCI engine platform

usage:
  uci_hub shell   [--config shell.toml] [--addr HOST:PORT] [--token TOKEN]
  uci_hub node    [--config node.toml] [--listen HOST:PORT]
  uci_hub gateway [--config gateway.toml] [--listen HOST:PORT]
  uci_hub version

profiles:
  shell    stdio UCI <-> uci_net client; load it in a chess GUI as an engine
  node     uci_net server backed by a real UCI engine process
  gateway  uci_net server with sessions, resume, scheduling and billing

The shell's --addr overrides shell.toml and $UCI_HUB_ADDR, so a Gateway can
launch a shell per session pointing at a chunk of compute.
`)
}

func runShell(ctx context.Context, args []string, log *slog.Logger) {
	fs := flag.NewFlagSet("shell", flag.ExitOnError)
	configPath := fs.String("config", "", "path to shell.toml")
	addr := fs.String("addr", "", "downstream uci_net address (overrides config and $UCI_HUB_ADDR)")
	token := fs.String("token", "", "bearer token")
	_ = fs.Parse(args)

	cfg, err := config.LoadShell(config.ResolveShellConfig(*configPath))
	if err != nil {
		fatal(log, err)
	}
	if *addr != "" {
		cfg.Addr = *addr
	}
	if *token != "" {
		cfg.Token = *token
	}
	if cfg.Addr == "" {
		fmt.Fprintln(os.Stderr, "uci_hub shell: no server address configured")
		fmt.Fprintln(os.Stderr, "  run: uci_shell init --addr ws://gateway:11717 [--token TOKEN]")
		fmt.Fprintln(os.Stderr, "  or:  uci_hub shell --addr HOST:PORT")
		os.Exit(2)
	}
	if err := shell.Run(ctx, cfg, os.Stdin, os.Stdout, os.Stderr); err != nil && ctx.Err() == nil {
		fatal(log, err)
	}
}

func runNode(ctx context.Context, args []string, log *slog.Logger) {
	fs := flag.NewFlagSet("node", flag.ExitOnError)
	configPath := fs.String("config", "", "path to node.toml")
	listen := fs.String("listen", "", "listen address")
	_ = fs.Parse(args)

	cfg, err := config.LoadNode(*configPath)
	if err != nil {
		fatal(log, err)
	}
	if *listen != "" {
		cfg.Listen = *listen
	}
	srv, err := node.New(cfg, nil, log)
	if err != nil {
		fatal(log, err)
	}
	if err := srv.ListenAndServe(ctx); err != nil {
		fatal(log, err)
	}
	_ = srv.Close()
}

func runGateway(ctx context.Context, args []string, log *slog.Logger) {
	fs := flag.NewFlagSet("gateway", flag.ExitOnError)
	configPath := fs.String("config", "", "path to gateway.toml")
	listen := fs.String("listen", "", "uci_net listen address")
	webListen := fs.String("web-listen", "", "HTTP web UI + WS listen address (e.g. 0.0.0.0:8080)")
	_ = fs.Parse(args)

	cfg, err := config.LoadGateway(*configPath)
	if err != nil {
		fatal(log, err)
	}
	if *listen != "" {
		cfg.Listen = *listen
	}
	if *webListen != "" {
		cfg.WebListen = *webListen
	}
	srv, err := gateway.New(cfg, nil, log)
	if err != nil {
		fatal(log, err)
	}
	if cfg.WebListen != "" {
		go func() {
			log.Info("gateway web UI", "addr", cfg.WebListen)
			if err := srv.ServeHTTP(ctx, cfg.WebListen); err != nil && ctx.Err() == nil {
				log.Error("web listener failed", "err", err)
			}
		}()
	}
	if err := srv.ListenAndServe(ctx); err != nil {
		fatal(log, err)
	}
	_ = srv.Close()
}

func fatal(log *slog.Logger, err error) {
	log.Error("fatal", "err", err)
	os.Exit(1)
}
