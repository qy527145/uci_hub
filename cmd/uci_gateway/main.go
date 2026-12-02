// Command uci_gateway is the standalone Gateway binary. It serves the web
// console, the admin API and uci_net (WebSocket + raw TCP) on one port.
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
)

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	fs := flag.NewFlagSet("uci_gateway", flag.ExitOnError)
	configPath := fs.String("config", "", "path to gateway.toml")
	host := fs.String("host", "0.0.0.0", "listen host")
	port := fs.Int("port", 11717, "listen port (web console + admin API + uci_net)")
	listen := fs.String("listen", "", "full listen address (overrides --host/--port)")
	state := fs.String("state", "gateway-state.json", "admin state file (backends + policy)")
	version := fs.Bool("version", false, "print version")
	_ = fs.Parse(os.Args[1:])
	if *version {
		fmt.Println(protocol.Agent + " (" + protocol.Version + ")")
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg, err := config.LoadGateway(*configPath)
	if err != nil {
		fatal(log, err)
	}
	// CLI flags override config, and config overrides the defaults.
	if *listen != "" {
		cfg.Listen = *listen
	} else if flagSet(fs, "host") || flagSet(fs, "port") {
		cfg.Listen = fmt.Sprintf("%s:%d", *host, *port)
	}
	srv, err := gateway.NewWithState(cfg, nil, log, *state)
	if err != nil {
		fatal(log, err)
	}
	if err := srv.ListenAndServe(ctx); err != nil {
		fatal(log, err)
	}
	_ = srv.Close()
}

func flagSet(fs *flag.FlagSet, name string) bool {
	set := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == name {
			set = true
		}
	})
	return set
}

func fatal(log *slog.Logger, err error) {
	log.Error("fatal", "err", err)
	os.Exit(1)
}
