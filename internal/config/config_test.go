package config_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"uci_hub/internal/config"
	"uci_hub/internal/gateway"
	"uci_hub/internal/shell"
)

func writeTemp(t *testing.T, name, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return path
}

// fakeExecutable creates an executable file so engine path validation passes.
func fakeExecutable(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "engine.sh")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("write engine: %v", err)
	}
	return path
}

func TestLoadShell(t *testing.T) {
	path := writeTemp(t, "shell.toml", `
addr = "gw.example:1717"
token = "secret"
reconnect_window = "90s"
ping_interval = "10s"
idle_timeout = "30s"
`)
	cfg, err := config.LoadShell(path)
	if err != nil {
		t.Fatalf("LoadShell: %v", err)
	}
	if cfg.Addr != "gw.example:1717" || cfg.Token != "secret" {
		t.Fatalf("cfg = %+v", cfg)
	}
	if cfg.ReconnectWindow != 90*time.Second || cfg.PingInterval != 10*time.Second || cfg.IdleTimeout != 30*time.Second {
		t.Fatalf("durations = %+v", cfg)
	}
}

func TestLoadShellDefaults(t *testing.T) {
	cfg, err := config.LoadShell("")
	if err != nil {
		t.Fatalf("LoadShell defaults: %v", err)
	}
	if cfg.ReconnectWindow != 60*time.Second || cfg.PingInterval != 20*time.Second {
		t.Fatalf("defaults = %+v", cfg)
	}
}

func TestLoadGateway(t *testing.T) {
	enginePath := fakeExecutable(t)
	path := writeTemp(t, "gateway.toml", fmt.Sprintf(`
role = "gateway"
listen = "0.0.0.0:1717"
token = "t"

[[backends]]
addr = "nodeA:1717"
engine_type = "pikafish"
weight = 2
max_sessions = 4

[[backends]]
name = "alice-rig"
addr = "gwB:1717"
engine_type = "stockfish"

[engine]
name = "box-1"
path = %q
type = "pikafish"
max_sessions = 6
ready_timeout = "45s"

[engine.options]
Threads = "12"
Hash = "2048"

[upstream]
url = "https://boss.example:11717"
token = "up"
mode = "provider"
node_id = "compute-1"
interval = "20s"

[policy]
lifecycle = "pool"
pool_size = 2
allocation = "queue"
scheduler = "weighted"
resume_window = "90s"
queue_timeout = "10s"
max_hops = 2

[billing]
enabled = true
metering = "count"
file = "/var/log/usage.jsonl"
`, enginePath))
	cfg, err := config.LoadGateway(path)
	if err != nil {
		t.Fatalf("LoadGateway: %v", err)
	}
	if len(cfg.Backends) != 2 || cfg.Backends[0].Addr != "nodeA:1717" || cfg.Backends[1].Weight != 0 {
		t.Fatalf("backends = %+v", cfg.Backends)
	}
	if cfg.Backends[1].Name != "alice-rig" || cfg.Backends[0].Name != "" {
		t.Fatalf("backend names = %+v", cfg.Backends)
	}
	if cfg.Engine.Name != "box-1" || cfg.Engine.Path != enginePath || cfg.Engine.Type != "pikafish" || cfg.Engine.MaxSessions != 6 {
		t.Fatalf("engine = %+v", cfg.Engine)
	}
	if cfg.Engine.ReadyTimeout != 45*time.Second || cfg.Engine.Options["Threads"] != "12" {
		t.Fatalf("engine details = %+v", cfg.Engine)
	}
	if cfg.Upstream.URL != "https://boss.example:11717" || cfg.Upstream.Mode != "provider" || cfg.Upstream.NodeID != "compute-1" || cfg.Upstream.Interval != 20*time.Second {
		t.Fatalf("upstream = %+v", cfg.Upstream)
	}
	if cfg.Policy.Lifecycle != "pool" || cfg.Policy.PoolSize != 2 || cfg.Policy.Scheduler != "weighted" {
		t.Fatalf("policy = %+v", cfg.Policy)
	}
	if cfg.Policy.ResumeWindow != 90 || cfg.Policy.QueueTimeout != 10 || cfg.Policy.MaxHops != 2 {
		t.Fatalf("policy durations = %+v", cfg.Policy)
	}
	if !cfg.Billing.Enabled || cfg.Billing.Metering != "count" {
		t.Fatalf("billing = %+v", cfg.Billing)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

func TestLoadGatewayRejectsMissingEngine(t *testing.T) {
	path := writeTemp(t, "gateway.toml", `
[engine]
path = "/does/not/exist"
`)
	cfg, err := config.LoadGateway(path)
	if err != nil {
		t.Fatalf("LoadGateway: %v", err)
	}
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected a missing engine path to fail validation")
	}
}

func TestLoadInvalidDuration(t *testing.T) {
	path := writeTemp(t, "shell.toml", `reconnect_window = "soon"`)
	if _, err := config.LoadShell(path); err == nil {
		t.Fatal("expected duration parse error")
	}
}

func TestWriteShellConfigRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "shell.toml")
	in := shell.DefaultConfig()
	in.Addr = "ws://gw.example:11717"
	in.Token = "tok"
	in.ReconnectWindow = 45 * time.Second
	if err := config.WriteShellConfig(path, in); err != nil {
		t.Fatalf("WriteShellConfig: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Fatalf("mode = %o, want 600", mode)
	}
	out, err := config.LoadShell(path)
	if err != nil {
		t.Fatalf("LoadShell: %v", err)
	}
	if out.Addr != in.Addr || out.Token != in.Token || out.ReconnectWindow != in.ReconnectWindow {
		t.Fatalf("round trip mismatch: %+v", out)
	}
}

func TestShellEnvRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shell.toml")
	in := shell.DefaultConfig()
	in.Addr = "ws://gw.example:11717"
	in.Env = []string{"http_proxy=http://127.0.0.1:1080", "NO_PROXY=1"}
	if err := config.WriteShellConfig(path, in); err != nil {
		t.Fatalf("WriteShellConfig: %v", err)
	}
	out, err := config.LoadShell(path)
	if err != nil {
		t.Fatalf("LoadShell: %v", err)
	}
	if got, want := strings.Join(out.Env, ","), "NO_PROXY=1,http_proxy=http://127.0.0.1:1080"; got != want {
		t.Fatalf("env = %q, want %q", got, want)
	}
}

func TestGatewayEnvForms(t *testing.T) {
	enginePath := fakeExecutable(t)
	// [engine.env] as a table, [upstream.env] as a table, then a second file
	// with the list form init writes.
	tests := []struct {
		name, engineEnv, upstreamEnv string
	}{
		{"table", "[engine.env]\nLD_LIBRARY_PATH = \"/opt/lib\"", "[upstream.env]\nhttp_proxy = \"http://127.0.0.1:1080\""},
		{"list", "env = [\"LD_LIBRARY_PATH=/opt/lib\", \"PORT=1\"]", "env = [\"http_proxy=http://127.0.0.1:1080\"]"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := writeTemp(t, "gateway.toml", fmt.Sprintf(`
listen = "0.0.0.0:11717"

[engine]
path = %q
type = "pikafish"
%s

[upstream]
url = "ws://boss:11717"
mode = "provider"
%s
`, enginePath, tt.engineEnv, tt.upstreamEnv))
			cfg, err := config.LoadGateway(path)
			if err != nil {
				t.Fatalf("LoadGateway: %v", err)
			}
			if len(cfg.Engine.Env) == 0 || !strings.HasPrefix(cfg.Engine.Env[0], "LD_LIBRARY_PATH=/opt/lib") {
				t.Fatalf("engine env = %q", cfg.Engine.Env)
			}
			if len(cfg.Upstream.Env) != 1 || cfg.Upstream.Env[0] != "http_proxy=http://127.0.0.1:1080" {
				t.Fatalf("upstream env = %q", cfg.Upstream.Env)
			}
		})
	}
}

func TestGatewayRejectsNonStringEnv(t *testing.T) {
	enginePath := fakeExecutable(t)
	path := writeTemp(t, "gateway.toml", fmt.Sprintf(`
[engine]
path = %q
[engine.env]
PORT = 1
`, enginePath))
	if _, err := config.LoadGateway(path); err == nil || !strings.Contains(err.Error(), "must be a string") {
		t.Fatalf("LoadGateway accepted a non-string env: %v", err)
	}
}

func TestWriteGatewayConfigRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "gateway.toml")
	enginePath := fakeExecutable(t)
	in := gateway.DefaultConfig()
	in.Listen = "0.0.0.0:9001"
	in.Token = "tok"
	in.Engine = gateway.EngineConfig{
		Name:         "box-1",
		Path:         enginePath,
		Type:         "pikafish",
		MaxSessions:  4,
		ReadyTimeout: 20 * time.Second,
		Options:      map[string]string{"Threads": "8"},
		Env:          []string{"LD_LIBRARY_PATH=/opt/lib"},
	}
	in.Upstream = gateway.UpstreamConfig{URL: "http://boss:11717", Token: "up", Mode: "provider", NodeID: "compute-1", Interval: 15 * time.Second,
		Env: []string{"http_proxy=http://127.0.0.1:1080"}}
	in.Backends = []gateway.BackendConfig{{Name: "peer-rig", Addr: "peer:11717", EngineType: "stockfish"}}
	if err := config.WriteGatewayConfig(path, in); err != nil {
		t.Fatalf("WriteGatewayConfig: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Fatalf("mode = %o, want 600", mode)
	}
	out, err := config.LoadGateway(path)
	if err != nil {
		t.Fatalf("LoadGateway: %v", err)
	}
	if out.Listen != in.Listen || out.Token != in.Token {
		t.Fatalf("round trip mismatch: %+v", out)
	}
	if out.Engine.Path != enginePath || out.Engine.MaxSessions != 4 || out.Engine.Options["Threads"] != "8" || out.Engine.Name != "box-1" {
		t.Fatalf("engine mismatch: %+v", out.Engine)
	}
	if out.Upstream.URL != in.Upstream.URL || out.Upstream.Mode != "provider" || out.Upstream.NodeID != "compute-1" || out.Upstream.Interval != 15*time.Second {
		t.Fatalf("upstream mismatch: %+v", out.Upstream)
	}
	if len(out.Backends) != 1 || out.Backends[0].Addr != "peer:11717" || out.Backends[0].Name != "peer-rig" {
		t.Fatalf("backends mismatch: %+v", out.Backends)
	}
	if len(out.Engine.Env) != 1 || out.Engine.Env[0] != "LD_LIBRARY_PATH=/opt/lib" {
		t.Fatalf("engine env mismatch: %q", out.Engine.Env)
	}
	if len(out.Upstream.Env) != 1 || out.Upstream.Env[0] != "http_proxy=http://127.0.0.1:1080" {
		t.Fatalf("upstream env mismatch: %q", out.Upstream.Env)
	}
}

func TestDefaultStatePath(t *testing.T) {
	if got := config.DefaultStatePath(""); got != "gateway-state.json" {
		t.Fatalf("no config = %q", got)
	}
	got := config.DefaultStatePath("/etc/uci_hub/gw2.toml")
	if got != "/etc/uci_hub/gw2-state.json" {
		t.Fatalf("derived = %q", got)
	}
}

func TestResolveShellConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("UCI_HUB_CONFIG", "")

	// Explicit path wins outright.
	if got := config.ResolveShellConfig("/tmp/x.toml"); got != "/tmp/x.toml" {
		t.Fatalf("explicit = %q", got)
	}

	// No file anywhere: empty.
	if got := config.ResolveShellConfig(""); got != "" {
		t.Fatalf("expected empty, got %q", got)
	}

	// $UCI_HUB_CONFIG is honoured.
	t.Setenv("UCI_HUB_CONFIG", "/tmp/env.toml")
	if got := config.ResolveShellConfig(""); got != "/tmp/env.toml" {
		t.Fatalf("env = %q", got)
	}
	t.Setenv("UCI_HUB_CONFIG", "")

	// A file at the default path is discovered.
	def, err := config.DefaultShellConfigPath()
	if err != nil {
		t.Fatalf("DefaultShellConfigPath: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(def), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(def, []byte(`addr = "127.0.0.1:11717"`+"\n"), 0o600); err != nil {
		t.Fatalf("write default: %v", err)
	}
	if got := config.ResolveShellConfig(""); got != def {
		t.Fatalf("default = %q, want %q", got, def)
	}
}
