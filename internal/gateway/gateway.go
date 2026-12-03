package gateway

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"sync"
	"time"

	"uci_hub/internal/engine"
	"uci_hub/internal/envkv"
	"uci_hub/internal/protocol"
	"uci_hub/internal/remote"
	"uci_hub/internal/transport"
)

// Config describes a Gateway.
type Config struct {
	Listen   string
	Token    string
	Backends []BackendConfig
	// Engine, when Path is set, makes the Gateway a compute server too: it
	// spawns one engine process per session, exactly like the retired node
	// profile did. Empty Path means "route only".
	Engine   EngineConfig
	Upstream UpstreamConfig
	Policy   PolicyConfig
	Billing  BillingConfig
}

// DefaultConfig returns a Gateway config with documented defaults. The single
// port 11717 serves the web console, the admin API and WS uci_net.
func DefaultConfig() Config {
	return Config{
		Listen: "0.0.0.0:11717",
		Policy: PolicyConfig{
			Lifecycle:      "on_demand",
			Allocation:     "exclusive",
			Scheduler:      "least_load",
			ResumeWindow:   60,
			QueueTimeout:   30,
			MaxHops:        1,
			HealthInterval: 15,
		},
		Billing: BillingConfig{Metering: "duration"},
	}
}

// Validate normalizes and checks a Gateway config.
func (c *Config) Validate() error {
	if c.Listen == "" {
		return errors.New("gateway: listen address is required")
	}
	if c.Policy.Lifecycle == "" {
		c.Policy.Lifecycle = "on_demand"
	}
	if c.Policy.Allocation == "" {
		c.Policy.Allocation = "exclusive"
	}
	if c.Policy.Scheduler == "" {
		c.Policy.Scheduler = "least_load"
	}
	if c.Policy.ResumeWindow <= 0 {
		c.Policy.ResumeWindow = 60
	}
	if c.Policy.QueueTimeout <= 0 {
		c.Policy.QueueTimeout = 30
	}
	if c.Policy.MaxHops <= 0 {
		c.Policy.MaxHops = 1
	}
	if c.Policy.HealthInterval <= 0 {
		c.Policy.HealthInterval = 15
	}
	if err := c.Engine.normalize(); err != nil {
		return err
	}
	if env, err := envkv.Parse(c.Upstream.Env); err != nil {
		return fmt.Errorf("gateway: upstream.env: %w", err)
	} else {
		c.Upstream.Env = env
	}
	if c.Upstream.URL != "" {
		if c.Upstream.Interval <= 0 {
			c.Upstream.Interval = time.Second
		}
		if c.Upstream.Mode == "" {
			c.Upstream.Mode = "provider"
		}
	}
	switch c.Policy.Lifecycle {
	case "on_demand", "pool":
	default:
		return fmt.Errorf("gateway: unknown lifecycle %q", c.Policy.Lifecycle)
	}
	switch c.Policy.Allocation {
	case "exclusive", "queue", "quota":
	default:
		return fmt.Errorf("gateway: unknown allocation %q", c.Policy.Allocation)
	}
	if c.Policy.Lifecycle == "pool" && c.Policy.PoolSize < 0 {
		return errors.New("gateway: pool_size cannot be negative")
	}
	for i, b := range c.Backends {
		if b.Addr == "" {
			return fmt.Errorf("gateway: backends[%d].addr is required", i)
		}
		if b.Weight < 0 {
			return fmt.Errorf("gateway: backends[%d].weight cannot be negative", i)
		}
	}
	return nil
}

// Server is a running Gateway.
type Server struct {
	cfg    Config
	engine EngineConfig
	log    *slog.Logger
	sched  Scheduler
	// providerState is the operator's on/off choice per provider node, keyed
	// by node ID. It outlives the backend rows, which are rebuilt from the
	// inbound links.
	providerState map[string]bool
	billing       *biller
	startedAt     time.Time

	mu        sync.Mutex
	wsLn      *transport.WSListener
	netLn     net.Listener
	session   map[string]*Session
	conns     map[transport.Conn]struct{}
	closed    bool
	closeCh   chan struct{}
	pool      *pool
	backends  []*Backend
	local     *Backend
	stateFile string
}

// New creates a Gateway.
func New(cfg Config, log *slog.Logger) (*Server, error) {
	return NewWithState(cfg, log, "")
}

