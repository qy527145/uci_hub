// Package config loads TOML configuration files and resolves them into the
// configs owned by the shell and gateway packages. TOML durations are strings
// ("60s"); the role configs use time.Duration internally.
package config

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"uci_hub/internal/envkv"
	"uci_hub/internal/gateway"
	"uci_hub/internal/shell"
)

type shellFile struct {
	Addr            string            `toml:"addr"`
	Token           string            `toml:"token"`
	ReconnectWindow string            `toml:"reconnect_window"`
	PingInterval    string            `toml:"ping_interval"`
	IdleTimeout     string            `toml:"idle_timeout"`
	Env             map[string]string `toml:"env"`
}

// envMapToEntries flattens a TOML table into sorted KEY=VALUE entries.
func envMapToEntries(m map[string]string) []string {
	if len(m) == 0 {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+m[k])
	}
	return out
}

// envEntriesToMap is the inverse, keeping values as strings.
func envEntriesToMap(entries []string) map[string]string {
	if len(entries) == 0 {
		return nil
	}
	m := make(map[string]string, len(entries))
	for _, kv := range entries {
		if k, v, ok := strings.Cut(kv, "="); ok && k != "" {
			m[k] = v
		}
	}
	return m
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
	if env, err := envkv.Parse(envMapToEntries(f.Env)); err != nil {
		return cfg, fmt.Errorf("config: %s: %w", path, err)
	} else {
		cfg.Env = env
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

type gatewayFile struct {
	Role     string                  `toml:"role"`
	Listen   string                  `toml:"listen"`
	Token    string                  `toml:"token"`
	Backends []gateway.BackendConfig `toml:"backends"`
	Engine   engineFile              `toml:"engine"`
	Upstream upstreamFile            `toml:"upstream"`
	Policy   policyFile              `toml:"policy"`
	Billing  billingFile             `toml:"billing"`
}

// engineFile is the former node.toml, now a section of gateway.toml. An empty
// path means "this Gateway has no local compute".
type engineFile struct {
	Name         string            `toml:"name"`
	Path         string            `toml:"path"`
	Args         []string          `toml:"args"`
	Env          stringList        `toml:"env"`
	Type         string            `toml:"type"`
	Options      map[string]string `toml:"options"`
	MaxSessions  int               `toml:"max_sessions"`
	Weight       int               `toml:"weight"`
	ReadyTimeout string            `toml:"ready_timeout"`
}

// stringList accepts an environment table either as a TOML table
// (`[engine.env]` with KEY = "VALUE") or as the plain list written by
// `uci_gateway init` (`env = ["KEY=VALUE"]`). Values stay strings, so a port
// or a numeric id is never re-encoded as an integer.
type stringList []string

func (l *stringList) UnmarshalTOML(v any) error {
	switch t := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		out := make([]string, 0, len(keys))
		for _, k := range keys {
			switch val := t[k].(type) {
			case string:
				out = append(out, k+"="+val)
			default:
				return fmt.Errorf("engine.env.%s: value must be a string", k)
			}
		}
		*l = out
		return nil
	case []any:
		out := make([]string, 0, len(t))
		for _, item := range t {
			s, ok := item.(string)
			if !ok {
				return fmt.Errorf("engine.env: entries must be strings")
			}
			out = append(out, s)
		}
		*l = out
		return nil
	}
	return fmt.Errorf("engine.env: expected a table or a list of strings")
}

type upstreamFile struct {
	URL      string     `toml:"url"`
	Token    string     `toml:"token"`
	Mode     string     `toml:"mode"` // "provider" (default) | "off"
	NodeID   string     `toml:"node_id"`
	Interval string     `toml:"interval"`
	Env      stringList `toml:"env"`
}

type policyFile struct {
	Lifecycle      string `toml:"lifecycle"`
	PoolSize       int    `toml:"pool_size"`
	Allocation     string `toml:"allocation"`
	Scheduler      string `toml:"scheduler"`
	ResumeWindow   string `toml:"resume_window"`
	QueueTimeout   string `toml:"queue_timeout"`
	MaxHops        int    `toml:"max_hops"`
	HealthInterval string `toml:"health_interval"`
	ShellPath      string `toml:"shell_path"`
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
	cfg.Token = f.Token
	cfg.Backends = f.Backends
	cfg.Engine = gateway.EngineConfig{
		Name:        f.Engine.Name,
		Path:        f.Engine.Path,
		Args:        f.Engine.Args,
		Env:         f.Engine.Env,
		Type:        f.Engine.Type,
		Options:     f.Engine.Options,
		MaxSessions: f.Engine.MaxSessions,
		Weight:      f.Engine.Weight,
	}
	var err error
	if cfg.Engine.ReadyTimeout, err = parseDur(f.Engine.ReadyTimeout, 0); err != nil {
		return cfg, err
	}
	cfg.Upstream = gateway.UpstreamConfig{
		URL:    f.Upstream.URL,
		Token:  f.Upstream.Token,
		Mode:   f.Upstream.Mode,
		NodeID: f.Upstream.NodeID,
		Env:    f.Upstream.Env,
	}
	if cfg.Upstream.Interval, err = parseDur(f.Upstream.Interval, 0); err != nil {
		return cfg, err
	}
	cfg.Policy.MaxHops = f.Policy.MaxHops
	if d, err := parseDuration(f.Policy.HealthInterval); err == nil && d > 0 {
		cfg.Policy.HealthInterval = int64(d / time.Second)
	} else if err != nil {
		return cfg, err
	}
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

// executablePath is os.Executable, replaceable in tests so the default config
// location can be exercised without depending on where the test binary lives.
var executablePath = os.Executable

// ExecutableDir returns the directory holding the running binary with symlinks
// resolved, so a shell installed as a symlink still keeps its config beside the
// real file. It returns "" when the path cannot be determined.
func ExecutableDir() string {
	exe, err := executablePath()
	if err != nil || exe == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return filepath.Dir(exe)
}

// legacyConfigPath is the pre-0.3 location under the user config dir. It is
// still read so a shell configured before the move keeps working, but it is no
// longer where init writes.
func legacyConfigPath(name string) (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("config: locate user config dir: %w", err)
	}
	return filepath.Join(dir, "uci_hub", name), nil
}

// defaultConfigPath is where init writes and a flag-less launch starts looking:
// next to the binary, so a self-contained install directory is enough. When the
// binary directory is unknown it falls back to the user config dir.
func defaultConfigPath(name string) (string, error) {
	if dir := ExecutableDir(); dir != "" {
		return filepath.Join(dir, name), nil
	}
	return legacyConfigPath(name)
}

// DefaultShellConfigPath is where `uci_shell init` writes shell.toml: beside
// the binary (<exe dir>/shell.toml).
func DefaultShellConfigPath() (string, error) {
	return defaultConfigPath("shell.toml")
}

// ResolveShellConfig picks which config file LoadShell should read:
//  1. an explicit --config path,
//  2. $UCI_HUB_CONFIG if set,
//  3. shell.toml beside the binary, if it exists,
//  4. the legacy <UserConfigDir>/uci_hub/shell.toml, if it exists,
//  5. "" (defaults only).
func ResolveShellConfig(explicit string) string {
	if explicit != "" {
		return explicit
	}
	if env := os.Getenv("UCI_HUB_CONFIG"); env != "" {
		return env
	}
	if def, err := DefaultShellConfigPath(); err == nil && fileExists(def) {
		return def
	}
	if old, err := legacyConfigPath("shell.toml"); err == nil && fileExists(old) {
		return old
	}
	return ""
}

// fileExists reports whether path names an existing file.
func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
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
		Env:             envEntriesToMap(cfg.Env),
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

// DefaultGatewayConfigPath is where `uci_gateway init` writes gateway.toml:
// beside the binary (<exe dir>/gateway.toml).
func DefaultGatewayConfigPath() (string, error) {
	return defaultConfigPath("gateway.toml")
}

// ResolveGatewayConfig picks which config file LoadGateway should read:
//  1. an explicit --config path,
//  2. $UCI_HUB_GATEWAY_CONFIG if set,
//  3. gateway.toml beside the binary, if it exists,
//  4. the legacy <UserConfigDir>/uci_hub/gateway.toml, if it exists,
//  5. "" (defaults only).
func ResolveGatewayConfig(explicit string) string {
	if explicit != "" {
		return explicit
	}
	if env := os.Getenv("UCI_HUB_GATEWAY_CONFIG"); env != "" {
		return env
	}
	if def, err := DefaultGatewayConfigPath(); err == nil && fileExists(def) {
		return def
	}
	if old, err := legacyConfigPath("gateway.toml"); err == nil && fileExists(old) {
		return old
	}
	return ""
}

// DefaultStatePath derives the admin state file from the config path so several
// Gateways can share a directory without clobbering each other. gateway.toml
// maps to gateway-state.json next to it; no config maps to the current dir.
func DefaultStatePath(configPath string) string {
	if configPath == "" {
		return "gateway-state.json"
	}
	base := strings.TrimSuffix(filepath.Base(configPath), filepath.Ext(configPath))
	if base == "" {
		base = "gateway"
	}
	return filepath.Join(filepath.Dir(configPath), base+"-state.json")
}

// WriteGatewayConfig writes cfg to path as TOML (0600 — it may hold tokens).
func WriteGatewayConfig(path string, cfg gateway.Config) error {
	if path == "" {
		return fmt.Errorf("config: empty gateway config path")
	}
	policy := policyFile{
		Lifecycle:      cfg.Policy.Lifecycle,
		PoolSize:       cfg.Policy.PoolSize,
		Allocation:     cfg.Policy.Allocation,
		Scheduler:      cfg.Policy.Scheduler,
		ResumeWindow:   fmt.Sprintf("%ds", cfg.Policy.ResumeWindow),
		QueueTimeout:   fmt.Sprintf("%ds", cfg.Policy.QueueTimeout),
		MaxHops:        cfg.Policy.MaxHops,
		HealthInterval: fmt.Sprintf("%ds", cfg.Policy.HealthInterval),
		ShellPath:      cfg.Policy.ShellPath,
	}
	file := gatewayFile{
		Role:     "gateway",
		Listen:   cfg.Listen,
		Token:    cfg.Token,
		Backends: cfg.Backends,
		Engine: engineFile{
			Name:        cfg.Engine.Name,
			Path:        cfg.Engine.Path,
			Args:        cfg.Engine.Args,
			Env:         cfg.Engine.Env,
			Type:        cfg.Engine.Type,
			Options:     cfg.Engine.Options,
			MaxSessions: cfg.Engine.MaxSessions,
			Weight:      cfg.Engine.Weight,
		},
		Upstream: upstreamFile{
			URL:    cfg.Upstream.URL,
			Token:  cfg.Upstream.Token,
			Mode:   cfg.Upstream.Mode,
			NodeID: cfg.Upstream.NodeID,
			Env:    stringList(cfg.Upstream.Env),
		},
		Policy: policy,
		Billing: billingFile{
			Enabled:  cfg.Billing.Enabled,
			Metering: cfg.Billing.Metering,
			File:     cfg.Billing.File,
		},
	}
	if cfg.Engine.ReadyTimeout > 0 {
		file.Engine.ReadyTimeout = cfg.Engine.ReadyTimeout.String()
	}
	if cfg.Upstream.Interval > 0 {
		file.Upstream.Interval = cfg.Upstream.Interval.String()
	}
	if file.Policy.ResumeWindow == "0s" {
		file.Policy.ResumeWindow = ""
	}
	if file.Policy.QueueTimeout == "0s" {
		file.Policy.QueueTimeout = ""
	}

	var buf bytes.Buffer
	enc := toml.NewEncoder(&buf)
	if err := enc.Encode(file); err != nil {
		return fmt.Errorf("config: encode gateway config: %w", err)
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
