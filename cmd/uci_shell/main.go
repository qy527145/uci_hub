// Command uci_shell is the standalone Shell binary: UCI on stdio, uci_net
// (TCP or WebSocket) downward. A chess GUI loads it like an ordinary engine.
//
// Chess GUIs usually cannot pass command-line arguments, so the shell also
// reads a config file written by `uci_shell init`:
//
//	uci_shell init --addr ws://127.0.0.1:11717 --token SECRET
//	uci_shell                      # picks up the config automatically
//
// Lookup order: --config, $UCI_HUB_CONFIG, shell.toml beside the binary, then the
// legacy <UserConfigDir>/uci_hub/shell.toml.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net"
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
	if len(args) > 0 && args[0] == "init" {
		runInit(args[1:])
		return
	}
	if len(args) > 0 && (args[0] == "help" || args[0] == "-h" || args[0] == "--help") {
		usage()
		return
	}
	runShell(args, log)
}

func usage() {
	fmt.Fprint(os.Stdout, `uci_shell — UCI engine shell for a uci_hub gateway

usage:
  uci_shell [--config PATH] [--addr HOST:PORT] [--token TOKEN] [-e KEY=VALUE]...
  uci_shell init [--config PATH] [--addr HOST:PORT] [--token TOKEN]
                 [--reconnect-window 60s] [--ping-interval 20s] [--idle-timeout 60s]
                 [-e KEY=VALUE]...
  uci_shell version

Without flags, the shell reads the config written by 'uci_shell init'
(lookup order: --config, $UCI_HUB_CONFIG, <exe dir>/shell.toml, then the
legacy <UserConfigDir>/uci_hub/shell.toml),
so a chess GUI can load the binary with no arguments.

  --addr accepts host:port or ws://host:port (path optional).
  -e sets an environment variable for this shell (repeatable). -e KEY=VALUE
     passes the value literally; a bare -e KEY copies $KEY from the caller.
     In init, -e entries are merged into the [env] table of the config.
     Loopback addresses never go through a proxy regardless of -e.
`)
}

func runShell(args []string, log *slog.Logger) {
	fs := flag.NewFlagSet("uci_shell", flag.ExitOnError)
	configPath := fs.String("config", "", "path to shell.toml (default: auto-discovered)")
	addr := fs.String("addr", "", "downstream uci_net address, e.g. 127.0.0.1:11717 or ws://host:11717")
	token := fs.String("token", "", "bearer token")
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
	if cfg.Env, err = envkv.Merge(cfg.Env, *env); err != nil {
		fatal(log, err)
	}
	if cfg.Addr == "" {
		fmt.Fprintln(os.Stderr, "uci_shell: no server address configured")
		fmt.Fprintln(os.Stderr, "  run: uci_shell init --addr ws://127.0.0.1:11717 [--token TOKEN]")
		fmt.Fprintln(os.Stderr, "  or:  uci_shell --addr HOST:PORT")
		os.Exit(2)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := shell.Run(ctx, cfg, os.Stdin, os.Stdout, os.Stderr); err != nil && ctx.Err() == nil {
		fatal(log, err)
	}
}

// runInit writes the shell config. Fields not passed are inherited from an
// existing config at the same path, so init can be re-run to change just the
// token or the address.
func runInit(args []string) {
	fs := flag.NewFlagSet("uci_shell init", flag.ExitOnError)
	configPath := fs.String("config", "", "path to write (default: auto-discovered)")
	addr := fs.String("addr", "", "gateway address, host:port or ws://host:port")
	token := fs.String("token", "", "bearer token")
	reconnect := fs.String("reconnect-window", "", "reconnect window, e.g. 60s")
	ping := fs.String("ping-interval", "", "keepalive ping interval, e.g. 20s")
	idle := fs.String("idle-timeout", "", "idle timeout, e.g. 60s")
	env := envFlags(fs)
	_ = fs.Parse(args)

	// Write beside the binary even when a legacy config exists (or is what the
	// read path resolves to): reading prefers the new location, so init must
	// not keep refreshing the old one.
	path := *configPath
	if path == "" {
		p, err := config.DefaultShellConfigPath()
		if err != nil {
			fmt.Fprintln(os.Stderr, "uci_shell init:", err)
			os.Exit(1)
		}
		path = p
	}

	// Start from the config the shell would actually load, so re-running init
	// to change one field inherits everything else — including from a legacy
	// config that is about to be superseded by the new file.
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
	var err error
	if cfg.Env, err = envkv.Merge(cfg.Env, *env); err != nil {
		fmt.Fprintln(os.Stderr, "uci_shell init:", err)
		os.Exit(2)
	}
	if cfg.ReconnectWindow, err = durOr(*reconnect, cfg.ReconnectWindow); err != nil {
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
	if cfg.Addr == "" {
		fmt.Fprintln(os.Stderr, "uci_shell init: --addr is required")
		fmt.Fprintln(os.Stderr, "  e.g. uci_shell init --addr ws://127.0.0.1:11717")
		os.Exit(2)
	}
	if !strings.Contains(cfg.Addr, "://") && !strings.Contains(cfg.Addr, ":") {
		fmt.Fprintln(os.Stderr, "uci_shell init: --addr must be HOST:PORT or ws://HOST:PORT")
		os.Exit(2)
	}

	if err := config.WriteShellConfig(path, cfg); err != nil {
		fmt.Fprintln(os.Stderr, "uci_shell init:", err)
		os.Exit(1)
	}
	fmt.Printf("wrote %s\n", path)
	fmt.Printf("  addr = %s\n", cfg.Addr)
	if cfg.Token != "" {
		fmt.Println("  token = <set>")
	}
	printEnvLine("  env", cfg.Env)
	// An unresolvable name here would only surface later as a shell that
	// answers nothing, which is impossible to diagnose from a chess GUI.
	if host := hostOf(cfg.Addr); host != "" && net.ParseIP(host) == nil {
		if _, err := net.LookupHost(host); err != nil {
			fmt.Fprintf(os.Stderr, "uci_shell init: warning: host %q does not resolve; the shell will fall back to local answers\n", host)
			fmt.Fprintf(os.Stderr, "  use 127.0.0.1:%s if the gateway runs on this machine, or add \"127.0.0.1 %s\" to /etc/hosts\n",
				portOf(cfg.Addr), host)
		}
	}
	fmt.Println("launch the shell with no arguments to use it.")
}

// hostOf extracts the host from addr, which may or may not carry a scheme.
func hostOf(addr string) string {
	s := addr
	if after := strings.SplitN(s, "://", 2); len(after) == 2 {
		s = after[1]
	}
	if i := strings.IndexAny(s, ":/"); i >= 0 {
		s = s[:i]
	}
	return s
}

// portOf extracts the port from addr, defaulting to the uci_net default.
func portOf(addr string) string {
	i := strings.LastIndex(addr, ":")
	if i < 0 || i == len(addr)-1 {
		return "11717"
	}
	return addr[i+1:]
}

// envFlags registers the repeatable -e KEY=VALUE flag.
func envFlags(fs *flag.FlagSet) *stringSlice {
	var v stringSlice
	fs.Var(&v, "e", "environment entry KEY=VALUE (or KEY to copy $KEY); repeatable")
	return &v
}

// printEnvLine shows variable names only: values may hold proxy credentials.
func printEnvLine(label string, entries []string) {
	if len(entries) == 0 {
		return
	}
	fmt.Printf("%s = %s\n", label, strings.Join(envkv.Names(entries), ", "))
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
