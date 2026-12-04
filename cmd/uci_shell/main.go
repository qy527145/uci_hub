// Command uci_shell is the adapter binary. It has two ports it can serve and
// two it can plug into, and --mode picks the pair:
//
//	--mode client (default)   stdio-uci 母口 for a GUI   +  ws-ucinet 公口 → gateway
//	--mode server             stdio-uci 公口 → engine    +  ws-ucinet 母口 → gateway
//
// Chess GUIs usually cannot pass command-line arguments, so the shell also
// reads shell.toml written by `uci_shell init`:
//
//	uci_shell init --addr ws://127.0.0.1:11717/uci_net
//	uci_shell                          # picks up the config automatically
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
	"uci_hub/internal/protocol"
	"uci_hub/internal/shell"
)

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	args := os.Args[1:]
	if len(args) > 0 {
		switch args[0] {
		case "init":
			runInit(args[1:])
			return
		case "config":
			runConfig(args[1:])
			return
		case "version", "-v", "--version":
			fmt.Println(protocol.Agent + " (" + protocol.Version + ")")
			return
		case "help", "-h", "--help":
			usage()
			return
		}
	}
	runShell(args, log)
}

func usage() {
	fmt.Fprint(os.Stdout, `uci_shell — adapter between stdio-uci and ws-ucinet

usage:
  uci_shell [--config PATH] [--addr URL] [--token TOKEN] [--mode client|server]
            [--max-sessions N] [--engine-path PATH] [--engine-arg ARG]...
            [--node-id ID] [--insecure] [--ca-file PEM] [-e KEY=VALUE]...
  uci_shell init  [same flags] [--ping-interval 20s] [--idle-timeout 90s]
  uci_shell config [--config PATH]
  uci_shell version

modes:
  client   (default) a chess GUI loads this binary as an engine.
           stdio-uci 母口  ←  GUI          ws-ucinet 公口  →  gateway
  server   this machine offers compute to a gateway.
           stdio-uci 公口  →  engine       ws-ucinet 母口  →  gateway

  --mode server requires --engine-path. --max-sessions (default 1) is this
  machine's concurrent-session limit: the shell keeps that many links parked,
  one engine session per link. The engine is spawned on first use, so unused
  sessions cost nothing.

  --addr accepts ws:// or wss:// (host:port[/path] works too). For a gateway
  behind a TLS-terminating proxy with a self-signed certificate, pass
  --insecure or --ca-file the proxy's CA bundle.
  Without flags the shell reads shell.toml beside the binary, which 'init'
  writes, so a GUI can load the binary with no arguments.

  -e sets an environment variable for this process before it dials (repeatable).
     -e KEY=VALUE passes the value literally; a bare -e KEY copies $KEY.
`)
}

