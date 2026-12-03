package gateway

import (
	"bytes"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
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
	// Name is the display label for the console; it has no protocol meaning.
	Name string `json:"name,omitempty" toml:"name"`
	// LastPath remembers the executable after the console switches the engine
	// off (which clears Path). Enabled clears it again, so it is only
	// meaningful while Path is empty.
	LastPath string            `json:"last_path,omitempty" toml:"-"`
	Path     string            `json:"path" toml:"path"`
	Args     []string          `json:"args,omitempty" toml:"args"`
	Env      []string          `json:"env,omitempty" toml:"env"`
	Type     string            `json:"type,omitempty" toml:"type"`
	Options  map[string]string `json:"options,omitempty" toml:"options"`
	// Weight is relative, like a backend's, so the weighted scheduler can pick
	// between this Gateway's own engine and the backends it dials.
	Weight int `json:"weight,omitempty" toml:"weight"`
	// MaxSessions is how many sessions this engine serves at once (0 = no
	// limit). It is the seat count the console draws and the queue bound.
	MaxSessions  int           `json:"max_sessions,omitempty" toml:"max_sessions"`
	ReadyTimeout time.Duration `json:"ready_timeout,omitempty" toml:"-"`
}

// Enabled reports whether the Gateway is configured to spawn engines.
func (e EngineConfig) Enabled() bool { return e.Path != "" }

// normalizeLastPath keeps the remembered path honest after edits: a real Path
// clears it, and a disabled engine with no remembered path (e.g. an older state
// file) falls back to the one it was running with.
func (e *EngineConfig) normalizeLastPath(prev EngineConfig) {
	if e.Enabled() {
		e.LastPath = ""
		return
	}
	if e.LastPath == "" {
		e.LastPath = prev.LastPath
	}
	if e.LastPath == "" && prev.Enabled() {
		e.LastPath = prev.Path
	}
}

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
type localClient struct {
	eng   *engine.Engine
	lines <-chan string
}

func (c *localClient) Send(line string) error { return c.eng.Send(line) }
func (c *localClient) Lines() <-chan string   { return c.lines }
func (c *localClient) SessionID() string      { return "" }
func (c *localClient) Close() error           { return c.eng.Close() }

// stderrBuffer bounds stderr lines queued for the session. Writing to it must
// never block: the engine writes its diagnostics to stderr, and a stalled
// writer would stall the engine.
const stderrBuffer = 256

// stderrForwarder turns an engine's stderr into session output. Some engines
// report results there rather than on stdout — Pikafish's `bench` summary is the
// motivating case — and the Gateway is the only place that can turn stderr into
// protocol lines. Lines are forwarded verbatim: the client should see exactly
// what the engine printed, spacing included, so a remote shell matches a local
// run. Chess GUIs ignore output lines they do not recognise, as they already do
// when an engine prints extra text to stdout.
type stderrForwarder struct {
	log *slog.Logger
	out chan string

	mu     sync.Mutex
	buf    []byte
	closed bool
}

func newStderrForwarder(log *slog.Logger) *stderrForwarder {
	return &stderrForwarder{log: log, out: make(chan string, stderrBuffer)}
}

func (w *stderrForwarder) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return len(p), nil
	}
	w.buf = append(w.buf, p...)
	for {
		i := bytes.IndexByte(w.buf, '\n')
		if i < 0 {
			break
		}
		line := strings.TrimRight(string(w.buf[:i]), "\r")
		w.buf = w.buf[i+1:]
		w.forward(line)
	}
	// A run of bytes with no newline is not worth holding forever.
	if len(w.buf) > 64<<10 {
		w.forward(string(w.buf))
		w.buf = nil
	}
	return len(p), nil
}

// forward queues one line verbatim, without blocking: a slow client must never
// stall the engine. Blank lines are forwarded too, because engines use them to
// set the summary apart (Pikafish prints an empty line before its bench totals).
func (w *stderrForwarder) forward(line string) {
	w.log.Debug("engine stderr", "line", line)
	select {
	case w.out <- line:
	default:
	}
}

// finish flushes a trailing unterminated line and closes the channel. Called
// once the engine process has exited.
func (w *stderrForwarder) finish() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return
	}
	if len(w.buf) > 0 {
		w.forward(string(w.buf))
		w.buf = nil
	}
	w.closed = true
	close(w.out)
}

// mergeLines interleaves two output channels into one, closing the result when
// both inputs are closed.
func mergeLines(a, b <-chan string) <-chan string {
	out := make(chan string, stderrBuffer)
	go func() {
		defer close(out)
		for a != nil || b != nil {
			select {
			case line, ok := <-a:
				if !ok {
					a = nil
					continue
				}
				out <- line
			case line, ok := <-b:
				if !ok {
					b = nil
					continue
				}
				out <- line
			}
		}
	}()
	return out
}

// spawnLocal starts one engine process, applies the configured options and
// waits for readyok. A failed handshake kills the process so a broken engine
// cannot leak.
func (g *Server) spawnLocal(cfg EngineConfig) (clientConn, error) {
	stderr := newStderrForwarder(g.log)
	eng, err := engine.Start(engine.Config{
		Path:   cfg.Path,
		Args:   cfg.Args,
		Env:    cfg.Env,
		Stderr: stderr,
	})
	if err != nil {
		return nil, err
	}
	// stderr is fully copied before exec's Wait returns, so finishing here
	// flushes the last line before the merged channel closes.
	go func() {
		<-eng.Done()
		stderr.finish()
	}()
	lines := mergeLines(eng.Lines(), stderr.out)

	for _, line := range uci.SetOptionLines(cfg.Options) {
		if err := eng.Send(line); err != nil {
			_ = eng.Close()
			return nil, err
		}
	}
	if err := probeReady(eng, lines, cfg.ReadyTimeout); err != nil {
		_ = eng.Close()
		return nil, err
	}
	return &localClient{eng: eng, lines: lines}, nil
}

// probeReady sends isready and waits for readyok.
func probeReady(eng *engine.Engine, lines <-chan string, timeout time.Duration) error {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	if err := eng.Send("isready"); err != nil {
		return err
	}
	for {
		select {
		case line, ok := <-lines:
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