// NewWithState is New plus a persisted admin state file (backends + policy +
// engine). An empty statePath keeps everything in memory only.
func NewWithState(cfg Config, log *slog.Logger, statePath string) (*Server, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if log == nil {
		log = slog.Default()
	}
	sched, err := NewScheduler(cfg.Policy.Scheduler)
	if err != nil {
		return nil, err
	}
	// The upstream env applies to every dial this process makes (provider
	// links, downstream backends, health probes) so a proxy configured for
	// the hub is visible to net/http's ProxyFromEnvironment. Unlike the shell
	// there is no "config not in effect" mode: a bad entry stops startup.
	if err := envkv.Apply(cfg.Upstream.Env); err != nil {
		return nil, err
	}
	g := &Server{
		cfg:           cfg,
		engine:        cfg.Engine,
		log:           log,
		sched:         sched,
		providerState: map[string]bool{},
		billing:       newBiller(cfg.Billing, log),
		startedAt:     time.Now(),
		session:       map[string]*Session{},
		conns:         map[transport.Conn]struct{}{},
		closeCh:       make(chan struct{}),
	}
	for _, bc := range cfg.Backends {
		g.backends = append(g.backends, newBackend(bc))
	}
	g.rebuildLocal()
	if statePath != "" {
		g.loadState(statePath)
	}
	if cfg.Policy.Lifecycle == "pool" && cfg.Policy.PoolSize > 0 {
		g.pool = newPool(cfg.Policy.PoolSize, func() (*backendSession, error) {
			return g.dialBackend(context.Background(), 0)
		})
		g.pool.start()
	}
	return g, nil
}

// localFullCount is how many consumer sessions this Gateway is holding back:
// accepted but still waiting for a backend (queued or about to queue). A
// client uses it to tell "your engine is busy" from "your engine is broken".
func (g *Server) localFullCount() int {
	g.mu.Lock()
	sessions := make([]*Session, 0, len(g.session))
	for _, s := range g.session {
		sessions = append(sessions, s)
	}
	g.mu.Unlock()
	n := 0
	for _, s := range sessions {
		if s.waitingOnBackend() {
			n++
		}
	}
	return n
}

// rebuildLocal installs (or removes) the synthetic local-engine backend from
// the current EngineConfig. It must be called with no lock held.
func (g *Server) rebuildLocal() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.rebuildLocalLocked(g.engine)
}

// rebuildLocalLocked makes the synthetic local-engine backend match cfg. The
// backend is updated in place so pointers handed out earlier (schedulers,
// status snapshots) keep seeing the current row.
func (g *Server) rebuildLocalLocked(cfg EngineConfig) {

	cfg.normalizeLastPath(g.engine)
	g.engine = cfg
	configured := cfg.Enabled() || cfg.LastPath != "" || cfg.Name != "" || len(cfg.Args) > 0 || len(cfg.Env) > 0 || len(cfg.Options) > 0

	local := g.local
	if local == nil {
		for _, b := range g.backends {
			if b.Local() {
				local = b
				break
			}
		}
	}
	if !configured {
		if local != nil {
			g.dropLocalLocked(local)
		}
		g.engine = EngineConfig{}
		return
	}
	if local == nil {
		local = newBackend(BackendConfig{Addr: "local"})
		g.backends = append(g.backends, local)
	}
	local.mu.Lock()
	local.local, local.disabled = cfg.Enabled(), !cfg.Enabled()
	// The synthetic local row is never health-probed; it is usable exactly
	// when the engine is switched on.
	local.healthy = cfg.Enabled()
	local.failures, local.lastError = 0, ""
	local.cfg.Name = displayName(cfg.Name)
	local.cfg.Weight = cfg.Weight
	local.cfg.MaxSessions = cfg.MaxSessions
	local.mu.Unlock()
	// Switch-on and switch-off keep the same row, so a stale row can never be
	// listed twice; g.local is the row a session actually spawns on.
	if cfg.Enabled() {
		g.local = local
	} else {
		g.local = nil
	}
}

// dropLocalLocked removes one local row from the backend list.
func (g *Server) dropLocalLocked(local *Backend) {
	kept := make([]*Backend, 0, len(g.backends))
	for _, b := range g.backends {
		if b != local {
			kept = append(kept, b)
		}
	}
	g.backends = kept
	if g.local == local {
		g.local = nil
	}
}

// displayName is the label the console and status show for this Gateway's own
// engine. An unnamed engine is "本地", so its row is never blank.
func displayName(name string) string {
	if name == "" {
		return "本地"
	}
	return name
}

