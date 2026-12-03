package gateway

import (
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"uci_hub/internal/engine"
	"uci_hub/internal/envkv"
	"uci_hub/internal/uci"
)

// EngineConfig describes the local UCI engine this Gateway can run. An empty
// Path means the Gateway has no local compute: it still serves the console and
// routes sessions to downstream backends, it just cannot spawn an engine.
//
// This replaces the former node profile: a Gateway with Engine.Path set is a
// compute server, a Gateway without it is a pure scheduler.
type EngineConfig struct {
	Path         string            `json:"path" toml:"path"`
	Args         []string          `json:"args,omitempty" toml:"args"`
	Env          []string          `json:"env,omitempty" toml:"env"`
	Type         string            `json:"type,omitempty" toml:"type"`
	Options      map[string]string `json:"options,omitempty" toml:"options"`
	MaxSessions  int               `json:"max_sessions,omitempty" toml:"max_sessions"`
	ReadyTimeout time.Duration     `json:"ready_timeout,omitempty" toml:"-"`
}

// Enabled reports whether the Gateway is configured to spawn engines.
func (e EngineConfig) Enabled() bool { return e.Path != "" }

// normalize fills defaults and validates the executable.
func (e *EngineConfig) normalize() error {
	env, err := envkv.Parse(e.Env)
	if err != nil {
		return fmt.Errorf("gateway: engine.env: %w", err)
	}
	e.Env = env
	if e.Path == "" {
		return nil
	}
	if e.ReadyTimeout <= 0 {
		e.ReadyTimeout = 30 * time.Second
	}
	if e.MaxSessions < 0 {
		return fmt.Errorf("gateway: engine.max_sessions cannot be negative")
	}
	info, err := os.Stat(e.Path)
	if err != nil {
		return fmt.Errorf("gateway: engine.path %q: %w", e.Path, err)
	}
	if info.IsDir() {
		return fmt.Errorf("gateway: engine.path %q is a directory", e.Path)
	}
	if info.Mode().Perm()&0o111 == 0 {
		return fmt.Errorf("gateway: engine.path %q is not executable", e.Path)
	}
	return nil
}

// localClient adapts an engine.Engine (stdio) to the Gateway's backend client
// surface, exactly like a Shell_g would look over uci_net.
type localClient struct{ eng *engine.Engine }

func (c *localClient) Send(line string) error { return c.eng.Send(line) }
func (c *localClient) Lines() <-chan string   { return c.eng.Lines() }
func (c *localClient) SessionID() string      { return "" }
func (c *localClient) Close() error           { return c.eng.Close() }

// spawnLocal starts one engine process, applies the configured options and
// waits for readyok. A failed handshake kills the process so a broken engine
// cannot leak.
func (g *Server) spawnLocal(cfg EngineConfig) (clientConn, error) {
	eng, err := engine.Start(engine.Config{
		Path:   cfg.Path,
		Args:   cfg.Args,
		Env:    cfg.Env,
		Stderr: engineLogWriter{g.log},
	})
	if err != nil {
		return nil, err
	}
	for _, line := range uci.SetOptionLines(cfg.Options) {
		if err := eng.Send(line); err != nil {
			_ = eng.Close()
			return nil, err
		}
	}
	if err := probeReady(eng, cfg.ReadyTimeout); err != nil {
		_ = eng.Close()
		return nil, err
	}
	return &localClient{eng: eng}, nil
}

// probeReady sends isready and waits for readyok.
func probeReady(eng *engine.Engine, timeout time.Duration) error {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	if err := eng.Send("isready"); err != nil {
		return err
	}
	for {
		select {
		case line, ok := <-eng.Lines():
			if !ok {
				return fmt.Errorf("engine exited before ready")
			}
			if uci.IsReadyOK(line) {
				return nil
			}
			// Engines should not speak before uci; log stray output and wait.
		case <-timer.C:
			return fmt.Errorf("engine did not answer isready within %s", timeout)
		}
	}
}

type engineLogWriter struct{ log *slog.Logger }

func (w engineLogWriter) Write(p []byte) (int, error) {
	for _, line := range strings.Split(strings.TrimRight(string(p), "\n"), "\n") {
		if line != "" {
			w.log.Debug("engine stderr", "line", line)
		}
	}
	return len(p), nil
}
