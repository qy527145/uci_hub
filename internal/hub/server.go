// Package hub implements the ws-ucinet bearing end: one HTTP port serves
// the web console, the admin API and the WebSocket endpoint, and every
// connection on that endpoint declares which port it has.
//
//   - A consumer (用电器, 公口) dials in and gets one engine session.
//   - A provider (供电器, 母口) dials in and parks one or more slots; each slot
//     is one engine session the hub may use.
//
// The Hub never dials anybody. Compute machines and client shells are both
// behind NAT more often than not, so the hub stays a pure listener.
package hub

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"sort"
	"sync"
	"time"

	"uci_hub/internal/link"
	"uci_hub/internal/protocol"
	"uci_hub/internal/transport"
)

// Config describes a Hub.
type Config struct {
	// Listen is the single port carrying the console, the admin API and the
	// ws-ucinet endpoint.
	Listen string
	// Token, when set, is required from every ws-ucinet peer and for the
	// console itself.
	Token string
	// AdminToken, when set, guards the admin surface (engine list, provider
	// switches). Empty falls back to Token, so a protected console is never
	// weaker than its admin page.
	AdminToken string
	// Engines are the local UCI engines. Empty means this Hub has no local
	// compute of its own and relies on inbound provider slots.
	Engines []EngineConfig
	// BaseDir anchors relative engine paths: it is the directory holding
	// hub.toml. Empty falls back to the process working directory.
	BaseDir string
}

// DefaultConfig returns the documented defaults.
func DefaultConfig() Config {
	return Config{Listen: "0.0.0.0:11717"}
}

// Validate normalizes and checks a Hub config.
func (c *Config) Validate() error {
	if c.Listen == "" {
		return errors.New("hub: listen address is required")
	}
	engines, err := normalizeEngines(c.Engines, c.BaseDir)
	if err != nil {
		return err
	}
	for i := range engines {
		if engines[i].Path != "" && engines[i].MaxSessions <= 0 {
			// An unlimited home engine becomes a fork bomb the moment a client
			// asks for concurrency.
			engines[i].MaxSessions = 4
		}
	}
	c.Engines = engines
	return nil
}

// Server is a running Hub.
type Server struct {
	cfg       Config
	log       *slog.Logger
	startedAt time.Time
	stateFile string
	persist   func(Config)

	mu        sync.Mutex
	netLn     net.Listener
	closeCh   chan struct{}
	closed    bool
	engines   []EngineConfig
	loads     map[string]int
	providers map[string]*provider
	nodesOff  map[string]bool
	sessions  map[string]*session
	conns     map[transport.Conn]struct{}
}

// New creates a Hub.
func New(cfg Config, log *slog.Logger) (*Server, error) {
	return NewWithState(cfg, log, "")
}

// NewWithState is New plus a persisted state file (provider on/off choices).
// An empty statePath keeps changes in memory only.
func NewWithState(cfg Config, log *slog.Logger, statePath string) (*Server, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if log == nil {
		log = slog.Default()
	}
	g := &Server{
		cfg:       cfg,
		log:       log,
		startedAt: time.Now(),
		stateFile: statePath,
		closeCh:   make(chan struct{}),
		engines:   cfg.Engines,
		loads:     map[string]int{},
		providers: map[string]*provider{},
		nodesOff:  map[string]bool{},
		sessions:  map[string]*session{},
		conns:     map[transport.Conn]struct{}{},
	}
	if statePath != "" {
		g.loadState(statePath)
	}
	return g, nil
}

// SetPersist installs the callback used to write engine-list changes back to
// the config file. Without one, console edits last only until restart.
func (g *Server) SetPersist(fn func(Config)) {
	g.mu.Lock()
	g.persist = fn
	g.mu.Unlock()
}

// ListenAndServe binds the configured address and serves until ctx is done.
func (g *Server) ListenAndServe(ctx context.Context) error {
	return g.Serve(ctx)
}

// Addr returns the bound listen address.
func (g *Server) Addr() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.netLn != nil {
		return g.netLn.Addr().String()
	}
	return g.cfg.Listen
}

// Engines returns a copy of the configured engines.
func (g *Server) Engines() []EngineConfig {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]EngineConfig(nil), g.engines...)
}

// Config returns the effective configuration (engines included), suitable for
// writing back to the TOML file.
func (g *Server) Config() Config {
	g.mu.Lock()
	defer g.mu.Unlock()
	cfg := g.cfg
	cfg.Engines = append([]EngineConfig(nil), g.engines...)
	return cfg
}

// Close stops the Hub, its sessions and every parked provider link.
func (g *Server) Close() error {
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return nil
	}
	g.closed = true
	netLn := g.netLn
	sessions := make([]*session, 0, len(g.sessions))
	for _, s := range g.sessions {
		sessions = append(sessions, s)
	}
	conns := make([]transport.Conn, 0, len(g.conns))
	for c := range g.conns {
		conns = append(conns, c)
	}
	var parked []*link.Link
	for _, p := range g.providers {
		parked = append(parked, p.drain()...)
	}
	g.mu.Unlock()

	close(g.closeCh)
	if netLn != nil {
		_ = netLn.Close()
	}
	for _, s := range sessions {
		s.close()
	}
	for _, l := range parked {
		_ = l.Close()
	}
	for _, c := range conns {
		_ = c.Close()
	}
	return nil
}

