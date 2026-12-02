// Package node implements the compute-server profile: a uci_net server whose
// backend is a real UCI engine subprocess. It is intentionally small and
// stateless: no session persistence, no scheduling, no billing.
package node

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"uci_hub/internal/protocol"
	"uci_hub/internal/transport"
)

// Config describes a Node.
type Config struct {
	Listen     string
	Token      string
	EnginePath string
	EngineArgs []string
	EngineEnv  []string
	EngineType string
	// Options are applied to every engine process this node starts.
	Options map[string]string
	// MaxSessions caps concurrent sessions. Zero means unlimited.
	MaxSessions int
	// Queueing makes new sessions wait for a free slot instead of failing.
	Queueing bool
	// QueueTimeout bounds the wait when Queueing is true.
	QueueTimeout time.Duration
	// ReadyTimeout bounds engine startup handshake.
	ReadyTimeout time.Duration
	// ReadTimeout bounds how long the server waits for any client message
	// (clients ping well within it).
	ReadTimeout time.Duration
}

// DefaultConfig returns a Node config with sane defaults.
func DefaultConfig() Config {
	return Config{
		Listen:       "0.0.0.0:1717",
		Options:      map[string]string{},
		MaxSessions:  4,
		QueueTimeout: 30 * time.Second,
		ReadyTimeout: 30 * time.Second,
		ReadTimeout:  120 * time.Second,
	}
}

// Validate checks required fields and normalizes defaults.
func (c *Config) Validate() error {
	if c.Listen == "" {
		return errors.New("node: listen address is required")
	}
	if c.EnginePath == "" {
		return errors.New("node: engine_path is required")
	}
	if c.MaxSessions < 0 {
		return errors.New("node: max_sessions cannot be negative")
	}
	if c.ReadyTimeout <= 0 {
		c.ReadyTimeout = 30 * time.Second
	}
	if c.QueueTimeout <= 0 {
		c.QueueTimeout = 30 * time.Second
	}
	if c.ReadTimeout <= 0 {
		c.ReadTimeout = 120 * time.Second
	}
	if c.Options == nil {
		c.Options = map[string]string{}
	}
	return nil
}

// Server is a running Node.
type Server struct {
	cfg   Config
	trans transport.Transport
	log   *slog.Logger

	mu      sync.Mutex
	ln      transport.Listener
	conns   map[transport.Conn]struct{}
	closed  bool
	slots   chan struct{}
	closeCh chan struct{}
}

// New creates a Node server.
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
	s := &Server{
		cfg:     cfg,
		trans:   trans,
		log:     log,
		conns:   map[transport.Conn]struct{}{},
		closeCh: make(chan struct{}),
	}
	if cfg.MaxSessions > 0 {
		s.slots = make(chan struct{}, cfg.MaxSessions)
	}
	return s, nil
}

// ListenAndServe listens on the configured address and serves until ctx is
// done or the server is closed.
func (s *Server) ListenAndServe(ctx context.Context) error {
	ln, err := s.trans.Listen(s.cfg.Listen)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.ln = ln
	s.mu.Unlock()
	return s.Serve(ctx)
}

// Serve accepts connections on ln.
func (s *Server) Serve(ctx context.Context) error {
	s.mu.Lock()
	ln := s.ln
	s.mu.Unlock()
	if ln == nil {
		return errors.New("node: listener not initialized")
	}
	s.log.Info("node listening", "addr", ln.Addr().String(), "engine", s.cfg.EnginePath, "engine_type", s.cfg.EngineType)

	stop := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
		case <-s.closeCh:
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
		s.track(conn, true)
		go func() {
			defer s.track(conn, false)
			defer conn.Close()
			s.handleConn(ctx, conn)
		}()
	}
}

// Addr returns the bound listen address.
func (s *Server) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ln == nil {
		return s.cfg.Listen
	}
	return s.ln.Addr().String()
}

// Close stops the server and all sessions.
func (s *Server) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	ln := s.ln
	conns := make([]transport.Conn, 0, len(s.conns))
	for c := range s.conns {
		conns = append(conns, c)
	}
	s.mu.Unlock()

	close(s.closeCh)
	if ln != nil {
		_ = ln.Close()
	}
	for _, c := range conns {
		_ = c.Close()
	}
	return nil
}

func (s *Server) track(c transport.Conn, add bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if add {
		s.conns[c] = struct{}{}
	} else {
		delete(s.conns, c)
	}
}