// LocalEngine returns the effective local engine config.
func (g *Server) LocalEngine() EngineConfig {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.engine
}

// ListenAndServe binds the configured address and serves until ctx is done.
// One port serves the HTTP console, the admin API and WS uci_net.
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

// Close stops the Gateway, its sessions and any pre-warmed pool.
func (g *Server) Close() error {
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return nil
	}
	g.closed = true
	netLn := g.netLn
	sessions := make([]*Session, 0, len(g.session))
	for _, s := range g.session {
		sessions = append(sessions, s)
	}
	conns := make([]transport.Conn, 0, len(g.conns))
	for c := range g.conns {
		conns = append(conns, c)
	}
	g.mu.Unlock()

	close(g.closeCh)
	if netLn != nil {
		_ = netLn.Close()
	}
	for _, s := range sessions {
		s.close("gateway shutting down")
	}
	for _, c := range conns {
		_ = c.Close()
	}
	g.closeProviderSlots()
	if g.pool != nil {
		g.pool.close()
	}
	return nil
}

// handleConn runs the handshake and then either hands the connection to a
// provider slot pool (returns true: the caller must not close it) or runs a
// consumer session until the peer goes away (returns false).
func (g *Server) handleConn(ctx context.Context, conn transport.Conn) (transferred bool) {
	_ = conn.SetReadDeadline(time.Now().Add(30 * time.Second))
	helloMsg, err := readExpect(conn, protocol.TypeHello)
	if err != nil {
		g.log.Debug("gateway: handshake failed", "err", err)
		return false
	}
	var hello protocol.Hello
	if err := helloMsg.Decode(&hello); err != nil {
		_ = sendError(conn, "bad HELLO: "+err.Error())
		return false
	}
	if !protocol.CompatibleVersion(hello.Version) {
		_ = sendError(conn, fmt.Sprintf("incompatible protocol %q", hello.Version))
		return false
	}
	role := hello.Role
	if role == "" {
		role = protocol.RoleConsumer
	}
	if role != protocol.RoleConsumer && role != protocol.RoleProvider {
		_ = sendError(conn, "unknown role "+role)
		return false
	}
	if role == protocol.RoleConsumer && hello.Hops > g.CurrentPolicy().MaxHops {
		_ = sendError(conn, fmt.Sprintf("hop limit exceeded (%d > %d)", hello.Hops, g.CurrentPolicy().MaxHops))
		return false
	}

	engineCfg := g.LocalEngine()
	sessionID := protocol.NewID()
	welcome := protocol.MustJSON(protocol.TypeWelcome, protocol.Welcome{
		Version:      protocol.Version,
		Server:       "gateway",
		SessionID:    sessionID,
		AuthRequired: g.cfg.Token != "",
		Capacity:     engineCfg.MaxSessions,
		Full:         g.localFullCount(),
		Role:         role,
		Slots:        hello.Capacity,
	})
	welcome.SessionID = sessionID
	if err := conn.WriteMessage(welcome); err != nil {
		return false
	}

	if g.cfg.Token != "" {
		_ = conn.SetReadDeadline(time.Now().Add(30 * time.Second))
		authMsg, err := readExpect(conn, protocol.TypeAuth)
		if err != nil {
			_ = conn.WriteMessage(&protocol.Message{Type: protocol.TypeAuthFail, Error: "authentication required"})
			return false
		}
		var auth protocol.Auth
		_ = authMsg.Decode(&auth)
		if subtle.ConstantTimeCompare([]byte(auth.Token), []byte(g.cfg.Token)) != 1 {
			fail := protocol.MustJSON(protocol.TypeAuthFail, protocol.AuthResult{OK: false, Reason: "invalid token"})
			fail.Error = "invalid token"
			_ = conn.WriteMessage(fail)
			return false
		}
		_ = conn.WriteMessage(protocol.MustJSON(protocol.TypeAuthOK, protocol.AuthResult{OK: true}))
	}

	if role == protocol.RoleProvider {
		return g.acceptProvider(conn, hello)
	}

	cur := newSession(g, sessionID, conn, hello.Hops, hello.Client == "probe")
	// Until a backend binds, this session is waiting for compute; that is what
	// WELCOME's full count reports to a client arriving behind it.
	cur.queued.Store(true)
	// Start the backend now instead of on the first command. Spawning a local
	// engine means loading NNUE, allocating Hash and sizing the thread pool —
	// seconds with realistic options — and doing that lazily puts the whole
	// cost on the client's first `go`/`bench`, long after it connected. Health
	// probes are skipped: they are short-lived and must not spawn engines.
	if !cur.probe {
		c := cur
		go func() {
			if err := c.ensureBackend(ctx); err != nil {
				g.log.Debug("gateway: eager backend failed", "session", c.id, "err", err)
			}
		}()
	}
	defer func() {
		if cur != nil {
			cur.detach(conn)
		}
	}()

	for {
		_ = conn.SetReadDeadline(time.Now().Add(120 * time.Second))
		m, err := conn.ReadMessage()
		if err != nil {
			g.log.Debug("gateway: connection closed", "session", cur.id, "err", err)
			return false
		}
		switch m.Type {
		case protocol.TypeUCIIn:
			line, err := m.Line()
			if err != nil {
				_ = sendError(conn, err.Error())
				continue
			}
			if err := cur.input(ctx, line); err != nil {
				_ = sendError(conn, err.Error())
				continue
			}
			if isQuit(line) {
				cur.close("client quit")
				cur = nil
				return false
			}
		case protocol.TypeResume:
			var resume protocol.Resume
			if err := m.Decode(&resume); err != nil {
				_ = sendError(conn, err.Error())
				continue
			}
			target, ok := g.tryResume(m.SessionID, resume.LastSeq, conn)
			if !ok {
				miss := protocol.MustJSON(protocol.TypeResumeMiss, protocol.ResumeMiss{Reason: "session not retained"})
				miss.SessionID = sessionID
				_ = conn.WriteMessage(miss)
				continue
			}
			if cur != nil && cur != target {
				cur.abandon()
			}
			cur = target
		case protocol.TypeReplay:
			var replay protocol.Replay
			if err := m.Decode(&replay); err != nil {
				_ = sendError(conn, err.Error())
				continue
			}
			if err := cur.restore(ctx, replay.State); err != nil {
				_ = sendError(conn, "replay: "+err.Error())
				continue
			}
			ok := protocol.MustJSON(protocol.TypeResumeOK, protocol.ResumeOK{LastSeq: cur.lastSeq()})
			ok.SessionID = cur.id
			_ = conn.WriteMessage(ok)
		case protocol.TypePing:
			_ = conn.WriteMessage(&protocol.Message{Type: protocol.TypePong, SessionID: sessionID, Payload: m.Payload})
		case protocol.TypePong:
		case protocol.TypeClose:
			cur.close("client closed")
			cur = nil
			return false
		case protocol.TypeAuth:
			_ = conn.WriteMessage(protocol.MustJSON(protocol.TypeAuthOK, protocol.AuthResult{OK: true}))
		default:
			_ = sendError(conn, "unexpected message type "+string(m.Type))
		}
	}
}

