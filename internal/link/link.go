// Package link implements one ws-ucinet connection: the HELLO/WELCOME
// handshake in both directions, the framed UCI_IN/UCI_OUT streams, keepalive,
// and an orderly close.
//
// A Link is symmetric on purpose. It exposes both directions — Send (UCI_IN)
// and SendOutput (UCI_OUT), Commands and Outputs — and the handshake decides
// which side actually uses which. The TCP/WebSocket connection direction is
// unrelated to that: a provider may dial a hub (the usual NAT-friendly shape)
// or a consumer may dial a provider.
package link

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"uci_hub/internal/protocol"
	"uci_hub/internal/transport"
)

const (
	// DefaultPingInterval is how often each end probes the peer. Both ends
	// probe, so a dead compute node or client is noticed from either side.
	DefaultPingInterval = 5 * time.Second
	// DefaultIdleTimeout is how long a probe may go unanswered before the link
	// is called dead. Detection therefore takes at most PingInterval+this.
	DefaultIdleTimeout = 10 * time.Second
	// DefaultDialTimeout bounds the TCP/WS dial and the handshake.
	DefaultDialTimeout = 15 * time.Second
	// handshakeTimeout bounds the HELLO/WELCOME/AUTH exchange.
	handshakeTimeout = 30 * time.Second

	lineBuffer = 1024
)

// ErrClosed is returned when the link is already closed.
var ErrClosed = errors.New("link: closed")

// ErrAuth is returned when either side rejects the token.
var ErrAuth = errors.New("link: authentication failed")

// DialConfig describes the dialing end.
type DialConfig struct {
	// Token, when non-empty, is presented after WELCOME.
	Token string
	// Agent is advertised in HELLO.
	Agent string
	// Role is the port this end has: consumer (default) or provider.
	Role string
	// NodeID is required when Role is provider.
	NodeID string
	// MaxSessions is the provider's total concurrent-session limit.
	MaxSessions int

	PingInterval time.Duration
	IdleTimeout  time.Duration
	DialTimeout  time.Duration
}

// ServerConfig describes the accepting end.
type ServerConfig struct {
	// Token, when non-empty, is required from peers.
	Token string
	// Agent is advertised in WELCOME.
	Agent string
	// PingInterval and IdleTimeout drive the heartbeats this end sends; the
	// accepting end probes too, so it does not depend on the dialer to notice
	// a half-open link.
	PingInterval time.Duration
	IdleTimeout  time.Duration
}

// Link is one live ws-ucinet connection.
type Link struct {
	conn transport.Conn

	role        string
	nodeID      string
	maxSessions int
	peerAgent   string
	sessionID   string

	in   chan string
	out  chan string
	done chan struct{}
	once sync.Once

	errMu sync.Mutex
	err   error
}