func (s *Server) handleConn(ctx context.Context, conn transport.Conn) {
	_ = conn.SetReadDeadline(time.Now().Add(30 * time.Second))
	helloMsg, err := readExpect(conn, protocol.TypeHello)
	if err != nil {
		s.log.Debug("node: handshake failed", "err", err)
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

	if err := s.acquireSlot(ctx); err != nil {
		_ = sendError(conn, "capacity: "+err.Error())
		return
	}
	defer s.releaseSlot()

	sessionID := protocol.NewID()
	sess, err := newSession(s.cfg, conn, sessionID, s.log)
	if err != nil {
		_ = sendError(conn, "engine: "+err.Error())
		return
	}
	defer sess.Close()

	welcome := protocol.MustJSON(protocol.TypeWelcome, protocol.Welcome{
		Version:      protocol.Version,
		Server:       "node",
		EngineType:   s.cfg.EngineType,
		SessionID:    sessionID,
		AuthRequired: s.cfg.Token != "",
	})
	welcome.SessionID = sessionID
	if err := conn.WriteMessage(welcome); err != nil {
		return
	}

	if s.cfg.Token != "" {
		_ = conn.SetReadDeadline(time.Now().Add(s.cfg.ReadTimeout))
		authMsg, err := readExpect(conn, protocol.TypeAuth)
		if err != nil {
			_ = conn.WriteMessage(&protocol.Message{Type: protocol.TypeAuthFail, Error: "authentication required"})
			return
		}
		var auth protocol.Auth
		_ = authMsg.Decode(&auth)
		if subtle.ConstantTimeCompare([]byte(auth.Token), []byte(s.cfg.Token)) != 1 {
			fail := protocol.MustJSON(protocol.TypeAuthFail, protocol.AuthResult{OK: false, Reason: "invalid token"})
			fail.Error = "invalid token"
			_ = conn.WriteMessage(fail)
			return
		}
		_ = conn.WriteMessage(protocol.MustJSON(protocol.TypeAuthOK, protocol.AuthResult{OK: true}))
	}

	go sess.pump()

	for {
		_ = conn.SetReadDeadline(time.Now().Add(s.cfg.ReadTimeout))
		m, err := conn.ReadMessage()
		if err != nil {
			s.log.Debug("node: connection closed", "session", sessionID, "err", err)
			return
		}
		switch m.Type {
		case protocol.TypeUCIIn:
			line, err := m.Line()
			if err != nil {
				_ = sendError(conn, err.Error())
				continue
			}
			if err := sess.Input(line); err != nil {
				_ = sendError(conn, "engine: "+err.Error())
			}
			if isQuit(line) {
				return
			}
		case protocol.TypeResume:
			// A Node keeps no session state by design; recovery is the
			// Gateway's job. Always tell the client to replay.
			miss := protocol.MustJSON(protocol.TypeResumeMiss, protocol.ResumeMiss{Reason: "node holds no retained sessions"})
			miss.SessionID = sessionID
			_ = conn.WriteMessage(miss)
		case protocol.TypeReplay:
			var replay protocol.Replay
			if err := m.Decode(&replay); err != nil {
				_ = sendError(conn, err.Error())
				continue
			}
			if err := sess.Replay(replay.State); err != nil {
				_ = sendError(conn, "replay: "+err.Error())
				continue
			}
			ok := protocol.MustJSON(protocol.TypeResumeOK, protocol.ResumeOK{LastSeq: sess.LastSeq()})
			ok.SessionID = sessionID
			_ = conn.WriteMessage(ok)
		case protocol.TypePing:
			_ = conn.WriteMessage(&protocol.Message{Type: protocol.TypePong, SessionID: sessionID, Payload: m.Payload})
		case protocol.TypePong:
			// liveness; read deadline is refreshed each loop
		case protocol.TypeClose:
			return
		case protocol.TypeAuth:
			_ = conn.WriteMessage(protocol.MustJSON(protocol.TypeAuthOK, protocol.AuthResult{OK: true}))
		default:
			_ = sendError(conn, "unexpected message type "+string(m.Type))
		}
	}
}

func (s *Server) acquireSlot(ctx context.Context) error {
	if s.slots == nil {
		return nil
	}
	if !s.cfg.Queueing {
		select {
		case s.slots <- struct{}{}:
			return nil
		default:
			return errors.New("all sessions busy")
		}
	}
	timer := time.NewTimer(s.cfg.QueueTimeout)
	defer timer.Stop()
	select {
	case s.slots <- struct{}{}:
		return nil
	case <-timer.C:
		return errors.New("queue timeout")
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Server) releaseSlot() {
	if s.slots == nil {
		return
	}
	select {
	case <-s.slots:
	default:
	}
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
