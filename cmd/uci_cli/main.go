// Command uci_cli is the adapter binary. It has two ports it can serve and
// two it can plug into, and --mode picks the pair:
//
//	--mode client (default)   stdio-uci 母口 for a GUI   +  ws-ucinet 公口 → hub
//	--mode server             stdio-uci 公口 → engine    +  ws-ucinet 母口 → hub
//
// Chess GUIs usually cannot pass command-line arguments, so the shell also
// reads shell.toml written by `uci_cli init`:
//
//	uci_cli init --addr ws://127.0.0.1:11717/uci_net
//	uci_cli                          # picks up the config automatically
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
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
	fmt.Fprint(os.Stdout, `uci_cli — adapter between stdio-uci and ws-ucinet

USAGE
  uci_cli [options]            run (client mode unless --mode server)
  uci_cli init [options]       write shell.toml, then run later with no options
  uci_cli config [options]     print the effective configuration
  uci_cli version              print version
  uci_cli help                 this page

MODES
  client (default)
      A chess GUI loads this binary as an ordinary engine. The shell presents
      the stdio-uci socket (母口) to the GUI and dials the hub with the
      ws-ucinet plug (公口).

          GUI  --stdio-uci-->  uci_cli  --ws-ucinet-->  hub

  server
      This machine offers compute to a hub. The shell dials out with the
      ws-ucinet socket (母口) and spawns the local engine through the stdio-uci
      plug (公口). One parked link = one concurrent session.

          engine  <--stdio-uci--  uci_cli  --ws-ucinet-->  hub

      The engine is spawned on the first command that session receives, so an
      idle link costs nothing. Server mode requires --engine-path.

OPTIONS
  --addr URL
      Hub address. Accepts ws://host:port/path, wss://host:port/path, or a
      bare host:port (ws:// and /uci_net are assumed). A path already present
      is kept, including a reverse-proxy mount prefix such as /uci_hub.
      Fallback: $UCI_HUB_ADDR, then shell.toml. Required in both modes.
      Default: none

  --token TOKEN
      Shared token for ws-ucinet authentication. Must match the hub's
      token; empty means the hub expects none.
      Default: empty ($UCI_HUB_TOKEN, then shell.toml)

  --mode client|server
      Which pair of ports this process presents. See MODES above.
      Default: client

  --max-sessions N
      Server mode only. Concurrent sessions this machine offers: the shell
      keeps N provider links parked, and each link serves one engine process
      at a time. The hub schedules up to this many sessions onto the node.
      Values <= 0 fall back to 1.
      Default: 1

  --engine-path PATH
      Server mode only, required. Path to the local UCI engine executable
      (Pikafish, Stockfish, ...). It must exist and be executable. Absolute
      or relative: a flag path is resolved against the working directory, a
      path in shell.toml against the directory holding shell.toml, so a GUI
      that starts the binary elsewhere still finds the engine.
      Default: none

  --engine-arg ARG
      Extra argv entry for the engine, e.g. a config file. Repeatable; each
      flag appends one argument.
      Default: none

  --node-id ID
      Server mode only. Stable identity for this machine. All links with the
      same id aggregate into one compute node on the hub, so a reconnect
      keeps the operator's enable/disable choice. When empty it is derived
      from hostname + hub address + engine path.
      Default: derived

  --ping-interval DUR
      Keepalive interval: this process sends PING this often on every link it
      dials, which also keeps NAT mappings open.
      Default: 20s (example values: 10s, 1m)

  --idle-timeout DUR
      How long a link may stay silent before this process treats it as dead
      and reconnects. The hub applies its own timeout to the links it
      accepts, independently of this value.
      Default: 90s

  --insecure
      wss:// only. Skip certificate verification. Intended for a hub
      behind a reverse proxy with a self-signed certificate.
      Default: off

  --ca-file PATH
      wss:// only. PEM bundle added to the system trust store for this
      process, for a private CA that signed the proxy certificate.
      Default: none

  -e KEY=VALUE
      Set an environment variable for this process before it dials (useful for
      https_proxy when a GUI launches the shell with no environment control).
      Repeatable. A bare "-e KEY" copies the current value of $KEY.
      Default: none

  --version
      Print the version and exit.

ENVIRONMENT
  UCI_HUB_ADDR       fallback for --addr
  UCI_HUB_TOKEN      fallback for --token
  UCI_CLI_CONFIG     fallback for --config when it is not passed

FILES
  shell.toml         Written by "uci_cli init" (mode 0600) next to the
                     binary unless --config points elsewhere. Read
                     automatically when no flags are given, which is how a GUI
                     that cannot pass arguments is configured.

EXAMPLES
  # Client: let a GUI use the shell as an engine, talking to a local hub
  uci_cli --addr ws://127.0.0.1:11717/uci_net

  # Client, one-time setup for a GUI that cannot pass flags
  uci_cli init --addr ws://127.0.0.1:11717/uci_net
  uci_cli                       # later: no arguments, reads shell.toml

  # Compute: offer 4 concurrent sessions backed by Pikafish
  uci_cli --addr ws://192.168.145.125:11717/uci_net \
          --mode server \
          --engine-path /usr/local/bin/pikafish \
          --max-sessions 4

  # Compute behind a hub that uses a self-signed TLS certificate
  uci_cli --addr wss://hub.example.com/uci_hub/uci_net \
          --mode server --engine-path /usr/local/bin/pikafish \
          --insecure

  # Through an HTTP proxy without touching the GUI's environment
  uci_cli --addr ws://10.0.0.5:11717/uci_net -e https_proxy=http://127.0.0.1:7897

  # Inspect what would actually be used
  uci_cli config
`)
}