// Dial connects to addr and completes the handshake as the dialing end.
func Dial(ctx context.Context, t transport.Transport, addr string, cfg DialConfig) (*Link, error) {
	if cfg.PingInterval <= 0 {
		cfg.PingInterval = DefaultPingInterval
	}
	if cfg.IdleTimeout <= 0 {
		cfg.IdleTimeout = DefaultIdleTimeout
	}
	if cfg.DialTimeout <= 0 {
		cfg.DialTimeout = DefaultDialTimeout
	}
	role, ok := protocol.ValidRole(cfg.Role)
	if !ok {
		return nil, fmt.Errorf("link: unknown role %q", cfg.Role)
	}
	if role == protocol.RoleProvider && cfg.NodeID == "" {
		return nil, errors.New("link: provider role requires a node id")
	}
	agent := cfg.Agent
	if agent == "" {
		agent = protocol.Agent
	}

	dctx, cancel := context.WithTimeout(ctx, cfg.DialTimeout)
	defer cancel()
	conn, err := t.Dial(dctx, addr)
	if err != nil {
		return nil, err
	}

	if err := conn.SetReadDeadline(time.Now().Add(handshakeTimeout)); err != nil {
		_ = conn.Close()
		return nil, err
	}
	hello := protocol.MustJSON(protocol.TypeHello, protocol.Hello{
		Version:     protocol.Version,
		Agent:       agent,
		Role:        role,
		NodeID:      cfg.NodeID,
		MaxSessions: cfg.MaxSessions,
	})
	if err := conn.WriteMessage(hello); err != nil {
		_ = conn.Close()
		return nil, err
	}

	first, err := readControl(conn)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	if first.Type == protocol.TypeError {
		_ = conn.Close()
		return nil, fmt.Errorf("link: peer rejected hello: %s", first.Error)
	}
	if first.Type != protocol.TypeWelcome {
		_ = conn.Close()
		return nil, fmt.Errorf("link: expected WELCOME, got %s", first.Type)
	}
	var welcome protocol.Welcome
	if err := first.Decode(&welcome); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if !protocol.CompatibleVersion(welcome.Version) {
		_ = conn.Close()
		return nil, fmt.Errorf("link: peer speaks %q (want %q)", welcome.Version, protocol.Version)
	}
	sid := welcome.SessionID
	if sid == "" {
		sid = first.SessionID
	}
	if welcome.AuthRequired && cfg.Token == "" {
		_ = conn.Close()
		return nil, fmt.Errorf("%w: peer requires a token", ErrAuth)
	}
	if cfg.Token != "" {
		auth := protocol.MustJSON(protocol.TypeAuth, protocol.Auth{Token: cfg.Token})
		auth.SessionID = sid
		if err := conn.WriteMessage(auth); err != nil {
			_ = conn.Close()
			return nil, err
		}
		resp, err := readControl(conn)
		if err != nil {
			_ = conn.Close()
			return nil, err
		}
		if resp.Type == protocol.TypeAuthFail {
			_ = conn.Close()
			return nil, fmt.Errorf("%w: %s", ErrAuth, resp.Error)
		}
		if resp.Type != protocol.TypeAuthOK {
			_ = conn.Close()
			return nil, fmt.Errorf("link: expected AUTH_OK, got %s", resp.Type)
		}
	}
	_ = conn.SetReadDeadline(time.Time{})

	l := newLink(conn)
	l.role = role
	l.nodeID = cfg.NodeID
	l.maxSessions = cfg.MaxSessions
	l.peerAgent = welcome.Agent
	l.sessionID = sid
	l.start(cfg.PingInterval, cfg.IdleTimeout)
	return l, nil
}

