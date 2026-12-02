// Command uci_shell is the standalone Shell binary: UCI on stdio, uci_net
// (TCP or WebSocket) downward. A chess GUI loads it like an ordinary engine.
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
	"uci_hub/internal/protocol"
	"uci_hub/internal/shell"
)

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	fs := flag.NewFlagSet("uci_shell", flag.ExitOnError)
	configPath := fs.String("config", "", "path to shell.toml")
	addr := fs.String("addr", "", "downstream uci_net address, e.g. 127.0.0.1:1717 or ws://host:8080/ucinet")
	token := fs.String("token", "", "bearer token")
	version := fs.Bool("version", false, "print version")
	_ = fs.Parse(os.Args[1:])
	if *version {
		fmt.Println(protocol.Agent + " (" + protocol.Version + ")")
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg, err := config.LoadShell(*configPath)
	if err != nil {
		fatal(log, err)
	}
	if *addr != "" {
		cfg.Addr = *addr
	}
	if *token != "" {
		cfg.Token = *token
	}
	if err := shell.Run(ctx, cfg, os.Stdin, os.Stdout, os.Stderr); err != nil && ctx.Err() == nil {
		fatal(log, err)
	}
}

func fatal(log *slog.Logger, err error) {
	log.Error("fatal", "err", err)
	os.Exit(1)
}
