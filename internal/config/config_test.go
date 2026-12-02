package config_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"uci_hub/internal/config"
)

func writeTemp(t *testing.T, name, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write %s: %v", name, err)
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

func TestLoadNode(t *testing.T) {
	path := writeTemp(t, "node.toml", `
role = "node"
listen = "0.0.0.0:2717"
engine_path = "/opt/engine/pikafish"
engine_type = "pikafish"
max_sessions = 6
queueing = true
ready_timeout = "45s"

[options]
Threads = "12"
Hash = "2048"
`)
	cfg, err := config.LoadNode(path)
	if err != nil {
		t.Fatalf("LoadNode: %v", err)
	}
	if cfg.Listen != "0.0.0.0:2717" || cfg.EnginePath != "/opt/engine/pikafish" || !cfg.Queueing {
		t.Fatalf("cfg = %+v", cfg)
	}
	if cfg.MaxSessions != 6 || cfg.ReadyTimeout != 45*time.Second {
		t.Fatalf("cfg = %+v", cfg)
	}
	if cfg.Options["Threads"] != "12" || cfg.Options["Hash"] != "2048" {
		t.Fatalf("options = %+v", cfg.Options)
	}
}

func TestLoadGateway(t *testing.T) {
	path := writeTemp(t, "gateway.toml", `
role = "gateway"
listen = "0.0.0.0:1717"
token = "t"

[[backends]]
addr = "nodeA:1717"
engine_type = "pikafish"
weight = 2
max_sessions = 4

[[backends]]
addr = "gwB:1717"
engine_type = "stockfish"

[policy]
lifecycle = "pool"
pool_size = 2
allocation = "queue"
scheduler = "weighted"
resume_window = "90s"
queue_timeout = "10s"

[billing]
enabled = true
metering = "count"
file = "/var/log/usage.jsonl"
`)
	cfg, err := config.LoadGateway(path)
	if err != nil {
		t.Fatalf("LoadGateway: %v", err)
	}
	if len(cfg.Backends) != 2 || cfg.Backends[0].Addr != "nodeA:1717" || cfg.Backends[1].Weight != 0 {
		t.Fatalf("backends = %+v", cfg.Backends)
	}
	if cfg.Policy.Lifecycle != "pool" || cfg.Policy.PoolSize != 2 || cfg.Policy.Scheduler != "weighted" {
		t.Fatalf("policy = %+v", cfg.Policy)
	}
	if cfg.Policy.ResumeWindow != 90 || cfg.Policy.QueueTimeout != 10 {
		t.Fatalf("durations = %+v", cfg.Policy)
	}
	if !cfg.Billing.Enabled || cfg.Billing.Metering != "count" {
		t.Fatalf("billing = %+v", cfg.Billing)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

func TestLoadInvalidDuration(t *testing.T) {
	path := writeTemp(t, "shell.toml", `reconnect_window = "soon"`)
	if _, err := config.LoadShell(path); err == nil {
		t.Fatal("expected duration parse error")
	}
}
