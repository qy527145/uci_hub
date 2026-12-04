// Command uci_hub is the hub: one HTTP port serves the web console, the
// admin API and the ws-ucinet endpoint. Consumers (client shells) dial in and
// get a session; providers (compute shells) dial in and park slots. With an
// engine path configured the hub also spawns engines of its own.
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

	"uci_hub/internal/config"
	"uci_hub/internal/hub"
	"uci_hub/internal/protocol"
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
	run(args, log)
}

func usage() {
	fmt.Fprint(os.Stdout, `uci_hub — ws-ucinet hub: console + admin API + engine sessions

USAGE
  uci_hub [options]          run
  uci_hub init [options]     write hub.toml, then run later with no options
  uci_hub config [options]   print the effective configuration
  uci_hub version            print version
  uci_hub help               this page

SURFACES
  One TCP port carries everything:
    /            web console (overview + onboarding)
    /api/*       status and guide are public; engines and providers need the
                 admin token (see --admin-token)
    /uci_net     ws-ucinet endpoint for client shells and compute shells
    /downloads/  client binaries taken from the downloads directory

PORTS AND ROLES
  Every connection declares its role in HELLO, and the role decides which port
  it holds — not who dialed.
    role = consumer   a client shell plugs in      公口 → 母口
    role = provider   a compute shell offers slots 母口 → 公口
  The hub never dials anybody. Client shells and compute shells both dial
  in, so they can sit behind NAT.

OPTIONS
  --listen HOST:PORT
      Full listen address. Overrides --host/--port.
      Default: from hub.toml, else 0.0.0.0:11717

  --host HOST
      Listen host, used when --listen is not given.
      Default: 0.0.0.0

  --port N
      Listen port, used when --listen is not given. Carries the console, the
      admin API, ws-ucinet and downloads.
      Default: 11717

  --engine-path PATH
      Local UCI engine executable. Repeatable: pass it once per engine to run
      several engines side by side. Each session spawns one engine process.
      Absolute or relative; a flag path is resolved against the working
      directory, a path in hub.toml against the directory holding hub.toml.
      Passing any --engine-path replaces the engine list from hub.toml.
      Default: none (pure scheduler fed by compute shells)

  --engine-arg ARG
      Extra argv entry appended to every engine started from --engine-path.
      Repeatable. Not applied to engines already in hub.toml.
      Default: none

  --engine-max-sessions N
      Concurrent sessions one local engine may serve. Applies to the engines
      given by --engine-path (and to hub.toml engines when --engine-path
      is absent but this flag is set). 0 means "use the default".
      Default: 4

  --token TOKEN
      Shared token for ws-ucinet peers and for opening the console. Empty
      means no authentication on the wire or on the public pages.
      Default: empty (from hub.toml)

  --admin-token TOKEN
      Token required by the admin surface: GET/PUT /api/engines,
      PATCH /api/providers and the /#/admin page. When empty it falls back to
      --token, so a protected console never yields an open admin page.
      Default: $ADMIN_TOKEN, else empty

  --config PATH
      Config file. When empty the hub uses $UCI_HUB_CONFIG, then
      hub.toml beside the binary if it exists.
      Default: none

  --state PATH
      JSON file remembering which compute nodes the operator switched off.
      Engine definitions live in hub.toml instead.
      Default: <config>-state.json (derived from --config)

ENVIRONMENT
  ADMIN_TOKEN              fallback for --admin-token
  UCI_HUB_CONFIG   fallback for --config
  UCI_HUB_DOWNLOADS        directory served under /downloads/
                           (default: ./downloads)

FILES
  hub.toml       Written by "uci_hub init" (mode 0600). Holds listen
                     address, tokens and the [[engines]] list. Edits made in
                     the admin console are written back here.
  hub-state.json Operator's enable/disable choice per compute node.

ADMIN CONSOLE
  Public pages: overview and onboarding. The admin page has no navigation
  entry: open http://HOST:PORT/#/admin and enter the admin token. It edits the
  local engine list and switches compute nodes on or off. Service-policy
  settings will land there too.

EXAMPLES
  # One hub with one local engine and the web console
  uci_hub --host 0.0.0.0 --port 11717 \
          --engine-path /usr/local/bin/pikafish \
          --admin-token "$(openssl rand -hex 16)"

  # Several local engines, 8 sessions each
  uci_hub --engine-path /opt/pikafish --engine-path /opt/stockfish \
          --engine-max-sessions 8

  # Pure scheduler: no local engine, compute comes from shells that dial in
  uci_hub --port 11717

  # Write a config once, then start with no arguments
  uci_hub init --host 0.0.0.0 --port 11717 \
               --engine-path /usr/local/bin/pikafish --engine-max-sessions 4
  uci_hub

  # Protect the admin page
  ADMIN_TOKEN=choose-a-secret uci_hub --engine-path /opt/pikafish

  # Cascading: GW_B treats "a client shell pointing at GW_A" as its engine
  uci_hub --engine-path /usr/local/bin/uci_cli \
          --engine-arg --addr --engine-arg ws://GW_A:11717/uci_net

  # Inspect the effective configuration
  uci_hub config
`)
}

