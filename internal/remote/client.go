// Package remote is the uci_net client used by the Shell (and by a Gateway
// when it dials a downstream Node or Gateway). It performs the HELLO/WELCOME
// handshake, optional AUTH, keepalive, resume and replay.
package remote

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"uci_hub/internal/protocol"
	"uci_hub/internal/transport"
)

// Config controls a client connection.
type Config struct {
	Client       string // "shell" / "gateway" / "probe"
	Role         string // "" / "consumer" (default) / "provider"
	NodeID       string // required when Role is "provider"
	Capacity     int    // provider's total concurrent-session capacity
	Token        string
	EngineType   string
	Hops         int // gateways already traversed before this hop
	PingInterval time.Duration
	IdleTimeout  time.Duration
	DialTimeout  time.Duration
}

// ErrClosed is returned when the connection is already closed.
var ErrClosed = errors.New("remote: connection closed")

// ErrAuth is returned when the server rejects the token.
var ErrAuth = errors.New("remote: authentication failed")

// Client is one uci_net session over a transport connection.
type Client struct {
	conn transport.Conn
	cfg  Config

	// Advertised by WELCOME; used by Gateway health probes.
	engineType string
	capacity   int
	full       int

	sessionMu sync.Mutex
	sessionID string

	lines chan string
	acks  chan *protocol.Message
	done  chan struct{}

	closeOnce sync.Once
	errMu     sync.Mutex
	err       error

	lastSeq  atomic.Uint64
	lastRecv atomic.Int64 // unix nanos
	// awaitingFirst is true until the backend sends its first line on this
	// link; handlers clear it.
	awaitingFirst atomic.Bool
}

// Dial connects to addr and completes the handshake.
func Dial(ctx context.Context, t transport.Transport, addr string, cfg Config) (*Client, error) {
	if cfg.PingInterval <= 0 {
		cfg.PingInterval = 20 * time.Second
	}
	if cfg.IdleTimeout <= 0 {
		cfg.IdleTimeout = 3 * cfg.PingInterval
	}
	if cfg.DialTimeout <= 0 {
		cfg.DialTimeout = 15 * time.Second
	}

	dctx, cancel := context.WithTimeout(ctx, cfg.DialTimeout)
	defer cancel()
	conn, err := t.Dial(dctx, addr)
	if err != nil {
		return nil, err
	}

	// Handshake is synchronous and deadline-bounded.
	if err := conn.SetReadDeadline(time.Now().Add(60 * time.Second)); err != nil {
		conn.Close()
		return nil, err
	}
	hello := protocol.MustJSON(protocol.TypeHello, protocol.Hello{
		Version:    protocol.Version,
		Client:     cfg.Client,
		Role:       cfg.Role,
		NodeID:     cfg.NodeID,
		EngineType: cfg.EngineType,
		Capacity:   cfg.Capacity,
		Hops:       cfg.Hops,
	})
	if err := conn.WriteMessage(hello); err != nil {
		conn.Close()
		return nil, err
	}
	first, err := readHandshake(conn)
	if err != nil {
		conn.Close()
		return nil, err
	}
	if first.Type == protocol.TypeError {
		conn.Close()
		return nil, fmt.Errorf("remote: server rejected hello: %s", first.Error)
	}
	if first.Type != protocol.TypeWelcome {
		conn.Close()
		return nil, fmt.Errorf("remote: expected WELCOME, got %s", first.Type)
	}
	var welcome protocol.Welcome
	if err := first.Decode(&welcome); err != nil {
		conn.Close()
		return nil, err
	}
	if !protocol.CompatibleVersion(welcome.Version) {
		conn.Close()
		return nil, fmt.Errorf("remote: incompatible protocol %q (want %q)", welcome.Version, protocol.Version)
	}
	sid := welcome.SessionID
	if sid == "" {
		sid = first.SessionID
	}
	if welcome.AuthRequired && cfg.Token == "" {
		conn.Close()
		return nil, fmt.Errorf("%w: server requires a token", ErrAuth)
	}

	if cfg.Token != "" {
		auth := protocol.MustJSON(protocol.TypeAuth, protocol.Auth{Token: cfg.Token})
		auth.SessionID = sid
		if err := conn.WriteMessage(auth); err != nil {
			conn.Close()
			return nil, err
		}
		resp, err := readHandshake(conn)
		if err != nil {
			conn.Close()
			return nil, err
		}
		if resp.Type == protocol.TypeAuthFail {
			conn.Close()
			return nil, fmt.Errorf("%w: %s", ErrAuth, resp.Error)
		}
		if resp.Type != protocol.TypeAuthOK {
			conn.Close()
			return nil, fmt.Errorf("remote: expected AUTH_OK, got %s", resp.Type)
		}
	}
	_ = conn.SetReadDeadline(time.Time{})

	c := &Client{
		conn:       conn,
		cfg:        cfg,
		engineType: welcome.EngineType,
		capacity:   welcome.Capacity,
		full:       welcome.Full,
		sessionID:  sid,
		lines:      make(chan string, 1024),
		acks:       make(chan *protocol.Message, 4),
		done:       make(chan struct{}),
	}
	c.lastRecv.Store(time.Now().UnixNano())
	c.awaitingFirst.Store(true)
	go c.readLoop()
	go c.keepalive()
	return c, nil
}

