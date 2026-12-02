// Package config loads TOML configuration files and resolves them into the
// role configs owned by the shell, node and gateway packages. TOML durations
// are strings ("60s"); the role configs use time.Duration internally.
package config

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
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

// DefaultShellConfigPath is where `uci_shell init` writes the config and where
// a flag-less launch looks for it: <UserConfigDir>/uci_hub/shell.toml
// (macOS: ~/Library/Application Support, Linux: ~/.config, Windows: %AppData%).
func DefaultShellConfigPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("config: locate user config dir: %w", err)
	}
	return filepath.Join(dir, "uci_hub", "shell.toml"), nil
}

// ResolveShellConfig picks which config file LoadShell should read:
//  1. an explicit --config path,
//  2. $UCI_HUB_CONFIG if set,
//  3. the default per-user path, if it exists,
//  4. "" (defaults only).
func ResolveShellConfig(explicit string) string {
	if explicit != "" {
		return explicit
	}
	if env := os.Getenv("UCI_HUB_CONFIG"); env != "" {
		return env
	}
	def, err := DefaultShellConfigPath()
	if err != nil {
		return ""
	}
	if _, err := os.Stat(def); err == nil {
		return def
	}
	return ""
}

// WriteShellConfig writes cfg to path as TOML (0600 — it may hold a token),
// creating parent directories as needed.
func WriteShellConfig(path string, cfg shell.Config) error {
	if path == "" {
		return fmt.Errorf("config: empty shell config path")
	}
	var buf bytes.Buffer
	enc := toml.NewEncoder(&buf)
	if err := enc.Encode(shellFile{
		Addr:            cfg.Addr,
		Token:           cfg.Token,
		ReconnectWindow: cfg.ReconnectWindow.String(),
		PingInterval:    cfg.PingInterval.String(),
		IdleTimeout:     cfg.IdleTimeout.String(),
	}); err != nil {
		return fmt.Errorf("config: encode shell config: %w", err)
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("config: create %s: %w", dir, err)
		}
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		return fmt.Errorf("config: write %s: %w", path, err)
	}
	return nil
}
