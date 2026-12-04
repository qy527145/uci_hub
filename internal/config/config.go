// Package config loads and writes the two TOML files: shell.toml for the
// adapter and hub.toml for the hub. TOML durations are strings ("20s");
// the runtime configs use time.Duration.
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

	"uci_hub/internal/hub"
	"uci_hub/internal/shell"
)

type shellFile struct {
	Addr         string            `toml:"addr"`
	Token        string            `toml:"token"`
	Mode         string            `toml:"mode"`
	MaxSessions  int               `toml:"max_sessions"`
	NodeID       string            `toml:"node_id"`
	PingInterval string            `toml:"ping_interval"`
	IdleTimeout  string            `toml:"idle_timeout"`
	Insecure     bool              `toml:"insecure,omitempty"`
	CAFile       string            `toml:"ca_file,omitempty"`
	Env          map[string]string `toml:"env"`
	Engine       shellEngineFile   `toml:"engine"`
}

type shellEngineFile struct {
	Path    string            `toml:"path"`
	Args    []string          `toml:"args"`
	Env     []string          `toml:"env"`
	Options map[string]string `toml:"options"`
}

type hubEngineFile struct {
	ID          string            `toml:"id"`
	Name        string            `toml:"name"`
	Path        string            `toml:"path"`
	Args        []string          `toml:"args"`
	Env         []string          `toml:"env"`
	Options     map[string]string `toml:"options"`
	MaxSessions int               `toml:"max_sessions"`
	Disabled    bool              `toml:"disabled"`
}

