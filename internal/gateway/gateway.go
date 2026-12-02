package gateway

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"uci_hub/internal/engine"
	"uci_hub/internal/protocol"
	"uci_hub/internal/remote"
	"uci_hub/internal/transport"
)

// Config describes a Gateway.
type Config struct {
	Listen    string
	WebListen string // when non-empty, start an HTTP server (web UI + WS uci_net)
	Token     string
	Backends  []BackendConfig
	Policy    PolicyConfig
	Billing   BillingConfig
}

// DefaultConfig returns a Gateway config with documented defaults.
func DefaultConfig() Config {
	return Config{
		Listen: "0.0.0.0:1717",
		Policy: PolicyConfig{
			Lifecycle:    "on_demand",
			Allocation:   "exclusive",
			Scheduler:    "least_load",
			ResumeWindow: 60,
			QueueTimeout: 30,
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
	cfg       Config
	trans     transport.Transport
	log       *slog.Logger
	sched     Scheduler
	backends  []*Backend
	billing   *biller
	startedAt time.Time

	mu      sync.Mutex
	ln      transport.Listener
	wsLn    *transport.WSListener
	httpSrv *http.Server
	session map[string]*Session
	conns   map[transport.Conn]struct{}
	closed  bool
	closeCh chan struct{}
	pool    *pool
}

// New creates a Gateway.
func New(cfg Config, trans transport.Transport, log *slog.Logger) (*Server, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if trans == nil {
		trans = transport.TCP{}
	}
	if log == nil {
		log = slog.Default()
	}
	sched, err := NewScheduler(cfg.Policy.Scheduler)
	if err != nil {
		return nil, err
	}
	g := &Server{
		cfg:       cfg,
		trans:     trans,
		log:       log,
		sched:     sched,
		billing:   newBiller(cfg.Billing, log),
		startedAt: time.Now(),
		session:   map[string]*Session{},
		conns:     map[transport.Conn]struct{}{},
		closeCh:   make(chan struct{}),
	}
	for _, bc := range cfg.Backends {
		g.backends = append(g.backends, &Backend{cfg: bc})
	}
	if cfg.Policy.Lifecycle == "pool" && cfg.Policy.PoolSize > 0 {
		g.pool = newPool(cfg.Policy.PoolSize, func() (*backendSession, error) {
			return g.dialBackend(context.Background(), "", 0)
		})
		g.pool.start()
	}
	return g, nil
}

// ListenAndServe binds the configured address and serves until ctx is done.
func (g *Server) ListenAndServe(ctx context.Context) error {
	ln, err := g.trans.Listen(g.cfg.Listen)
	if err != nil {
		return err
	}
	g.mu.Lock()
	g.ln = ln
	g.mu.Unlock()
	return g.Serve(ctx)
}

// Serve accepts uci_net connections on the current listener.
func (g *Server) Serve(ctx context.Context) error {
	g.mu.Lock()
	ln := g.ln
	g.mu.Unlock()
	if ln == nil {
		return errors.New("gateway: listener not initialized")
	}
	g.log.Info("gateway listening", "addr", ln.Addr().String(), "backends", len(g.backends),
		"lifecycle", g.cfg.Policy.Lifecycle, "scheduler", g.cfg.Policy.Scheduler)

	stop := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
		case <-g.closeCh:
		}
		close(stop)
		_ = ln.Close()
	}()

	for {
		conn, err := ln.Accept()
		if err != nil {
			select {
			case <-stop:
				return nil
			default:
				return err
			}
		}
		g.mu.Lock()
		g.conns[conn] = struct{}{}
		g.mu.Unlock()
		go func() {
			defer func() {
				g.mu.Lock()
				delete(g.conns, conn)
				g.mu.Unlock()
				_ = conn.Close()
			}()
			g.handleConn(ctx, conn)
		}()
	}
}

// Addr returns the bound listen address.
func (g *Server) Addr() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.ln == nil {
		return g.cfg.Listen
	}
	return g.ln.Addr().String()
}

// Close stops the Gateway, its sessions and any pre-warmed pool.
func (g *Server) Close() error {
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return nil
	}
	g.closed = true
	ln := g.ln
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
	if ln != nil {
		_ = ln.Close()
	}
	for _, s := range sessions {
		s.close("gateway shutting down")
	}
	for _, c := range conns {
		_ = c.Close()
	}
	if g.pool != nil {
		g.pool.close()
	}
	return nil
}

