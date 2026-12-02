// Package config loads TOML configuration files and resolves them into the
// role configs owned by the shell, node and gateway packages. TOML durations
// are strings ("60s"); the role configs use time.Duration internally.
package config

import (
	"fmt"
	"os"
	"time"

	"github.com/BurntSushi/toml"

	"uci_hub/internal/gateway"
	"uci_hub/internal/node"
	"uci_hub/internal/shell"
)

type shellFile struct {
	Addr            string `toml:"addr"`
	Token           string `toml:"token"`
	ReconnectWindow string `toml:"reconnect_window"`
	PingInterval    string `toml:"ping_interval"`
	IdleTimeout     string `toml:"idle_timeout"`
}

// LoadShell loads shell.toml. An empty path returns defaults.
func LoadShell(path string) (shell.Config, error) {
	cfg := shell.DefaultConfig()
	if path == "" {
		return cfg, nil
	}
	var f shellFile
	if _, err := toml.DecodeFile(path, &f); err != nil {
		return cfg, fmt.Errorf("config: %w", err)
	}
	if f.Addr != "" {
		cfg.Addr = f.Addr
	}
	if f.Token != "" {
		cfg.Token = f.Token
	}
	var err error
	if cfg.ReconnectWindow, err = parseDur(f.ReconnectWindow, cfg.ReconnectWindow); err != nil {
		return cfg, err
	}
	if cfg.PingInterval, err = parseDur(f.PingInterval, cfg.PingInterval); err != nil {
		return cfg, err
	}
	if cfg.IdleTimeout, err = parseDur(f.IdleTimeout, cfg.IdleTimeout); err != nil {
		return cfg, err
	}
	if cfg.Addr == "" {
		cfg.Addr = os.Getenv("UCI_HUB_ADDR")
	}
	if cfg.Token == "" {
		cfg.Token = os.Getenv("UCI_HUB_TOKEN")
	}
	return cfg, nil
}

type nodeFile struct {
	Role         string            `toml:"role"`
	Listen       string            `toml:"listen"`
	Token        string            `toml:"token"`
	EnginePath   string            `toml:"engine_path"`
	EngineArgs   []string          `toml:"engine_args"`
	EngineEnv    []string          `toml:"engine_env"`
	EngineType   string            `toml:"engine_type"`
	Options      map[string]string `toml:"options"`
	MaxSessions  int               `toml:"max_sessions"`
	Queueing     bool              `toml:"queueing"`
	QueueTimeout string            `toml:"queue_timeout"`
	ReadyTimeout string            `toml:"ready_timeout"`
	ReadTimeout  string            `toml:"read_timeout"`
}

// LoadNode loads node.toml. An empty path returns defaults.
func LoadNode(path string) (node.Config, error) {
	cfg := node.DefaultConfig()
	if path == "" {
		return cfg, nil
	}
	var f nodeFile
	if _, err := toml.DecodeFile(path, &f); err != nil {
		return cfg, fmt.Errorf("config: %w", err)
	}
	if f.Listen != "" {
		cfg.Listen = f.Listen
	}
	cfg.Token = f.Token
	cfg.EnginePath = f.EnginePath
	cfg.EngineArgs = f.EngineArgs
	cfg.EngineEnv = f.EngineEnv
	cfg.EngineType = f.EngineType
	if f.Options != nil {
		cfg.Options = f.Options
	}
	if f.MaxSessions > 0 {
		cfg.MaxSessions = f.MaxSessions
	}
	cfg.Queueing = f.Queueing
	var err error
	if cfg.QueueTimeout, err = parseDur(f.QueueTimeout, cfg.QueueTimeout); err != nil {
		return cfg, err
	}
	if cfg.ReadyTimeout, err = parseDur(f.ReadyTimeout, cfg.ReadyTimeout); err != nil {
		return cfg, err
	}
	if cfg.ReadTimeout, err = parseDur(f.ReadTimeout, cfg.ReadTimeout); err != nil {
		return cfg, err
	}
	return cfg, nil
}

type gatewayFile struct {
	Role      string                  `toml:"role"`
	Listen    string                  `toml:"listen"`
	WebListen string                  `toml:"web_listen"`
	Token     string                  `toml:"token"`
	Backends  []gateway.BackendConfig `toml:"backends"`
	Policy    policyFile              `toml:"policy"`
	Billing   billingFile             `toml:"billing"`
}

type policyFile struct {
	Lifecycle    string `toml:"lifecycle"`
	PoolSize     int    `toml:"pool_size"`
	Allocation   string `toml:"allocation"`
	Scheduler    string `toml:"scheduler"`
	ResumeWindow string `toml:"resume_window"`
	QueueTimeout string `toml:"queue_timeout"`
	ShellPath    string `toml:"shell_path"`
}

type billingFile struct {
	Enabled  bool   `toml:"enabled"`
	Metering string `toml:"metering"`
	File     string `toml:"file"`
}

// LoadGateway loads gateway.toml. An empty path returns defaults.
func LoadGateway(path string) (gateway.Config, error) {
	cfg := gateway.DefaultConfig()
	if path == "" {
		return cfg, nil
	}
	var f gatewayFile
	if _, err := toml.DecodeFile(path, &f); err != nil {
		return cfg, fmt.Errorf("config: %w", err)
	}
	if f.Listen != "" {
		cfg.Listen = f.Listen
	}
	cfg.WebListen = f.WebListen
	cfg.Token = f.Token
	cfg.Backends = f.Backends
	if f.Policy.Lifecycle != "" {
		cfg.Policy.Lifecycle = f.Policy.Lifecycle
	}
	if f.Policy.PoolSize > 0 {
		cfg.Policy.PoolSize = f.Policy.PoolSize
	}
	if f.Policy.Allocation != "" {
		cfg.Policy.Allocation = f.Policy.Allocation
	}
	if f.Policy.Scheduler != "" {
		cfg.Policy.Scheduler = f.Policy.Scheduler
	}
	cfg.Policy.ShellPath = f.Policy.ShellPath
	if d, err := parseDuration(f.Policy.ResumeWindow); err == nil && d > 0 {
		cfg.Policy.ResumeWindow = int64(d / time.Second)
	} else if err != nil {
		return cfg, err
	}
	if d, err := parseDuration(f.Policy.QueueTimeout); err == nil && d > 0 {
		cfg.Policy.QueueTimeout = int64(d / time.Second)
	} else if err != nil {
		return cfg, err
	}
	cfg.Billing = gateway.BillingConfig{Enabled: f.Billing.Enabled, Metering: f.Billing.Metering, File: f.Billing.File}
	if cfg.Billing.Metering == "" {
		cfg.Billing.Metering = "duration"
	}
	return cfg, nil
}

func parseDur(s string, def time.Duration) (time.Duration, error) {
	if s == "" {
		return def, nil
	}
	d, err := parseDuration(s)
	if err != nil {
		return def, err
	}
	return d, nil
}

func parseDuration(s string) (time.Duration, error) {
	if s == "" {
		return 0, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("config: invalid duration %q: %w", s, err)
	}
	if d < 0 {
		return 0, fmt.Errorf("config: negative duration %q", s)
	}
	return d, nil
}