func run(args []string, log *slog.Logger) {
	fs := flag.NewFlagSet("uci_hub", flag.ExitOnError)
	configPath := fs.String("config", "", "path to hub.toml (default: beside the binary)")
	host := fs.String("host", "0.0.0.0", "listen host")
	port := fs.Int("port", 11717, "listen port (console + admin API + ws-ucinet)")
	listen := fs.String("listen", "", "full listen address (overrides --host/--port)")
	state := fs.String("state", "", "admin state file (default: derived from the config path)")
	enginePaths := stringSliceFlag(fs, "engine-path", "local UCI engine binary; repeatable")
	engineArgs := stringSliceFlag(fs, "engine-arg", "argument for the --engine-path engines (repeatable)")
	engineMax := fs.Int("engine-max-sessions", 0, "max concurrent sessions per flagged engine (0 = default 4)")
	token := fs.String("token", "", "shared token for ws-ucinet peers and the console")
	adminToken := fs.String("admin-token", "", "token required by the admin surface (default: $ADMIN_TOKEN)")
	_ = fs.Parse(args)

	path := config.ResolveHubConfig(*configPath)
	cfg, err := config.LoadHub(path)
	if err != nil {
		fatal(log, err)
	}
	cfg.BaseDir = configDir(path)
	if *listen != "" {
		cfg.Listen = *listen
	} else if flagSet(fs, "host") || flagSet(fs, "port") {
		cfg.Listen = fmt.Sprintf("%s:%d", *host, *port)
	}
	// Repeatable --engine-path replaces the file's list; without flags the
	// engines from hub.toml stay as they are.
	if len(*enginePaths) > 0 {
		applyEngineFlags(&cfg, *enginePaths, *engineArgs, *engineMax)
	} else if *engineMax != 0 && len(cfg.Engines) > 0 {
		for i := range cfg.Engines {
			cfg.Engines[i].MaxSessions = *engineMax
		}
	}
	if *token != "" {
		cfg.Token = *token
	}
	if *adminToken != "" {
		cfg.AdminToken = *adminToken
	}
	if cfg.AdminToken == "" {
		cfg.AdminToken = os.Getenv("ADMIN_TOKEN")
	}
	statePath := *state
	if statePath == "" {
		statePath = config.DefaultStatePath(path)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	srv, err := hub.NewWithState(cfg, log, statePath)
	if err != nil {
		fatal(log, err)
	}
	// Console edits to the engine list go back to the same file the hub was
	// started from, so the config file stays the single source of truth.
	if path != "" {
		srv.SetPersist(func(c hub.Config) {
			if err := config.WriteHubConfig(path, c); err != nil {
				log.Warn("hub: persist engine list failed", "path", path, "err", err)
			}
		})
	}
	if err := srv.ListenAndServe(ctx); err != nil {
		fatal(log, err)
	}
	_ = srv.Close()
}

// runInit writes the hub config. Fields not passed are inherited from an
// existing config at the same path, so init can be re-run to add an engine.
func runInit(args []string) {
	fs := flag.NewFlagSet("uci_hub init", flag.ExitOnError)
	configPath := fs.String("config", "", "path to write (default: beside the binary)")
	host := fs.String("host", "", "listen host")
	port := fs.Int("port", 0, "listen port")
	listen := fs.String("listen", "", "full listen address")
	enginePaths := stringSliceFlag(fs, "engine-path", "local UCI engine binary; repeatable")
	engineArgs := stringSliceFlag(fs, "engine-arg", "argument for the --engine-path engines (repeatable)")
	engineMax := fs.Int("engine-max-sessions", 0, "max concurrent sessions per engine")
	token := fs.String("token", "", "shared token for ws-ucinet peers and the console")
	adminToken := fs.String("admin-token", "", "token required by the admin surface (default: $ADMIN_TOKEN)")
	_ = fs.Parse(args)

	path := *configPath
	if path == "" {
		p, err := config.DefaultHubConfigPath()
		if err != nil {
			fmt.Fprintln(os.Stderr, "uci_hub init:", err)
			os.Exit(1)
		}
		path = p
	}

	cfg := hub.DefaultConfig()
	if existingPath := config.ResolveHubConfig(*configPath); existingPath != "" {
		if existing, err := config.LoadHub(existingPath); err == nil {
			cfg = existing
		}
	}
	cfg.BaseDir = configDir(path)
	if *listen != "" {
		cfg.Listen = *listen
	} else if *host != "" || *port != 0 {
		cfg.Listen = applyListen(cfg.Listen, *host, *port)
	}
	if len(*enginePaths) > 0 {
		applyEngineFlags(&cfg, *enginePaths, *engineArgs, *engineMax)
	} else if *engineMax != 0 {
		for i := range cfg.Engines {
			cfg.Engines[i].MaxSessions = *engineMax
		}
	}
	if *token != "" {
		cfg.Token = *token
	}
	if *adminToken != "" {
		cfg.AdminToken = *adminToken
	}
	if err := cfg.Validate(); err != nil {
		fmt.Fprintln(os.Stderr, "uci_hub init:", err)
		os.Exit(2)
	}
	if err := config.WriteHubConfig(path, cfg); err != nil {
		fmt.Fprintln(os.Stderr, "uci_hub init:", err)
		os.Exit(1)
	}

	fmt.Printf("wrote %s\n", path)
	fmt.Printf("  listen = %s\n", cfg.Listen)
	if len(cfg.Engines) == 0 {
		fmt.Println("  engines = (none — inbound provider slots only)")
	}
	for _, e := range cfg.Engines {
		fmt.Printf("  engine %s = %s (max %d)\n", e.ID, e.Path, e.MaxSessions)
	}
	if cfg.Token != "" {
		fmt.Println("  token = <set>")
	}
	if cfg.AdminToken != "" {
		fmt.Println("  admin_token = <set>")
	}
	fmt.Printf("  state = %s\n", config.DefaultStatePath(path))
	fmt.Println("launch the hub with no arguments to use it.")
}

// runConfig prints the effective configuration.
func runConfig(args []string) {
	fs := flag.NewFlagSet("uci_hub config", flag.ExitOnError)
	configPath := fs.String("config", "", "path to read (default: beside the binary)")
	_ = fs.Parse(args)

	path := config.ResolveHubConfig(*configPath)
	cfg, err := config.LoadHub(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, "uci_hub config:", err)
		os.Exit(1)
	}
	if err := cfg.Validate(); err != nil {
		fmt.Fprintln(os.Stderr, "uci_hub config:", err)
		os.Exit(2)
	}
	if path == "" {
		fmt.Println("config = (none — defaults)")
	} else {
		fmt.Printf("config = %s\n", path)
	}
	fmt.Printf("listen = %s\n", cfg.Listen)
	fmt.Printf("token = %s\n", redact(cfg.Token))
	fmt.Printf("admin_token = %s\n", redact(cfg.AdminToken))
	fmt.Printf("state = %s\n", config.DefaultStatePath(path))
	if len(cfg.Engines) == 0 {
		fmt.Println("engines = (none)")
	}
	for _, e := range cfg.Engines {
		state := "enabled"
		if e.Disabled {
			state = "disabled"
		}
		fmt.Printf("engine.%s = %s (max %d, %s)\n", e.ID, e.Path, e.MaxSessions, state)
		if len(e.Options) > 0 {
			fmt.Printf("  options = %s\n", joinOptions(e.Options))
		}
	}
}