func (g *Server) handleConn(ctx context.Context, conn transport.Conn) {
	_ = conn.SetReadDeadline(time.Now().Add(30 * time.Second))
	helloMsg, err := readExpect(conn, protocol.TypeHello)
	if err != nil {
		g.log.Debug("gateway: handshake failed", "err", err)
		return
	}
	var hello protocol.Hello
	if err := helloMsg.Decode(&hello); err != nil {
		_ = sendError(conn, "bad HELLO: "+err.Error())
		return
	}
	if !protocol.CompatibleVersion(hello.Version) {
		_ = sendError(conn, fmt.Sprintf("incompatible protocol %q", hello.Version))
		return
	}

	sessionID := protocol.NewID()
	welcome := protocol.MustJSON(protocol.TypeWelcome, protocol.Welcome{
		Version:      protocol.Version,
		Server:       "gateway",
		SessionID:    sessionID,
		AuthRequired: g.cfg.Token != "",
	})
	welcome.SessionID = sessionID
	if err := conn.WriteMessage(welcome); err != nil {
		return
	}

	if g.cfg.Token != "" {
		_ = conn.SetReadDeadline(time.Now().Add(30 * time.Second))
		authMsg, err := readExpect(conn, protocol.TypeAuth)
		if err != nil {
			_ = conn.WriteMessage(&protocol.Message{Type: protocol.TypeAuthFail, Error: "authentication required"})
			return
		}
		var auth protocol.Auth
		_ = authMsg.Decode(&auth)
		if subtle.ConstantTimeCompare([]byte(auth.Token), []byte(g.cfg.Token)) != 1 {
			fail := protocol.MustJSON(protocol.TypeAuthFail, protocol.AuthResult{OK: false, Reason: "invalid token"})
			fail.Error = "invalid token"
			_ = conn.WriteMessage(fail)
			return
		}
		_ = conn.WriteMessage(protocol.MustJSON(protocol.TypeAuthOK, protocol.AuthResult{OK: true}))
	}

	cur := newSession(g, sessionID, conn, hello.EngineType)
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
			return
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
				return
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
			return
		case protocol.TypeAuth:
			_ = conn.WriteMessage(protocol.MustJSON(protocol.TypeAuthOK, protocol.AuthResult{OK: true}))
		default:
			_ = sendError(conn, "unexpected message type "+string(m.Type))
		}
	}
}

// dialBackend picks a backend and opens a uci_net session to it. The returned
// backendSession owns one reserved slot and must be closed.
func (g *Server) dialBackend(ctx context.Context, engineType string, tries int) (*backendSession, error) {
	if g.pool != nil {
		if bs := g.pool.take(); bs != nil {
			return bs, nil
		}
	}
	if len(g.backends) == 0 {
		return nil, errors.New("gateway: no backends configured")
	}
	var lastErr error
	failed := map[*Backend]bool{}
	for attempt := 0; attempt < len(g.backends); attempt++ {
		candidates := make([]*Backend, 0, len(g.backends))
		for _, b := range g.backends {
			if !failed[b] {
				candidates = append(candidates, b)
			}
		}
		b := g.sched.Pick(candidates, engineType)
		if b == nil {
			break
		}
		if !b.TryAcquire() {
			failed[b] = true
			continue
		}
		bs, err := g.dial(ctx, b, engineType)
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

func (g *Server) dial(ctx context.Context, b *Backend, engineType string) (*backendSession, error) {
	if g.cfg.Policy.ShellPath != "" {
		return g.spawnShell(b)
	}
	dctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	client, err := remote.Dial(dctx, g.trans, b.cfg.Addr, remote.Config{
		Client:     "gateway",
		Token:      b.cfg.Token,
		EngineType: engineType,
	})
	if err != nil {
		return nil, err
	}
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
		Path:   g.cfg.Policy.ShellPath,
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
func (g *Server) openBackend(ctx context.Context, engineType string) (*backendSession, error) {
	bs, err := g.dialBackend(ctx, engineType, 0)
	if err == nil {
		return bs, nil
	}
	if !errors.Is(err, errCapacity) || g.cfg.Policy.Allocation == "exclusive" {
		return nil, err
	}
	deadline := time.Now().Add(time.Duration(g.cfg.Policy.QueueTimeout) * time.Second)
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
		if bs, err := g.dialBackend(ctx, engineType, 0); err == nil {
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