// dialBackend picks a backend and opens a uci_net session to it. The returned
// backendSession owns one reserved slot and must be closed.
func (g *Server) dialBackend(ctx context.Context, hops int) (*backendSession, error) {
	if g.pool != nil {
		if bs := g.pool.take(); bs != nil {
			return bs, nil
		}
	}
	g.mu.Lock()
	all := append([]*Backend(nil), g.backends...)
	sched := g.sched
	g.mu.Unlock()
	if len(all) == 0 {
		return nil, errors.New("gateway: no backends configured")
	}
	var lastErr error
	failed := map[*Backend]bool{}
	for attempt := 0; attempt < len(all); attempt++ {
		candidates := make([]*Backend, 0, len(all))
		for _, b := range all {
			if !failed[b] {
				candidates = append(candidates, b)
			}
		}
		b := sched.Pick(candidates)
		if b == nil {
			break
		}
		if !b.TryAcquire() {
			failed[b] = true
			continue
		}
		bs, err := g.dial(ctx, b, hops)
		if err != nil {
			b.Release()
			lastErr = err
			failed[b] = true
			continue
		}
		return bs, nil
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, errCapacity
}

func (g *Server) dial(ctx context.Context, b *Backend, hops int) (*backendSession, error) {
	if b.Provider() {
		ep := b.takeSlot()
		if ep == nil {
			return nil, errCapacity
		}
		return &backendSession{backend: b, client: ep}, nil
	}
	if b.Local() {
		client, err := g.spawnLocal(g.LocalEngine())
		if err != nil {
			return nil, err
		}
		return &backendSession{backend: b, client: client}, nil
	}
	if g.CurrentPolicy().ShellPath != "" {
		return g.spawnShell(b)
	}
	dctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	client, err := remote.Dial(dctx, transport.WS{}, b.cfg.Addr, remote.Config{
		Client: "gateway",
		Token:  b.cfg.Token,
		Hops:   hops + 1,
	})
	if err != nil {
		return nil, err
	}
	b.SetAdvertised(client.Capacity())
	return &backendSession{backend: b, client: client}, nil
}

// spawnShell starts a Shell_g process pointed at the backend address and
// exposes its stdio as a UCI session. This is the documented cascade shape:
// the Gateway cannot tell a Shell from a real engine.
func (g *Server) spawnShell(b *Backend) (*backendSession, error) {
	args := []string{"shell", "--addr", b.cfg.Addr}
	if b.cfg.Token != "" {
		args = append(args, "--token", b.cfg.Token)
	}
	eng, err := engine.Start(engine.Config{
		Path:   g.CurrentPolicy().ShellPath,
		Args:   args,
		Stderr: gatewayLogWriter{g.log},
	})
	if err != nil {
		return nil, err
	}
	return &backendSession{backend: b, client: &stdioClient{eng: eng}}, nil
}

// stdioClient adapts an engine.Engine (a Shell_g's stdio) to the Gateway's
// backend client surface.
type stdioClient struct{ eng *engine.Engine }

func (c *stdioClient) Send(line string) error { return c.eng.Send(line) }
func (c *stdioClient) Lines() <-chan string   { return c.eng.Lines() }
func (c *stdioClient) SessionID() string      { return "" }
func (c *stdioClient) Close() error           { return c.eng.Close() }

type gatewayLogWriter struct{ log *slog.Logger }

func (w gatewayLogWriter) Write(p []byte) (int, error) {
	for _, line := range strings.Split(strings.TrimRight(string(p), "\n"), "\n") {
		if line != "" {
			w.log.Debug("shell stderr", "line", line)
		}
	}
	return len(p), nil
}

// openBackend honors the allocation policy: exclusive fails immediately when
// all backends are full; queue/quota wait up to queue_timeout.
// setWaiting, when non-nil, is told whether this call is sitting in the queue.
func (g *Server) openBackend(ctx context.Context, hops int, setWaiting func(bool)) (*backendSession, error) {
	policy := g.CurrentPolicy()
	bs, err := g.dialBackend(ctx, hops)
	if err == nil {
		return bs, nil
	}
	if !errors.Is(err, errCapacity) || policy.Allocation == "exclusive" {
		return nil, err
	}
	mark := setWaiting
	if mark == nil {
		mark = func(bool) {}
	}
	mark(true)
	defer mark(false)
	deadline := time.Now().Add(time.Duration(policy.QueueTimeout) * time.Second)
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		default:
		}
		if time.Now().After(deadline) {
			return nil, errCapacity
		}
		time.Sleep(100 * time.Millisecond)
		if bs, err := g.dialBackend(ctx, hops); err == nil {
			return bs, nil
		}
	}
}