// handleConn performs the ws-ucinet handshake and then serves whichever port
// the peer declared.
func (g *Server) handleConn(conn transport.Conn) {
	l, err := link.Accept(conn, link.ServerConfig{
		Token:        g.cfg.Token,
		Agent:        protocol.Agent,
		PingInterval: link.DefaultPingInterval,
		IdleTimeout:  link.DefaultIdleTimeout,
	})
	if err != nil {
		g.log.Debug("hub: handshake failed", "err", err)
		_ = conn.Close()
		return
	}
	if l.Role() == protocol.RoleProvider {
		g.serveProvider(l)
		return
	}
	g.serveConsumer(l)
}

// providerProbeTimeout bounds the pre-flight ping before a parked slot is
// handed to a session. It only has to cover one round trip.
const providerProbeTimeout = 3 * time.Second

// bind reserves one engine session for a consumer. Local engines are preferred
// while any has room; otherwise a parked provider slot is taken. It reports
// errNoCompute when neither is available.
func (g *Server) bind(sessionID string) (*backend, error) {
	b, errLocal := g.bindLocal(sessionID)
	if errLocal == nil {
		return b, nil
	}
	if b, ok := g.bindProvider(); ok {
		return b, nil
	}
	if errLocal != errNoLocal {
		return nil, errLocal
	}
	return nil, errNoCompute
}

// bindLocal spawns one engine process for the session. Enabled engines are
// tried in ascending load order; a broken engine is skipped so a healthy one
// still takes the session.
func (g *Server) bindLocal(sessionID string) (*backend, error) {
	tried := map[string]bool{}
	var lastErr error
	for {
		g.mu.Lock()
		idx := -1
		for i, e := range g.engines {
			if !e.Enabled() || tried[e.ID] {
				continue
			}
			if e.MaxSessions > 0 && g.loads[e.ID] >= e.MaxSessions {
				continue
			}
			if idx < 0 || g.loads[e.ID] < g.loads[g.engines[idx].ID] {
				idx = i
			}
		}
		if idx < 0 {
			g.mu.Unlock()
			if lastErr != nil {
				return nil, lastErr
			}
			return nil, errNoLocal
		}
		eng := g.engines[idx]
		tried[eng.ID] = true
		g.loads[eng.ID]++
		g.mu.Unlock()

		sess, err := startEngine(eng, g.cfg.BaseDir)
		if err != nil {
			g.mu.Lock()
			g.loads[eng.ID]--
			g.mu.Unlock()
			lastErr = fmt.Errorf("engine %s: %w", eng.ID, err)
			g.log.Warn("hub: engine failed", "engine", eng.ID, "err", err)
			continue
		}
		g.log.Debug("hub: engine bound", "engine", eng.ID, "session", sessionID)
		id := eng.ID
		return newBackend("engine:"+id, sess, func() {
			g.mu.Lock()
			if g.loads[id] > 0 {
				g.loads[id]--
			}
			g.mu.Unlock()
		}), nil
	}
}

// bindProvider takes one parked provider slot and confirms it still answers
// before handing it to a session. The probe runs outside Server.mu: a dead
// machine must not stall every other request while its pong never arrives.
func (g *Server) bindProvider() (*backend, bool) {
	g.mu.Lock()
	ids := g.providerIDsLocked()
	g.mu.Unlock()
	for _, id := range ids {
		g.mu.Lock()
		p := g.providers[id]
		disabled := p == nil || p.disabled
		g.mu.Unlock()
		if disabled {
			continue
		}
		l := p.take()
		if l == nil {
			continue
		}
		if err := l.Probe(providerProbeTimeout); err != nil {
			p.release()
			_ = l.Close()
			continue
		}
		return newLinkBackend("node:"+p.nodeID, l, func() {
			p.release()
			g.retireProvider(p)
		}), true
	}
	return nil, false
}

// providerIDsLocked returns the provider node IDs in a stable order.
func (g *Server) providerIDsLocked() []string {
	ids := make([]string, 0, len(g.providers))
	for id := range g.providers {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func (g *Server) register(s *session) {
	g.mu.Lock()
	if !g.closed {
		g.sessions[s.id] = s
	}
	g.mu.Unlock()
}

func (g *Server) remove(s *session) {
	g.mu.Lock()
	if g.sessions[s.id] == s {
		delete(g.sessions, s.id)
	}
	g.mu.Unlock()
}

// isQuit reports whether line is a bare UCI quit.
func isQuit(line string) bool {
	for len(line) > 0 && (line[0] == ' ' || line[0] == '\t') {
		line = line[1:]
	}
	return line == "quit"
}
