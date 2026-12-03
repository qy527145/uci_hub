// Command uci_gateway is the single server binary: one HTTP port serves the
// web console, the admin API and WS uci_net. With an engine path configured it
// also spawns engines (the retired node role); without one it is a pure
// router. It may optionally register itself as compute of an upstream Gateway.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"uci_hub/internal/config"
	"uci_hub/internal/envkv"
	"uci_hub/internal/gateway"
	"uci_hub/internal/protocol"
)

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	args := os.Args[1:]
	if len(args) > 0 && args[0] == "init" {
		runInit(args[1:])
		return
	}
	if len(args) > 0 && (args[0] == "help" || args[0] == "-h" || args[0] == "--help") {
		usage()
		return
	}
	run(args, log)
}

func usage() {
	fmt.Fprint(os.Stdout, `uci_gateway — console + uci_net server + optional compute

usage:
  uci_gateway [--config PATH] [--host HOST] [--port PORT] [--listen ADDR]
              [--state PATH] [--engine-path PATH] [--engine-max N] [--token TOKEN]
              [--upstream URL] [--upstream-mode MODE] [--upstream-token TOKEN]
              [--node-id ID] [-e KEY=VALUE]...
  uci_gateway init [--config PATH] [--host HOST] [--port PORT]
                   [--engine-path PATH] [--engine-max N]
                   [--token TOKEN] [--upstream URL] [--upstream-mode MODE]
                   [--node-id ID] [-e KEY=VALUE]...
  uci_gateway version

Without flags, the gateway reads the config written by 'uci_gateway init'
(lookup order: --config, $UCI_HUB_GATEWAY_CONFIG,
<exe dir>/gateway.toml, then the legacy <UserConfigDir>/uci_hub/gateway.toml).

Setting engine.path makes this process a compute server too. Leave it empty
to run as a pure router.

[upstream] makes this gateway dial its hub and declare itself as compute
(mode = "provider"). The hub never dials it, so it works from behind NAT.

  -e sets an environment variable for this process before it dials (repeatable).
     -e KEY=VALUE passes the value literally; a bare -e KEY copies $KEY.
     In init, -e entries are merged into the [upstream] env table.
     Loopback addresses never go through a proxy regardless of -e.
`)
}