func runShell(args []string, log *slog.Logger) {
	fs := flag.NewFlagSet("uci_cli", flag.ExitOnError)
	configPath := fs.String("config", "", "path to shell.toml (default: beside the binary)")
	addr := fs.String("addr", "", "hub address, e.g. ws://host:11717/uci_net")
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
		// Typed in this shell, so it means a path relative to the working
		// directory. Pin it: shell.toml is read later from wherever the GUI
		// launches the binary.
		cfg.Engine.Path = absOrSelf(*enginePath)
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
		cfg.CAFile = absOrSelf(*caFile)
	}
	if cfg.Env, err = envkv.Merge(cfg.Env, *env); err != nil {
		fatal(log, err)
	}
	if err := cfg.Validate(); err != nil {
		fmt.Fprintln(os.Stderr, "uci_cli:", err)
		if cfg.Addr == "" {
			fmt.Fprintln(os.Stderr, "  run: uci_cli init --addr ws://127.0.0.1:11717/uci_net")
			fmt.Fprintln(os.Stderr, "  or:  uci_cli --addr ws://127.0.0.1:11717/uci_net")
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
// absOrSelf resolves p against the working directory so a value typed now
// keeps its meaning when the config is read from somewhere else.
func absOrSelf(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return p
}

func runInit(args []string) {
	fs := flag.NewFlagSet("uci_cli init", flag.ExitOnError)
	configPath := fs.String("config", "", "path to write (default: beside the binary)")
	addr := fs.String("addr", "", "hub address, host:port or ws://host:port")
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
			fmt.Fprintln(os.Stderr, "uci_cli init:", err)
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
		// Typed in this shell, so it means a path relative to the working
		// directory. Pin it: shell.toml is read later from wherever the GUI
		// launches the binary.
		cfg.Engine.Path = absOrSelf(*enginePath)
	}
	if len(*engineArgs) > 0 {
		cfg.Engine.Args = append([]string(nil), *engineArgs...)
	}
	if *insecure {
		cfg.Insecure = true
	}
	if *caFile != "" {
		cfg.CAFile = absOrSelf(*caFile)
	}
	var err error
	if cfg.Env, err = envkv.Merge(cfg.Env, *env); err != nil {
		fmt.Fprintln(os.Stderr, "uci_cli init:", err)
		os.Exit(2)
	}
	if cfg.PingInterval, err = durOr(*ping, cfg.PingInterval); err != nil {
		fmt.Fprintln(os.Stderr, "uci_cli init:", err)
		os.Exit(2)
	}
	if cfg.IdleTimeout, err = durOr(*idle, cfg.IdleTimeout); err != nil {
		fmt.Fprintln(os.Stderr, "uci_cli init:", err)
		os.Exit(2)
	}
	if err := cfg.Validate(); err != nil {
		fmt.Fprintln(os.Stderr, "uci_cli init:", err)
		if cfg.Addr == "" {
			fmt.Fprintln(os.Stderr, "  e.g. uci_cli init --addr ws://127.0.0.1:11717/uci_net")
		}
		os.Exit(2)
	}
	if err := config.WriteShellConfig(path, cfg); err != nil {
		fmt.Fprintln(os.Stderr, "uci_cli init:", err)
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
	fs := flag.NewFlagSet("uci_cli config", flag.ExitOnError)
	configPath := fs.String("config", "", "path to read (default: beside the binary)")
	_ = fs.Parse(args)

	path := config.ResolveShellConfig(*configPath)
	cfg, err := config.LoadShell(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, "uci_cli config:", err)
		os.Exit(1)
	}
	if err := cfg.Validate(); err != nil {
		fmt.Fprintln(os.Stderr, "uci_cli config:", err)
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
