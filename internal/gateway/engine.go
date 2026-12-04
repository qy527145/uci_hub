package gateway

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"uci_hub/internal/engine"
	"uci_hub/internal/envkv"
)

// EngineConfig describes one local UCI engine this Gateway can run. A Gateway
// may configure several; each spawns one process per session, up to its own
// MaxSessions. An empty Path means the entry is not usable.
type EngineConfig struct {
	// ID is the stable handle the console uses to enable, disable or edit this
	// engine. Empty means "derive from name/path".
	ID string `json:"id" toml:"id"`
	// Name is the display label; it has no protocol meaning.
	Name    string            `json:"name" toml:"name"`
	Path    string            `json:"path" toml:"path"`
	Args    []string          `json:"args,omitempty" toml:"args"`
	Env     []string          `json:"env,omitempty" toml:"env"`
	Options map[string]string `json:"options,omitempty" toml:"options"`
	// MaxSessions is how many consumer sessions this engine serves at once
	// (0 = unlimited, normalized to 4 when an engine is configured).
	MaxSessions int `json:"max_sessions,omitempty" toml:"max_sessions"`
	// Disabled is the operator's switch. A disabled engine keeps its config but
	// takes no new sessions; existing sessions keep running.
	Disabled     bool          `json:"disabled,omitempty" toml:"disabled"`
	ReadyTimeout time.Duration `json:"ready_timeout,omitempty" toml:"-"`
}

// Enabled reports whether the engine may take new sessions.
func (e EngineConfig) Enabled() bool { return e.Path != "" && !e.Disabled }

// normalizeEngines validates a list, fills defaults, and assigns unique IDs.
func normalizeEngines(list []EngineConfig) ([]EngineConfig, error) {
	out := make([]EngineConfig, 0, len(list))
	used := map[string]bool{}
	for i, e := range list {
		if err := e.normalize(); err != nil {
			return nil, err
		}
		if e.ID == "" {
			e.ID = deriveEngineID(e, i)
		}
		e.ID = slug(e.ID)
		if e.ID == "" {
			e.ID = fmt.Sprintf("engine-%d", i+1)
		}
		base := e.ID
		for n := 2; used[e.ID]; n++ {
			e.ID = fmt.Sprintf("%s-%d", base, n)
		}
		used[e.ID] = true
		if e.Name == "" && e.Path != "" {
			e.Name = filepath.Base(e.Path)
		}
		out = append(out, e)
	}
	return out, nil
}

// deriveEngineID names an engine after its label, else its executable.
func deriveEngineID(e EngineConfig, index int) string {
	if e.Name != "" {
		return e.Name
	}
	if e.Path != "" {
		base := filepath.Base(e.Path)
		return strings.TrimSuffix(base, filepath.Ext(base))
	}
	return fmt.Sprintf("engine-%d", index+1)
}

// slug keeps an ID safe for URLs and JSON keys.
func slug(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '-' || r == '_' || r == '.':
			b.WriteRune(r)
		case r == ' ' || r == '/' || r == '\\' || r == ':':
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-")
}

// normalize fills defaults and validates the executable.
func (e *EngineConfig) normalize() error {
	env, err := envkv.Parse(e.Env)
	if err != nil {
		return fmt.Errorf("gateway: engine %q env: %w", e.ID, err)
	}
	e.Env = env
	if e.Path == "" {
		return nil
	}
	if e.ReadyTimeout <= 0 {
		e.ReadyTimeout = 30 * time.Second
	}
	if e.MaxSessions < 0 {
		return fmt.Errorf("gateway: engine %q max_sessions cannot be negative", e.ID)
	}
	info, err := os.Stat(e.Path)
	if err != nil {
		return fmt.Errorf("gateway: engine %q path %q: %w", e.ID, e.Path, err)
	}
	if info.IsDir() {
		return fmt.Errorf("gateway: engine %q path %q is a directory", e.ID, e.Path)
	}
	if info.Mode().Perm()&0o111 == 0 {
		return fmt.Errorf("gateway: engine %q path %q is not executable", e.ID, e.Path)
	}
	return nil
}

// startEngine spawns the configured engine with its options applied and waits
// for readyok.
func startEngine(cfg EngineConfig) (*engine.Session, error) {
	return engine.StartSession(engine.Config{
		Path: cfg.Path,
		Args: cfg.Args,
		Env:  cfg.Env,
	}, cfg.Options, cfg.ReadyTimeout)
}

// displayName is the label the console shows. An unnamed engine falls back to
// its id, so a row is never blank.
func displayName(e EngineConfig) string {
	if e.Name != "" {
		return e.Name
	}
	return e.ID
}

// defaultEngine builds an engine entry from a bare --engine-path flag.
func defaultEngine(path string, max int) EngineConfig {
	if max <= 0 {
		max = 4
	}
	return EngineConfig{Path: path, MaxSessions: max}
}