func run(args []string, log *slog.Logger) {
	fs := flag.NewFlagSet("uci_gateway", flag.ExitOnError)
	configPath := fs.String("config", "", "path to gateway.toml (default: auto-discovered)")
	host := fs.String("host", "0.0.0.0", "listen host")
	port := fs.Int("port", 11717, "listen port (console + admin API + WS uci_net)")
	listen := fs.String("listen", "", "full listen address (overrides --host/--port)")
	state := fs.String("state", "", "admin state file (default: derived from the config path)")
	enginePath := fs.String("engine-path", "", "local UCI engine binary (enables compute)")
	engineMax := fs.Int("engine-max", 0, "max concurrent local engines (0 = unlimited)")
	token := fs.String("token", "", "shared token for sessions and the admin API")
	upstream := fs.String("upstream", "", "upstream gateway URL to dial as compute")
	upstreamToken := fs.String("upstream-token", "", "token presented to the upstream")
	upstreamMode := fs.String("upstream-mode", "", "provider (default) or off")
	nodeID := fs.String("node-id", "", "stable id announced to the upstream")
	upstreamEnv := envFlags(fs)
	version := fs.Bool("version", false, "print version")
	_ = fs.Parse(args)
	if *version {
		fmt.Println(protocol.Agent + " (" + protocol.Version + ")")
		return
	}

	path := config.ResolveGatewayConfig(*configPath)
	cfg, err := config.LoadGateway(path)
	if err != nil {
		fatal(log, err)
	}
	// CLI flags override config, and config overrides the defaults.
	if *listen != "" {
		cfg.Listen = *listen
	} else if flagSet(fs, "host") || flagSet(fs, "port") {
		cfg.Listen = fmt.Sprintf("%s:%d", *host, *port)
	}
	if *enginePath != "" {
		cfg.Engine.Path = *enginePath
	}
	if *engineMax != 0 {
		cfg.Engine.MaxSessions = *engineMax
	}
	if *token != "" {
		cfg.Token = *token
	}
	if *upstream != "" {
		cfg.Upstream.URL = *upstream
	}
	if *upstreamToken != "" {
		cfg.Upstream.Token = *upstreamToken
	}
	if *upstreamMode != "" {
		cfg.Upstream.Mode = *upstreamMode
	}
	if *nodeID != "" {
		cfg.Upstream.NodeID = *nodeID
	}
	if cfg.Upstream.URL != "" && cfg.Upstream.Mode == "" {
		cfg.Upstream.Mode = "provider"
	}
	if cfg.Engine.Enabled() && cfg.Engine.MaxSessions == 0 {
		// Same default init writes: an unlimited home engine becomes a fork
		// bomb the moment a client asks for concurrency.
		cfg.Engine.MaxSessions = 4
	}
	if cfg.Upstream.Env, err = envkv.Merge(cfg.Upstream.Env, *upstreamEnv); err != nil {
		fatal(log, err)
	}
	statePath := *state
	if statePath == "" {
		statePath = config.DefaultStatePath(path)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	srv, err := gateway.NewWithState(cfg, log, statePath)
	if err != nil {
		fatal(log, err)
	}
	if err := srv.ListenAndServe(ctx); err != nil {
		fatal(log, err)
	}
	_ = srv.Close()
}

// runInit writes the gateway config. Fields not passed are inherited from an
// existing config at the same path, so init can be re-run to add an engine or
// an upstream without retyping everything.
func runInit(args []string) {
	fs := flag.NewFlagSet("uci_gateway init", flag.ExitOnError)
	configPath := fs.String("config", "", "path to write (default: auto-discovered)")
	host := fs.String("host", "", "listen host")
	port := fs.Int("port", 0, "listen port")
	token := fs.String("token", "", "shared token for sessions and the admin API")
	enginePath := fs.String("engine-path", "", "local UCI engine binary")
	engineMax := fs.Int("engine-max", 0, "max concurrent local engines (0 = unlimited)")
	upstream := fs.String("upstream", "", "upstream gateway to dial as compute")
	upstreamToken := fs.String("upstream-token", "", "token presented to the upstream")
	upstreamMode := fs.String("upstream-mode", "", "provider (default) or off")
	nodeID := fs.String("node-id", "", "stable id announced to the upstream")
	upstreamEnv := envFlags(fs)
	_ = fs.Parse(args)

	// Write beside the binary even when a legacy config exists (or is what the
	// read path resolves to): reading prefers the new location, so init must
	// not keep refreshing the old one.
	path := *configPath
	if path == "" {
		p, err := config.DefaultGatewayConfigPath()
		if err != nil {
			fmt.Fprintln(os.Stderr, "uci_gateway init:", err)
			os.Exit(1)
		}
		path = p
	}

	// Start from the config the gateway would actually load, so re-running
	// init to change one field inherits everything else.
	cfg := gateway.DefaultConfig()
	if existingPath := config.ResolveGatewayConfig(*configPath); existingPath != "" {
		if existing, err := config.LoadGateway(existingPath); err == nil {
			cfg = existing
		}
	}
	if *host != "" || *port != 0 {
		applyListen(&cfg.Listen, *host, *port)
	}
	if *token != "" {
		cfg.Token = *token
	}
	if *enginePath != "" {
		cfg.Engine.Path = *enginePath
	}
	if *engineMax != 0 {
		cfg.Engine.MaxSessions = *engineMax
	}
	if *upstream != "" {
		cfg.Upstream.URL = *upstream
	}
	if *upstreamToken != "" {
		cfg.Upstream.Token = *upstreamToken
	}
	if *upstreamMode != "" {
		cfg.Upstream.Mode = *upstreamMode
	}
	if *nodeID != "" {
		cfg.Upstream.NodeID = *nodeID
	}
	if cfg.Upstream.URL != "" && cfg.Upstream.Mode == "" {
		cfg.Upstream.Mode = "provider"
	}
	var envErr error
	if cfg.Upstream.Env, envErr = envkv.Merge(cfg.Upstream.Env, *upstreamEnv); envErr != nil {
		fmt.Fprintln(os.Stderr, "uci_gateway init:", envErr)
		os.Exit(2)
	}
	if cfg.Engine.Enabled() && cfg.Engine.MaxSessions == 0 {
		// A home gateway left unlimited is a fork bomb waiting for a client.
		cfg.Engine.MaxSessions = 4
	}
	if cfg.Upstream.Interval <= 0 {
		cfg.Upstream.Interval = time.Second
	}
	if err := cfg.Validate(); err != nil {
		fmt.Fprintln(os.Stderr, "uci_gateway init:", err)
		os.Exit(2)
	}
	if err := config.WriteGatewayConfig(path, cfg); err != nil {
		fmt.Fprintln(os.Stderr, "uci_gateway init:", err)
		os.Exit(1)
	}

	fmt.Printf("wrote %s\n", path)
	fmt.Printf("  listen = %s\n", cfg.Listen)
	if cfg.Engine.Path != "" {
		fmt.Printf("  engine = %s (max %d)\n", cfg.Engine.Path, cfg.Engine.MaxSessions)
	} else {
		fmt.Println("  engine = (none — routing only)")
	}
	if cfg.Upstream.URL != "" {
		fmt.Printf("  upstream = %s (%s)\n", cfg.Upstream.URL, cfg.Upstream.Mode)
	}
	fmt.Printf("  state = %s\n", config.DefaultStatePath(path))
	if cfg.Token != "" {
		fmt.Println("  token = <set>")
	}
	if len(cfg.Upstream.Env) > 0 {
		fmt.Printf("  upstream env = %s\n", strings.Join(envkv.Names(cfg.Upstream.Env), ", "))
	}
	fmt.Println("launch the gateway with no arguments to use it.")
}

// applyListen merges --host/--port into an existing listen address.
func applyListen(dst *string, host string, port int) {
	curHost, curPort := "0.0.0.0", "11717"
	if h, p, err := splitHostPort(*dst); err == nil {
		curHost, curPort = h, p
	}
	if host != "" {
		curHost = host
	}
	if port != 0 {
		curPort = fmt.Sprint(port)
	}
	*dst = joinHostPort(curHost, curPort)
}

func splitHostPort(addr string) (string, string, error) {
	for i := len(addr) - 1; i >= 0; i-- {
		if addr[i] == ':' {
			return addr[:i], addr[i+1:], nil
		}
	}
	return addr, "", fmt.Errorf("no port")
}

func joinHostPort(host, port string) string {
	if host == "" {
		return ":" + port
	}
	return host + ":" + port
}

// envFlags registers the repeatable -e KEY=VALUE flag.
func envFlags(fs *flag.FlagSet) *stringSlice {
	var v stringSlice
	fs.Var(&v, "e", "environment entry KEY=VALUE (or KEY to copy $KEY); repeatable")
	return &v
}

// stringSlice is a flag.Value that appends on every occurrence.
type stringSlice []string

func (s *stringSlice) String() string { return strings.Join(*s, " ") }

func (s *stringSlice) Set(v string) error {
	*s = append(*s, v)
	return nil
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