func runShell(args []string, log *slog.Logger) {
	fs := flag.NewFlagSet("uci_shell", flag.ExitOnError)
	configPath := fs.String("config", "", "path to shell.toml (default: beside the binary)")
	addr := fs.String("addr", "", "gateway address, e.g. ws://host:11717/uci_net")
	token := fs.String("token", "", "shared token")
	mode := fs.String("mode", "", "client (default) or server")
	maxSessions := fs.Int("max-sessions", 0, "server mode: concurrent sessions this machine offers (default 1)")
	nodeID := fs.String("node-id", "", "server mode: stable identity for this machine")
	enginePath := fs.String("engine-path", "", "server mode: local UCI engine binary")
	engineArgs := stringSliceFlag(fs, "engine-arg", "server mode: engine argument (repeatable)")
	ping := fs.String("ping-interval", "", "keepalive interval, e.g. 20s")
	idle := fs.String("idle-timeout", "", "idle timeout, e.g. 90s")
	insecure := fs.Bool("insecure", false, "skip wss:// certificate verification (self-signed proxy)")
	caFile := fs.String("ca-file", "", "PEM bundle to trust for wss://")
	env := envFlags(fs)
	version := fs.Bool("version", false, "print version")
	_ = fs.Parse(args)
	if *version {
		fmt.Println(protocol.Agent + " (" + protocol.Version + ")")
		return
	}

	path := config.ResolveShellConfig(*configPath)
	cfg, err := config.LoadShell(path)
	if err != nil {
		fatal(log, err)
	}
	if *addr != "" {
		cfg.Addr = *addr
	}
	if *token != "" {
		cfg.Token = *token
	}
	if *mode != "" {
		cfg.Mode = *mode
	}
	if *maxSessions != 0 {
		cfg.MaxSessions = *maxSessions
	}
	if *nodeID != "" {
		cfg.NodeID = *nodeID
	}
	if *enginePath != "" {
		cfg.Engine.Path = *enginePath
	}
	if len(*engineArgs) > 0 {
		cfg.Engine.Args = append([]string(nil), *engineArgs...)
	}
	if cfg.PingInterval, err = durOr(*ping, cfg.PingInterval); err != nil {
		fatal(log, err)
	}
	if cfg.IdleTimeout, err = durOr(*idle, cfg.IdleTimeout); err != nil {
		fatal(log, err)
	}
	if *insecure {
		cfg.Insecure = true
	}
	if *caFile != "" {
		cfg.CAFile = *caFile
	}
	if cfg.Env, err = envkv.Merge(cfg.Env, *env); err != nil {
		fatal(log, err)
	}
	if err := cfg.Validate(); err != nil {
		fmt.Fprintln(os.Stderr, "uci_shell:", err)
		if cfg.Addr == "" {
			fmt.Fprintln(os.Stderr, "  run: uci_shell init --addr ws://127.0.0.1:11717/uci_net")
			fmt.Fprintln(os.Stderr, "  or:  uci_shell --addr ws://127.0.0.1:11717/uci_net")
		}
		os.Exit(2)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := shell.Run(ctx, cfg, os.Stdin, os.Stdout, os.Stderr); err != nil && ctx.Err() == nil {
		fatal(log, err)
	}
}

// runInit writes the shell config. Fields not passed are inherited from an
// existing config at the same path, so init can be re-run to change one value.
func runInit(args []string) {
	fs := flag.NewFlagSet("uci_shell init", flag.ExitOnError)
	configPath := fs.String("config", "", "path to write (default: beside the binary)")
	addr := fs.String("addr", "", "gateway address, host:port or ws://host:port")
	token := fs.String("token", "", "shared token")
	mode := fs.String("mode", "", "client (default) or server")
	maxSessions := fs.Int("max-sessions", 0, "server mode: concurrent sessions this machine offers")
	nodeID := fs.String("node-id", "", "server mode: stable identity for this machine")
	enginePath := fs.String("engine-path", "", "server mode: local UCI engine binary")
	engineArgs := stringSliceFlag(fs, "engine-arg", "server mode: engine argument (repeatable)")
	ping := fs.String("ping-interval", "", "keepalive interval, e.g. 20s")
	idle := fs.String("idle-timeout", "", "idle timeout, e.g. 90s")
	insecure := fs.Bool("insecure", false, "skip wss:// certificate verification (self-signed proxy)")
	caFile := fs.String("ca-file", "", "PEM bundle to trust for wss://")
	env := envFlags(fs)
	_ = fs.Parse(args)

	path := *configPath
	if path == "" {
		p, err := config.DefaultShellConfigPath()
		if err != nil {
			fmt.Fprintln(os.Stderr, "uci_shell init:", err)
			os.Exit(1)
		}
		path = p
	}

	cfg := shell.DefaultConfig()
	if existingPath := config.ResolveShellConfig(*configPath); existingPath != "" {
		if existing, err := config.LoadShell(existingPath); err == nil {
			cfg = existing
		}
	}
	if *addr != "" {
		cfg.Addr = *addr
	}
	if *token != "" {
		cfg.Token = *token
	}
	if *mode != "" {
		cfg.Mode = *mode
	}
	if *maxSessions != 0 {
		cfg.MaxSessions = *maxSessions
	}
	if *nodeID != "" {
		cfg.NodeID = *nodeID
	}
	if *enginePath != "" {
		cfg.Engine.Path = *enginePath
	}
	if len(*engineArgs) > 0 {
		cfg.Engine.Args = append([]string(nil), *engineArgs...)
	}
	if *insecure {
		cfg.Insecure = true
	}
	if *caFile != "" {
		cfg.CAFile = *caFile
	}
	var err error
	if cfg.Env, err = envkv.Merge(cfg.Env, *env); err != nil {
		fmt.Fprintln(os.Stderr, "uci_shell init:", err)
		os.Exit(2)
	}
	if cfg.PingInterval, err = durOr(*ping, cfg.PingInterval); err != nil {
		fmt.Fprintln(os.Stderr, "uci_shell init:", err)
		os.Exit(2)
	}
	if cfg.IdleTimeout, err = durOr(*idle, cfg.IdleTimeout); err != nil {
		fmt.Fprintln(os.Stderr, "uci_shell init:", err)
		os.Exit(2)
	}
	if err := cfg.Validate(); err != nil {
		fmt.Fprintln(os.Stderr, "uci_shell init:", err)
		if cfg.Addr == "" {
			fmt.Fprintln(os.Stderr, "  e.g. uci_shell init --addr ws://127.0.0.1:11717/uci_net")
		}
		os.Exit(2)
	}
	if err := config.WriteShellConfig(path, cfg); err != nil {
		fmt.Fprintln(os.Stderr, "uci_shell init:", err)
		os.Exit(1)
	}

	fmt.Printf("wrote %s\n", path)
	fmt.Printf("  addr = %s\n", cfg.Addr)
	fmt.Printf("  mode = %s\n", cfg.Mode)
	if cfg.Insecure {
		fmt.Printf("  insecure = true\n")
	}
	if cfg.CAFile != "" {
		fmt.Printf("  ca_file = %s\n", cfg.CAFile)
	}
	if cfg.Mode == shell.ModeServer {
		fmt.Printf("  max_sessions = %d\n", cfg.MaxSessions)
		fmt.Printf("  engine = %s\n", cfg.Engine.Path)
		if len(cfg.Engine.Args) > 0 {
			fmt.Printf("  engine.args = %s\n", strings.Join(cfg.Engine.Args, " "))
		}
	}
	if cfg.Token != "" {
		fmt.Println("  token = <set>")
	}
	if len(cfg.Env) > 0 {
		fmt.Printf("  env = %s\n", strings.Join(envkv.Names(cfg.Env), ", "))
	}
	fmt.Println("launch the shell with no arguments to use it.")
}

// runConfig prints the effective configuration.
func runConfig(args []string) {
	fs := flag.NewFlagSet("uci_shell config", flag.ExitOnError)
	configPath := fs.String("config", "", "path to read (default: beside the binary)")
	_ = fs.Parse(args)

	path := config.ResolveShellConfig(*configPath)
	cfg, err := config.LoadShell(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, "uci_shell config:", err)
		os.Exit(1)
	}
	if err := cfg.Validate(); err != nil {
		fmt.Fprintln(os.Stderr, "uci_shell config:", err)
		os.Exit(2)
	}
	if path == "" {
		fmt.Println("config = (none — defaults)")
	} else {
		fmt.Printf("config = %s\n", path)
	}
	fmt.Printf("addr = %s\n", cfg.Addr)
	fmt.Printf("mode = %s\n", cfg.Mode)
	if cfg.Mode == shell.ModeServer {
		fmt.Printf("max_sessions = %d\n", cfg.MaxSessions)
		fmt.Printf("engine.path = %s\n", cfg.Engine.Path)
		if len(cfg.Engine.Args) > 0 {
			fmt.Printf("engine.args = %s\n", strings.Join(cfg.Engine.Args, " "))
		}
		if len(cfg.Engine.Options) > 0 {
			fmt.Printf("engine.options = %d entries\n", len(cfg.Engine.Options))
		}
	}
	fmt.Printf("token = %s\n", redact(cfg.Token))
	fmt.Printf("insecure = %v\n", cfg.Insecure)
	if cfg.CAFile != "" {
		fmt.Printf("ca_file = %s\n", cfg.CAFile)
	}
	fmt.Printf("ping_interval = %s\n", cfg.PingInterval)
	fmt.Printf("idle_timeout = %s\n", cfg.IdleTimeout)
}

func redact(token string) string {
	if token == "" {
		return "(none)"
	}
	return "<set>"
}

// envFlags registers the repeatable -e KEY=VALUE flag.
func envFlags(fs *flag.FlagSet) *stringSlice {
	var v stringSlice
	fs.Var(&v, "e", "environment entry KEY=VALUE (or KEY to copy $KEY); repeatable")
	return &v
}

// stringSliceFlag registers a repeatable string flag.
func stringSliceFlag(fs *flag.FlagSet, name, help string) *stringSlice {
	var v stringSlice
	fs.Var(&v, name, help)
	return &v
}

// stringSlice is a flag.Value that appends on every occurrence.
type stringSlice []string

func (s *stringSlice) String() string { return strings.Join(*s, " ") }

func (s *stringSlice) Set(v string) error {
	*s = append(*s, v)
	return nil
}

func durOr(s string, def time.Duration) (time.Duration, error) {
	if s == "" {
		return def, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return def, fmt.Errorf("invalid duration %q", s)
	}
	if d <= 0 {
		return def, fmt.Errorf("duration %q must be positive", s)
	}
	return d, nil
}

func fatal(log *slog.Logger, err error) {
	log.Error("fatal", "err", err)
	os.Exit(1)
}