// Accept reads the peer's HELLO, answers with WELCOME, and enforces AUTH when a
// token is configured. The returned link's role is the peer's role; the
// caller serves the complementary port.
func Accept(conn transport.Conn, cfg ServerConfig) (*Link, error) {
	if cfg.IdleTimeout <= 0 {
		cfg.IdleTimeout = DefaultIdleTimeout
	}
	if cfg.PingInterval <= 0 {
		cfg.PingInterval = DefaultPingInterval
	}
	agent := cfg.Agent
	if agent == "" {
		agent = protocol.Agent
	}
	if err := conn.SetReadDeadline(time.Now().Add(handshakeTimeout)); err != nil {
		return nil, err
	}
	msg, err := readControl(conn)
	if err != nil {
		return nil, err
	}
	if msg.Type != protocol.TypeHello {
		_ = conn.WriteMessage(&protocol.Message{Type: protocol.TypeError, Error: "expected HELLO"})
		return nil, fmt.Errorf("link: expected HELLO, got %s", msg.Type)
	}
	var hello protocol.Hello
	if err := msg.Decode(&hello); err != nil {
		_ = conn.WriteMessage(&protocol.Message{Type: protocol.TypeError, Error: "bad HELLO: " + err.Error()})
		return nil, err
	}
	if !protocol.CompatibleVersion(hello.Version) {
		_ = conn.WriteMessage(&protocol.Message{Type: protocol.TypeError,
			Error: fmt.Sprintf("incompatible protocol %q", hello.Version)})
		return nil, fmt.Errorf("link: incompatible protocol %q", hello.Version)
	}
	role, ok := protocol.ValidRole(hello.Role)
	if !ok {
		_ = conn.WriteMessage(&protocol.Message{Type: protocol.TypeError, Error: "unknown role " + hello.Role})
		return nil, fmt.Errorf("link: unknown role %q", hello.Role)
	}
	if role == protocol.RoleProvider && hello.NodeID == "" {
		_ = conn.WriteMessage(&protocol.Message{Type: protocol.TypeError, Error: "provider HELLO requires node_id"})
		return nil, errors.New("link: provider HELLO without node_id")
	}

	sid := protocol.NewID()
	welcome := protocol.MustJSON(protocol.TypeWelcome, protocol.Welcome{
		Version:      protocol.Version,
		Agent:        agent,
		SessionID:    sid,
		AuthRequired: cfg.Token != "",
		Role:         role,
	})
	welcome.SessionID = sid
	if err := conn.WriteMessage(welcome); err != nil {
		return nil, err
	}

	if cfg.Token != "" {
		authMsg, err := readControl(conn)
		if err != nil {
			return nil, err
		}
		if authMsg.Type != protocol.TypeAuth {
			_ = conn.WriteMessage(&protocol.Message{Type: protocol.TypeAuthFail, Error: "authentication required"})
			return nil, ErrAuth
		}
		var auth protocol.Auth
		_ = authMsg.Decode(&auth)
		if !sameToken(auth.Token, cfg.Token) {
			_ = conn.WriteMessage(&protocol.Message{Type: protocol.TypeAuthFail, Error: "invalid token"})
			return nil, fmt.Errorf("%w: invalid token", ErrAuth)
		}
		okMsg := &protocol.Message{Type: protocol.TypeAuthOK, SessionID: sid}
		if err := conn.WriteMessage(okMsg); err != nil {
			return nil, err
		}
	}
	_ = conn.SetReadDeadline(time.Time{})

	l := newLink(conn)
	l.role = role
	l.nodeID = hello.NodeID
	l.maxSessions = hello.MaxSessions
	l.peerAgent = hello.Agent
	l.sessionID = sid
	l.start(cfg.PingInterval, cfg.IdleTimeout)
	return l, nil
}

func newLink(conn transport.Conn) *Link {
	l := &Link{
		conn: conn,
		in:   make(chan string, lineBuffer),
		out:  make(chan string, lineBuffer),
		done: make(chan struct{}),
	}
	return l
}

// start launches the read loop and the heartbeat.
func (l *Link) start(ping, wait time.Duration) {
	go l.readLoop()
	go l.heartbeat(ping, wait)
}

func (l *Link) readLoop() {
	defer func() {
		l.shutdown()
		// A dead read side means no more handshake; make writes fail fast and
		// release the socket.
		_ = l.conn.Close()
	}()
	for {
		m, err := l.conn.ReadMessage()
		if err != nil {
			l.setErr(err)
			return
		}
		switch m.Type {
		case protocol.TypeUCIIn:
			line, err := m.Line()
			if err != nil {
				l.setErr(err)
				return
			}
			select {
			case l.in <- line:
			case <-l.done:
				return
			}
		case protocol.TypeUCIOut:
			line, err := m.Line()
			if err != nil {
				l.setErr(err)
				return
			}
			select {
			case l.out <- line:
			case <-l.done:
				return
			}
		case protocol.TypePing:
			_ = l.conn.WriteMessage(&protocol.Message{Type: protocol.TypePong, Payload: m.Payload})
		case protocol.TypePong:
			// Liveness is already recorded.
		case protocol.TypeClose:
			l.setErr(ErrClosed)
			return
		case protocol.TypeError:
			l.setErr(fmt.Errorf("link: peer error: %s", m.Error))
			return
		case protocol.TypeAuthFail:
			l.setErr(fmt.Errorf("%w: %s", ErrAuth, m.Error))
			return
		default:
			// Forward-compatible: ignore control messages this end does not use.
		}
	}
}

func (l *Link) shutdown() {
	// Close channels exactly once, after the read loop stops feeding them.
	l.once.Do(func() {
		close(l.in)
		close(l.out)
		close(l.done)
	})
}

