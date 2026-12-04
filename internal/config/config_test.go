package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"uci_hub/internal/hub"
	"uci_hub/internal/shell"
)

func writeTemp(t *testing.T, name, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return path
}

func TestLoadShell(t *testing.T) {
	path := writeTemp(t, "shell.toml", `
addr = "ws://192.168.1.5:11717/uci_net"
token = "secret"
mode = "server"
max_sessions = 4
ping_interval = "5s"
idle_timeout = "45s"

[env]
https_proxy = "http://127.0.0.1:7897"

[engine]
path = "/opt/pikafish"
args = ["--eval", "net.nnue"]

[engine.options]
Threads = "8"
`)
	cfg, err := LoadShell(path)
	if err != nil {
		t.Fatalf("LoadShell: %v", err)
	}
	if cfg.Addr != "ws://192.168.1.5:11717/uci_net" || cfg.Token != "secret" {
		t.Fatalf("addr/token = %q %q", cfg.Addr, cfg.Token)
	}
	if cfg.Mode != shell.ModeServer || cfg.MaxSessions != 4 {
		t.Fatalf("mode/max_sessions = %q %d", cfg.Mode, cfg.MaxSessions)
	}
	if cfg.PingInterval != 5*time.Second || cfg.IdleTimeout != 45*time.Second {
		t.Fatalf("durations = %v %v", cfg.PingInterval, cfg.IdleTimeout)
	}
	if cfg.Engine.Path != "/opt/pikafish" || len(cfg.Engine.Args) != 2 || cfg.Engine.Options["Threads"] != "8" {
		t.Fatalf("engine = %+v", cfg.Engine)
	}
	if len(cfg.Env) != 1 || cfg.Env[0] != "https_proxy=http://127.0.0.1:7897" {
		t.Fatalf("env = %v", cfg.Env)
	}
}

func TestLoadShellDefaults(t *testing.T) {
	cfg, err := LoadShell("")
	if err != nil {
		t.Fatalf("LoadShell: %v", err)
	}
	if cfg.Mode != shell.ModeClient || cfg.MaxSessions != 1 {
		t.Fatalf("defaults = %+v", cfg)
	}
	if cfg.PingInterval != 5*time.Second {
		t.Fatalf("ping interval = %v", cfg.PingInterval)
	}
}

func TestLoadHub(t *testing.T) {
	path := writeTemp(t, "hub.toml", `
listen = "0.0.0.0:9000"
token = "hubtoken"

[[engines]]
name = "pikafish"
path = "/opt/pikafish"
args = ["--threads", "8"]
max_sessions = 6

[engines.options]
Hash = "1024"

[[engines]]
name = "stockfish"
path = "/opt/stockfish"
disabled = true
`)
	cfg, err := LoadHub(path)
	if err != nil {
		t.Fatalf("LoadHub: %v", err)
	}
	if cfg.Listen != "0.0.0.0:9000" || cfg.Token != "hubtoken" {
		t.Fatalf("listen/token = %q %q", cfg.Listen, cfg.Token)
	}
	if len(cfg.Engines) != 2 {
		t.Fatalf("engines = %+v", cfg.Engines)
	}
	first := cfg.Engines[0]
	if first.Path != "/opt/pikafish" || first.MaxSessions != 6 || first.Options["Hash"] != "1024" || first.Name != "pikafish" {
		t.Fatalf("engine[0] = %+v", first)
	}
	if len(first.Args) != 2 {
		t.Fatalf("args = %v", first.Args)
	}
	if !cfg.Engines[1].Disabled || cfg.Engines[1].Path != "/opt/stockfish" {
		t.Fatalf("engine[1] = %+v", cfg.Engines[1])
	}
}

func TestWriteHubRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hub.toml")
	want := hub.DefaultConfig()
	want.Listen = "127.0.0.1:1234"
	want.AdminToken = "admin-secret"
	want.Engines = []hub.EngineConfig{
		{
			ID:          "sh",
			Name:        "sh",
			Path:        "/bin/sh",
			MaxSessions: 3,
			Options:     map[string]string{"Threads": "4"},
		},
		{
			ID:       "sh2",
			Name:     "second",
			Path:     "/bin/sh",
			Disabled: true,
		},
	}
	if err := WriteHubConfig(path, want); err != nil {
		t.Fatalf("WriteHubConfig: %v", err)
	}
	got, err := LoadHub(path)
	if err != nil {
		t.Fatalf("LoadHub: %v", err)
	}
	if got.Listen != want.Listen || got.AdminToken != "admin-secret" || len(got.Engines) != 2 {
		t.Fatalf("round trip = %+v", got)
	}
	eng := got.Engines[0]
	if eng.Path != "/bin/sh" || eng.MaxSessions != 3 || eng.ID != "sh" {
		t.Fatalf("engine = %+v", eng)
	}
	if eng.Options["Threads"] != "4" {
		t.Fatalf("options = %v", eng.Options)
	}
	if second := got.Engines[1]; !second.Disabled || second.ID != "sh2" || second.Name != "second" {
		t.Fatalf("second engine = %+v", second)
	}
}

func TestWriteShellRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shell.toml")
	want := shell.DefaultConfig()
	want.Addr = "wss://127.0.0.1:11717/uci_net"
	want.Mode = shell.ModeServer
	want.Insecure = true
	want.CAFile = "/tmp/ca.pem"
	want.MaxSessions = 2
	want.Engine.Path = "/bin/sh"
	want.Engine.Options = map[string]string{"Threads": "2"}
	if err := WriteShellConfig(path, want); err != nil {
		t.Fatalf("WriteShellConfig: %v", err)
	}
	got, err := LoadShell(path)
	if err != nil {
		t.Fatalf("LoadShell: %v", err)
	}
	if got.Addr != want.Addr || got.Mode != want.Mode || got.MaxSessions != 2 || got.Engine.Path != "/bin/sh" {
		t.Fatalf("round trip = %+v", got)
	}
	if !got.Insecure || got.CAFile != want.CAFile {
		t.Fatalf("tls options = insecure %v, ca %q", got.Insecure, got.CAFile)
	}
	if got.Engine.Options["Threads"] != "2" {
		t.Fatalf("options = %v", got.Engine.Options)
	}
}

func TestShellValidateRequiresEngineForServer(t *testing.T) {
	cfg := shell.DefaultConfig()
	cfg.Addr = "ws://127.0.0.1:1/uci_net"
	cfg.Mode = shell.ModeServer
	if err := cfg.Validate(); err == nil {
		t.Fatal("server mode without an engine path should fail")
	}
	cfg.Engine.Path = "/bin/sh"
	if err := cfg.Validate(); err != nil {
		t.Fatalf("server mode with an engine path: %v", err)
	}
}

func TestDefaultStatePath(t *testing.T) {
	if got := DefaultStatePath("/etc/uci/hub.toml"); got != "/etc/uci/hub-state.json" {
		t.Fatalf("state path = %q", got)
	}
	if got := DefaultStatePath(""); got != "hub-state.json" {
		t.Fatalf("state path = %q", got)
	}
}

func TestResolveConfigOrder(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "uci_cli")
	if err := os.WriteFile(exe, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := executablePath
	executablePath = func() (string, error) { return exe, nil }
	defer func() { executablePath = old }()

	// Nothing beside the binary: no config.
	if got := ResolveShellConfig(""); got != "" {
		t.Fatalf("resolve = %q, want empty", got)
	}
	// A file beside the binary wins over nothing.
	beside := filepath.Join(dir, "shell.toml")
	if err := os.WriteFile(beside, []byte(""), 0o600); err != nil {
		t.Fatal(err)
	}
	// ExecutableDir resolves symlinks, so the expected path does too.
	besideResolved, err := filepath.EvalSymlinks(beside)
	if err != nil {
		t.Fatal(err)
	}
	if got := ResolveShellConfig(""); got != besideResolved {
		t.Fatalf("resolve = %q, want %q", got, besideResolved)
	}
	// The environment variable wins over the file beside the binary.
	envPath := filepath.Join(dir, "other.toml")
	t.Setenv("UCI_CLI_CONFIG", envPath)
	if got := ResolveShellConfig(""); got != envPath {
		t.Fatalf("resolve = %q, want %q", got, envPath)
	}
	// An explicit path wins over everything.
	explicit := filepath.Join(dir, "explicit.toml")
	if got := ResolveShellConfig(explicit); got != explicit {
		t.Fatalf("resolve = %q, want %q", got, explicit)
	}
}

func TestLoadRejectsBadDuration(t *testing.T) {
	path := writeTemp(t, "shell.toml", `addr = "ws://x:1/uci_net"
ping_interval = "soon"
`)
	if _, err := LoadShell(path); err == nil {
		t.Fatal("invalid duration should fail")
	}
}

// A relative engine path in shell.toml is resolved against the directory
// holding shell.toml, so a GUI launching the binary from another working
// directory still finds the engine.
func TestLoadShellResolvesEnginePathAgainstConfigDir(t *testing.T) {
	dir := t.TempDir()
	engines := filepath.Join(dir, "engines")
	if err := os.MkdirAll(engines, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "shell.toml")
	body := `addr = "ws://127.0.0.1:11717/uci_net"
mode = "server"
[engine]
path = "engines/fakefish"
`
	if err := os.WriteFile(cfgPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadShell(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(engines, "fakefish")
	if cfg.Engine.Path != want {
		t.Fatalf("engine path = %q, want %q", cfg.Engine.Path, want)
	}

	// An absolute path passes through untouched.
	absBody := "addr = \"ws://127.0.0.1:11717/uci_net\"\nmode = \"server\"\n[engine]\npath = \"" + want + "\"\n"
	if err := os.WriteFile(cfgPath, []byte(absBody), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err = LoadShell(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Engine.Path != want {
		t.Fatalf("absolute engine path = %q, want %q", cfg.Engine.Path, want)
	}
}