func (g *Server) register(s *Session) {
	g.mu.Lock()
	if !g.closed {
		g.session[s.id] = s
	}
	g.mu.Unlock()
}

func (g *Server) remove(s *Session) {
	g.mu.Lock()
	if g.session[s.id] == s {
		delete(g.session, s.id)
	}
	g.mu.Unlock()
}

func (g *Server) lookup(id string) *Session {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.session[id]
}

func (g *Server) tryResume(id string, lastSeq uint64, conn transport.Conn) (*Session, bool) {
	s := g.lookup(id)
	if s == nil {
		return nil, false
	}
	if !s.attach(conn, lastSeq) {
		s.close("resume missed")
		return nil, false
	}
	return s, true
}

func readExpect(conn transport.Conn, want protocol.Type) (*protocol.Message, error) {
	for {
		m, err := conn.ReadMessage()
		if err != nil {
			return nil, err
		}
		if m.Type == protocol.TypePing {
			_ = conn.WriteMessage(&protocol.Message{Type: protocol.TypePong, Payload: m.Payload})
			continue
		}
		if m.Type != want {
			return nil, fmt.Errorf("expected %s, got %s", want, m.Type)
		}
		return m, nil
	}
}

func sendError(conn transport.Conn, msg string) error {
	return conn.WriteMessage(&protocol.Message{Type: protocol.TypeError, Error: msg})
}

func isQuit(line string) bool {
	for len(line) > 0 && (line[0] == ' ' || line[0] == '\t') {
		line = line[1:]
	}
	return line == "quit"
}