// heartbeat is the liveness probe both ends run: every interval it sends a
// WebSocket ping and waits for the pong. A half-open connection — the peer's
// host asleep, its NAT mapping dropped, the cable pulled — fails here even
// though writes to the local socket buffer still succeed, and closing the
// transport is what unblocks the read loop and ends the link.
func (l *Link) heartbeat(every, wait time.Duration) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-l.done:
			return
		case <-ticker.C:
		}
		ctx, cancel := context.WithTimeout(context.Background(), wait)
		err := l.conn.Ping(ctx)
		cancel()
		if err != nil {
			l.setErr(fmt.Errorf("link: heartbeat: %w", err))
			_ = l.conn.Close()
			return
		}
	}
}

// Probe checks that the peer is still answering before a link is handed to a
// session. It is the same transport ping as the heartbeat, run on demand.
func (l *Link) Probe(wait time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	return l.conn.Ping(ctx)
}

// Send writes one UCI command line (UCI_IN) to the peer.
func (l *Link) Send(line string) error {
	select {
	case <-l.done:
		return l.Err()
	default:
	}
	if err := l.conn.WriteMessage(protocol.LineMessage(protocol.TypeUCIIn, l.sessionID, line)); err != nil {
		l.setErr(err)
		return err
	}
	return nil
}

// SendOutput writes one engine output line (UCI_OUT) to the peer.
func (l *Link) SendOutput(line string) error {
	select {
	case <-l.done:
		return l.Err()
	default:
	}
	if err := l.conn.WriteMessage(protocol.LineMessage(protocol.TypeUCIOut, l.sessionID, line)); err != nil {
		l.setErr(err)
		return err
	}
	return nil
}

// Commands streams UCI_IN lines received from the peer.
func (l *Link) Commands() <-chan string { return l.in }

// Outputs streams UCI_OUT lines received from the peer.
func (l *Link) Outputs() <-chan string { return l.out }

// Done is closed when the link ends.
func (l *Link) Done() <-chan struct{} { return l.done }

// Alive reports whether the link is still open.
func (l *Link) Alive() bool {
	select {
	case <-l.done:
		return false
	default:
		return true
	}
}

// Role is the port the dialing peer declared: consumer or provider.
func (l *Link) Role() string { return l.role }

// NodeID is the peer's stable identity (providers only).
func (l *Link) NodeID() string { return l.nodeID }

// MaxSessions is the peer's announced session limit (providers only).
func (l *Link) MaxSessions() int { return l.maxSessions }

// SessionID is the identifier the acceptor assigned in WELCOME.
func (l *Link) SessionID() string { return l.sessionID }

// PeerAgent is the peer's implementation string.
func (l *Link) PeerAgent() string { return l.peerAgent }

// Err reports why the link ended, if it has ended.
func (l *Link) Err() error {
	l.errMu.Lock()
	defer l.errMu.Unlock()
	return l.err
}

func (l *Link) setErr(err error) {
	l.errMu.Lock()
	if l.err == nil {
		l.err = err
	}
	l.errMu.Unlock()
}

// Close sends CLOSE and drops the connection.
func (l *Link) Close() error {
	if l.Alive() {
		_ = l.conn.WriteMessage(&protocol.Message{Type: protocol.TypeClose, SessionID: l.sessionID})
	}
	return l.conn.Close()
}

// Kill drops the connection without a CLOSE.
func (l *Link) Kill() {
	l.setErr(errors.New("link: killed"))
	_ = l.conn.Close()
}

// readControl reads messages until it finds a non-keepalive one.
func readControl(conn transport.Conn) (*protocol.Message, error) {
	for {
		m, err := conn.ReadMessage()
		if err != nil {
			return nil, err
		}
		switch m.Type {
		case protocol.TypePing:
			_ = conn.WriteMessage(&protocol.Message{Type: protocol.TypePong, Payload: m.Payload})
		case protocol.TypePong:
			continue
		default:
			return m, nil
		}
	}
}

// sameToken compares tokens without leaking length-independent timing.
func sameToken(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	var diff byte
	for i := 0; i < len(a); i++ {
		diff |= a[i] ^ b[i]
	}
	return diff == 0
}
