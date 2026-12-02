// Command uci_hub runs one of the two profiles: shell or gateway. The former
// node profile is gone: a gateway with an engine path configured is a compute
// server, and one without it is a pure router.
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
	case "gateway":
		runGateway(ctx, os.Args[2:], log)
	case "node":
		fmt.Fprintln(os.Stderr, "the node profile was removed: run 'uci_hub gateway' with [engine] engine_path set")
		os.Exit(2)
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
  uci_hub shell   [--config shell.toml] [--addr ws://HOST:PORT] [--token TOKEN]
  uci_hub gateway [--config gateway.toml] [--listen HOST:PORT] [--state PATH]
  uci_hub version

profiles:
  shell    stdio UCI <-> uci_net client; load it in a chess GUI as an engine
  gateway  console + admin API + WS uci_net; with [engine] engine_path it also
           spawns real engines, without it it only routes to downstream peers

Transport is WebSocket only. A bare host:port is accepted and treated as
ws://host:port.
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
		fmt.Fprintln(os.Stderr, "  run: uci_shell init --addr ws://127.0.0.1:11717 [--token TOKEN]")
		fmt.Fprintln(os.Stderr, "  or:  uci_hub shell --addr HOST:PORT")
		os.Exit(2)
	}
	if err := shell.Run(ctx, cfg, os.Stdin, os.Stdout, os.Stderr); err != nil && ctx.Err() == nil {
		fatal(log, err)
	}
}

func runGateway(ctx context.Context, args []string, log *slog.Logger) {
	fs := flag.NewFlagSet("gateway", flag.ExitOnError)
	configPath := fs.String("config", "", "path to gateway.toml")
	listen := fs.String("listen", "", "listen address")
	state := fs.String("state", "", "admin state file (default: derived from the config path)")
	enginePath := fs.String("engine-path", "", "local UCI engine binary (enables compute)")
	upstream := fs.String("upstream", "", "upstream gateway URL to register with")
	_ = fs.Parse(args)

	path := config.ResolveGatewayConfig(*configPath)
	cfg, err := config.LoadGateway(path)
	if err != nil {
		fatal(log, err)
	}
	if *listen != "" {
		cfg.Listen = *listen
	}
	if *enginePath != "" {
		cfg.Engine.Path = *enginePath
	}
	if *upstream != "" {
		cfg.Upstream.URL = *upstream
	}
	statePath := *state
	if statePath == "" {
		statePath = config.DefaultStatePath(path)
	}
	srv, err := gateway.NewWithState(cfg, log, statePath)
	if err != nil {
		fatal(log, err)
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