// readHandshake reads messages until it finds a non-keepalive one.
func readHandshake(conn transport.Conn) (*protocol.Message, error) {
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

func (c *Client) readLoop() {
	defer close(c.lines)
	defer close(c.done)
	for {
		m, err := c.conn.ReadMessage()
		if err != nil {
			c.setErr(err)
			return
		}
		c.lastRecv.Store(time.Now().UnixNano())
		switch m.Type {
		case protocol.TypeUCIOut:
			c.awaitingFirst.Store(false)
			line, err := m.Line()
			if err != nil {
				c.setErr(err)
				return
			}
			c.bumpSeq(m.Seq)
			select {
			case c.lines <- line:
			case <-c.done:
				return
			}
		case protocol.TypePing:
			_ = c.conn.WriteMessage(&protocol.Message{Type: protocol.TypePong, Payload: m.Payload, SessionID: c.SessionID()})
		case protocol.TypePong:
			// liveness already recorded
		case protocol.TypeResumeOK, protocol.TypeResumeMiss:
			select {
			case c.acks <- m:
			default:
			}
		case protocol.TypeAuthFail:
			c.setErr(fmt.Errorf("%w: %s", ErrAuth, m.Error))
			return
		case protocol.TypeError:
			c.awaitingFirst.Store(false)
			c.setErr(fmt.Errorf("remote: server error: %s", m.Error))
			return
		case protocol.TypeClose:
			c.setErr(ErrClosed)
			return
		default:
			// Unknown/irrelevant server message; ignore for forward compatibility.
		}
	}
}

func (c *Client) keepalive() {
	half := c.cfg.PingInterval / 2
	if half < 50*time.Millisecond {
		half = 50 * time.Millisecond
	}
	ticker := time.NewTicker(half)
	defer ticker.Stop()
	var lastPing time.Time
	for {
		select {
		case <-c.done:
			return
		case <-ticker.C:
			last := time.Unix(0, c.lastRecv.Load())
			if time.Since(last) > c.cfg.IdleTimeout {
				c.setErr(errors.New("remote: idle timeout"))
				_ = c.conn.Close()
				return
			}
			if time.Since(lastPing) >= c.cfg.PingInterval {
				lastPing = time.Now()
				_ = c.conn.WriteMessage(&protocol.Message{
					Type:      protocol.TypePing,
					SessionID: c.SessionID(),
					Payload:   []byte(fmt.Sprintf("%d", time.Now().UnixNano())),
				})
			}
		}
	}
}

func (c *Client) setErr(err error) {
	c.errMu.Lock()
	if c.err == nil {
		c.err = err
	}
	c.errMu.Unlock()
}

func (c *Client) bumpSeq(seq uint64) {
	for {
		old := c.lastSeq.Load()
		if seq <= old {
			return
		}
		if c.lastSeq.CompareAndSwap(old, seq) {
			return
		}
	}
}

// Send writes one UCI command line to the server.
func (c *Client) Send(line string) error {
	select {
	case <-c.done:
		return c.Err()
	default:
	}
	m := protocol.LineMessage(protocol.TypeUCIIn, c.SessionID(), 0, line)
	if err := c.conn.WriteMessage(m); err != nil {
		c.setErr(err)
		return err
	}
	return nil
}

// Lines streams engine output lines.
func (c *Client) Lines() <-chan string { return c.lines }

// Done is closed when the connection ends.
func (c *Client) Done() <-chan struct{} { return c.done }

// Err reports why the connection ended, if it has ended.
func (c *Client) Err() error {
	c.errMu.Lock()
	defer c.errMu.Unlock()
	return c.err
}

// SessionID returns the session identifier assigned by WELCOME (or the one
// carried by a successful RESUME).
func (c *Client) SessionID() string {
	c.sessionMu.Lock()
	defer c.sessionMu.Unlock()
	return c.sessionID
}

// EngineType returns the engine type advertised in WELCOME.
func (c *Client) EngineType() string { return c.engineType }

// Capacity returns the concurrent-session capacity advertised in WELCOME
// (0 = unlimited or unknown).
func (c *Client) Capacity() int { return c.capacity }

// Full reports how many of the advertised seats were waiting when this link
// was accepted.
func (c *Client) Full() int { return c.full }

// Waiting reports whether this link has not heard from the backend yet: its
// first reply is still owed.
func (c *Client) Waiting() bool { return c.awaitingFirst.Load() }

func (c *Client) setSessionID(id string) {
	if id == "" {
		return
	}
	c.sessionMu.Lock()
	c.sessionID = id
	c.sessionMu.Unlock()
}

// LastSeq returns the highest UCI_OUT sequence number received.
func (c *Client) LastSeq() uint64 { return c.lastSeq.Load() }

// Resume asks the server to re-attach this connection to the given session.
// It reports whether the backend is still retained.
func (c *Client) Resume(sessionID string, lastSeq uint64) (bool, error) {
	if sessionID == "" {
		sessionID = c.SessionID()
	}
	m := protocol.MustJSON(protocol.TypeResume, protocol.Resume{LastSeq: lastSeq})
	m.SessionID = sessionID
	if err := c.conn.WriteMessage(m); err != nil {
		c.setErr(err)
		return false, err
	}
	select {
	case ack := <-c.acks:
		if ack.Type == protocol.TypeResumeOK {
			c.setSessionID(ack.SessionID)
			return true, nil
		}
		var miss protocol.ResumeMiss
		_ = ack.Decode(&miss)
		return false, nil
	case <-time.After(15 * time.Second):
		return false, errors.New("remote: resume timed out")
	case <-c.done:
		return false, c.Err()
	}
}

// Replay sends a state snapshot to the server so it can restore the session
// on a fresh backend.
func (c *Client) Replay(state protocol.State) error {
	m := protocol.MustJSON(protocol.TypeReplay, protocol.Replay{State: state})
	m.SessionID = c.SessionID()
	if err := c.conn.WriteMessage(m); err != nil {
		c.setErr(err)
		return err
	}
	select {
	case ack := <-c.acks:
		if ack.Type != protocol.TypeResumeOK {
			var miss protocol.ResumeMiss
			_ = ack.Decode(&miss)
			return fmt.Errorf("remote: replay rejected: %s", miss.Reason)
		}
		c.setSessionID(ack.SessionID)
		return nil
	case <-time.After(15 * time.Second):
		return errors.New("remote: replay timed out")
	case <-c.done:
		return c.Err()
	}
}

// Close gracefully closes the session.
func (c *Client) Close() error {
	c.closeOnce.Do(func() {
		_ = c.conn.WriteMessage(&protocol.Message{Type: protocol.TypeClose, SessionID: c.SessionID()})
		_ = c.conn.Close()
		select {
		case <-c.done:
		case <-time.After(time.Second):
		}
	})
	return nil
}

// Kill drops the connection without a CLOSE. Use it to simulate a network
// loss (the server keeps the session in its resume window).
func (c *Client) Kill() {
	c.closeOnce.Do(func() {
		c.setErr(errors.New("remote: killed"))
		_ = c.conn.Close()
	})
}