type hubFile struct {
	Listen     string          `toml:"listen"`
	Token      string          `toml:"token"`
	AdminToken string          `toml:"admin_token,omitempty"`
	Engines    []hubEngineFile `toml:"engines"`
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
	if f.Mode != "" {
		cfg.Mode = f.Mode
	}
	if f.MaxSessions > 0 {
		cfg.MaxSessions = f.MaxSessions
	}
	if f.NodeID != "" {
		cfg.NodeID = f.NodeID
	}
	cfg.Insecure = f.Insecure
	cfg.CAFile = f.CAFile
	cfg.Env = envMapToEntries(f.Env)
	cfg.Engine = shell.EngineConfig{
		Path:    f.Engine.Path,
		Args:    f.Engine.Args,
		Env:     f.Engine.Env,
		Options: f.Engine.Options,
	}
	// A relative engine path in shell.toml means "next to shell.toml". The
	// shell is often launched by a chess GUI whose working directory is
	// somewhere else entirely, so resolving here is what makes it stable.
	if !filepath.IsAbs(cfg.Engine.Path) {
		cfg.Engine.Path = filepath.Join(filepath.Dir(path), cfg.Engine.Path)
	}
	var err error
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

// LoadHub loads hub.toml. An empty path returns defaults.
func LoadHub(path string) (hub.Config, error) {
	cfg := hub.DefaultConfig()
	if path == "" {
		return cfg, nil
	}
	var f hubFile
	if _, err := toml.DecodeFile(path, &f); err != nil {
		return cfg, fmt.Errorf("config: %w", err)
	}
	if f.Listen != "" {
		cfg.Listen = f.Listen
	}
	cfg.Token = f.Token
	cfg.AdminToken = f.AdminToken
	cfg.Engines = make([]hub.EngineConfig, 0, len(f.Engines))
	for _, e := range f.Engines {
		cfg.Engines = append(cfg.Engines, hub.EngineConfig{
			ID:          e.ID,
			Name:        e.Name,
			Path:        e.Path,
			Args:        e.Args,
			Env:         e.Env,
			Options:     e.Options,
			MaxSessions: e.MaxSessions,
			Disabled:    e.Disabled,
		})
	}
	return cfg, nil
}

func parseDur(s string, def time.Duration) (time.Duration, error) {
	if s == "" {
		return def, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return def, fmt.Errorf("config: invalid duration %q: %w", s, err)
	}
	if d < 0 {
		return def, fmt.Errorf("config: negative duration %q", s)
	}
	return d, nil
}

// executablePath is os.Executable, replaceable in tests.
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

// defaultConfigPath is where init writes and a flag-less launch starts looking:
// next to the binary, so a self-contained install directory is enough.
func defaultConfigPath(name string) (string, error) {
	if dir := ExecutableDir(); dir != "" {
		return filepath.Join(dir, name), nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("config: locate user config dir: %w", err)
	}
	return filepath.Join(dir, "uci_hub", name), nil
}

// DefaultShellConfigPath is where `uci_cli init` writes shell.toml.
func DefaultShellConfigPath() (string, error) { return defaultConfigPath("shell.toml") }

// DefaultHubConfigPath is where `uci_hub init` writes hub.toml.
func DefaultHubConfigPath() (string, error) { return defaultConfigPath("hub.toml") }

// ResolveShellConfig picks which config file LoadShell should read:
//  1. an explicit --config path,
//  2. $UCI_CLI_CONFIG if set,
//  3. shell.toml beside the binary, if it exists,
//  4. "" (defaults only).
func ResolveShellConfig(explicit string) string {
	if explicit != "" {
		return explicit
	}
	if env := os.Getenv("UCI_CLI_CONFIG"); env != "" {
		return env
	}
	if def, err := DefaultShellConfigPath(); err == nil && fileExists(def) {
		return def
	}
	return ""
}

// ResolveHubConfig picks which config file LoadHub should read:
//  1. an explicit --config path,
//  2. $UCI_HUB_CONFIG if set,
//  3. hub.toml beside the binary, if it exists,
//  4. "" (defaults only).
func ResolveHubConfig(explicit string) string {
	if explicit != "" {
		return explicit
	}
	if env := os.Getenv("UCI_HUB_CONFIG"); env != "" {
		return env
	}
	if def, err := DefaultHubConfigPath(); err == nil && fileExists(def) {
		return def
	}
	return ""
}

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
	file := shellFile{
		Addr:         cfg.Addr,
		Token:        cfg.Token,
		Mode:         cfg.Mode,
		MaxSessions:  cfg.MaxSessions,
		NodeID:       cfg.NodeID,
		PingInterval: cfg.PingInterval.String(),
		IdleTimeout:  cfg.IdleTimeout.String(),
		Insecure:     cfg.Insecure,
		CAFile:       cfg.CAFile,
		Env:          envEntriesToMap(cfg.Env),
		Engine: shellEngineFile{
			Path:    cfg.Engine.Path,
			Args:    cfg.Engine.Args,
			Env:     cfg.Engine.Env,
			Options: cfg.Engine.Options,
		},
	}
	return writeTOML(path, file, "shell")
}

// WriteHubConfig writes cfg to path as TOML (0600 — it may hold tokens).
func WriteHubConfig(path string, cfg hub.Config) error {
	if path == "" {
		return fmt.Errorf("config: empty hub config path")
	}
	file := hubFile{Listen: cfg.Listen, Token: cfg.Token, AdminToken: cfg.AdminToken}
	for _, e := range cfg.Engines {
		file.Engines = append(file.Engines, hubEngineFile{
			ID:          e.ID,
			Name:        e.Name,
			Path:        e.Path,
			Args:        e.Args,
			Env:         e.Env,
			Options:     e.Options,
			MaxSessions: e.MaxSessions,
			Disabled:    e.Disabled,
		})
	}
	return writeTOML(path, file, "hub")
}

func writeTOML(path string, v any, kind string) error {
	var buf bytes.Buffer
	if err := toml.NewEncoder(&buf).Encode(v); err != nil {
		return fmt.Errorf("config: encode %s config: %w", kind, err)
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

// DefaultStatePath derives the admin state file from the config path so several
// Hubs can share a directory without clobbering each other.
func DefaultStatePath(configPath string) string {
	if configPath == "" {
		return "hub-state.json"
	}
	base := strings.TrimSuffix(filepath.Base(configPath), filepath.Ext(configPath))
	if base == "" {
		base = "hub"
	}
	return filepath.Join(filepath.Dir(configPath), base+"-state.json")
}