// applyListen merges --host/--port into an existing listen address.
func applyListen(addr, host string, port int) string {
	curHost, curPort := "0.0.0.0", "11717"
	if i := strings.LastIndex(addr, ":"); i >= 0 {
		curHost, curPort = addr[:i], addr[i+1:]
	}
	if host != "" {
		curHost = host
	}
	if port != 0 {
		curPort = fmt.Sprint(port)
	}
	return curHost + ":" + curPort
}

// applyEngineFlags replaces the engine list with one entry per --engine-path.
func applyEngineFlags(cfg *hub.Config, paths, args []string, max int) {
	cfg.Engines = nil
	for _, p := range paths {
		// A path typed on the command line is relative to the shell that ran
		// it, not to hub.toml; pin it while we still know the working dir.
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		cfg.Engines = append(cfg.Engines, hub.EngineConfig{
			Path:        p,
			Args:        append([]string(nil), args...),
			MaxSessions: max,
		})
	}
}

// configDir is the directory relative engine paths in the config file are
// taken from. No config file means the working directory.
func configDir(path string) string {
	if path == "" {
		return ""
	}
	return filepath.Dir(path)
}

func redact(token string) string {
	if token == "" {
		return "(none)"
	}
	return "<set>"
}

func joinOptions(options map[string]string) string {
	names := make([]string, 0, len(options))
	for name := range options {
		names = append(names, name)
	}
	sortStrings(names)
	parts := make([]string, 0, len(names))
	for _, name := range names {
		parts = append(parts, name+"="+options[name])
	}
	return strings.Join(parts, ", ")
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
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
