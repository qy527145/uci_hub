// Package shell implements the UCI-facing shell: UCI on stdio upward, uci_net
// as a client downward. To a chess GUI it is an ordinary engine binary.
package shell

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"uci_hub/internal/protocol"
	"uci_hub/internal/remote"
	"uci_hub/internal/session"
	"uci_hub/internal/transport"
)

// selectTransport picks the transport by address scheme: ws:// or wss:// use
// the WebSocket transport, anything else uses raw TCP.
func selectTransport(addr string) transport.Transport {
	if strings.HasPrefix(addr, "ws://") || strings.HasPrefix(addr, "wss://") {
		return transport.WS{}
	}
	return transport.TCP{}
}

// Config describes a Shell.
type Config struct {
	Addr            string
	Token           string
	ReconnectWindow time.Duration
	PingInterval    time.Duration
	IdleTimeout     time.Duration
}

// DefaultConfig returns Shell defaults.
func DefaultConfig() Config {
	return Config{
		ReconnectWindow: 60 * time.Second,
		PingInterval:    20 * time.Second,
		IdleTimeout:     60 * time.Second,
	}
}

// Validate checks the config.
func (c *Config) Validate() error {
	if c.Addr == "" {
		return errors.New("shell: addr is required")
	}
	if c.ReconnectWindow <= 0 {
		c.ReconnectWindow = 60 * time.Second
	}
	if c.PingInterval <= 0 {
		c.PingInterval = 20 * time.Second
	}
	if c.IdleTimeout <= 0 {
		c.IdleTimeout = 60 * time.Second
	}
	return nil
}

const maxPending = 4096

// runner coordinates stdin, the reconnecting network client, and stdout.
type runner struct {
	cfg     Config
	out     *lockedWriter
	errOut  io.Writer
	tracker *session.Tracker

	mu         sync.Mutex
	client     *remote.Client
	sessionID  string
	lastSeq    uint64
	hadSession bool
	fallbackOn bool
	startedAt  time.Time
	pending    []string
	lostAt     time.Time
	warned     bool

	done         chan struct{}
	firstAttempt chan struct{}
	firstOnce    sync.Once
	stopOnce     sync.Once
}

type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (o *lockedWriter) line(s string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	_, _ = io.WriteString(o.w, s+"\n")
}

// Run runs the Shell until stdin closes, the user sends quit, or ctx ends.
func Run(ctx context.Context, cfg Config, stdin io.Reader, stdout, stderr io.Writer) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	r := &runner{
		cfg:          cfg,
		out:          &lockedWriter{w: stdout},
		errOut:       stderr,
		tracker:      session.NewTracker(),
		done:         make(chan struct{}),
		firstAttempt: make(chan struct{}),
		startedAt:    time.Now(),
	}

	go r.connectLoop(ctx)
	fmt.Fprintf(stderr, "uci_hub: shell %s -> %s\n", protocol.Agent, cfg.Addr)

	// Give the first connection attempt a short head start so a piped or
	// queued handshake reaches a live engine instead of the local fallback.
	select {
	case <-r.firstAttempt:
	case <-time.After(r.grace()):
	case <-ctx.Done():
		r.stop()
		return ctx.Err()
	}

	lines := make(chan string)
	readErr := make(chan error, 1)
	go func() {
		scanner := bufio.NewScanner(stdin)
		scanner.Buffer(make([]byte, 64<<10), 4<<20)
		for scanner.Scan() {
			select {
			case lines <- scanner.Text():
			case <-r.done:
				return
			case <-ctx.Done():
				return
			}
		}
		readErr <- scanner.Err()
		close(lines)
	}()

	for {
		select {
		case <-ctx.Done():
			r.stop()
			return ctx.Err()
		case line, ok := <-lines:
			if !ok {
				r.stop()
				return <-readErr
			}
			if r.handleLine(strings.TrimRight(line, "\r")) {
				r.stop()
				return nil
			}
		}
	}
}

func (r *runner) stop() {
	r.stopOnce.Do(func() {
		close(r.done)
		r.mu.Lock()
		c := r.client
		r.client = nil
		r.mu.Unlock()
		if c != nil {
			_ = c.Close()
		}
	})
}

// handleLine processes one stdin line. It returns true when the shell should
// exit (quit).
func (r *runner) handleLine(line string) bool {
	if strings.TrimSpace(line) == "" {
		return false
	}
	if strings.TrimSpace(line) == "quit" {
		return true
	}

	r.mu.Lock()
	c := r.client
	r.mu.Unlock()

	if c != nil {
		if err := c.Send(line); err == nil {
			r.tracker.Observe(line)
			return false
		}
		// The connection died between the health check and the write.
		r.drop(c)
	}

	if r.canFallback() && r.localFallback(line) {
		return false
	}
	r.buffer(line)
	return false
}

// canFallback reports whether local answers are allowed: yes once a session
// was established and lost, or once the initial connect grace period expired.
// Before that, handshake lines are buffered so the real engine's identity and
// option list are passed through untouched.
func (r *runner) canFallback() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.hadSession || r.fallbackOn
}

// activateFallback flips on local answers after the initial grace period and
// answers any handshake lines already queued.
func (r *runner) activateFallback() {
	r.mu.Lock()
	if r.hadSession || r.fallbackOn {
		r.mu.Unlock()
		return
	}
	r.fallbackOn = true
	pending := r.pending
	r.pending = nil
	r.mu.Unlock()

	remain := pending[:0]
	for _, line := range pending {
		if !r.localFallback(line) {
			remain = append(remain, line)
		}
	}

	r.mu.Lock()
	r.pending = append(append([]string{}, remain...), r.pending...)
	r.mu.Unlock()
}

// localFallback answers a handful of handshake commands while disconnected so
// the GUI does not hang. It reports whether it handled the line.
func (r *runner) localFallback(line string) bool {
	switch strings.TrimSpace(line) {
	case "uci":
		r.out.line("id name uci_hub shell")
		r.out.line("id author uci_hub")
		r.out.line("uciok")
		return true
	case "isready":
		r.out.line("readyok")
		return true
	case "stop", "ponderhit":
		return true
	}
	return false
}

func (r *runner) buffer(line string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.pending) >= maxPending {
		// Drop the oldest queued command rather than growing without bound.
		r.pending = r.pending[1:]
	}
	r.pending = append(r.pending, line)
}

func (r *runner) drop(c *remote.Client) {
	r.mu.Lock()
	if r.client == c {
		r.client = nil
		r.lostAt = time.Now()
	}
	r.mu.Unlock()
	c.Kill()
}

// install attaches a freshly connected client and flushes buffered commands.
func (r *runner) install(c *remote.Client) {
	r.mu.Lock()
	r.client = c
	r.sessionID = c.SessionID()
	r.hadSession = true
	r.lostAt = time.Time{}
	pending := r.pending
	r.pending = nil
	r.mu.Unlock()

	for i, line := range pending {
		if err := c.Send(line); err != nil {
			r.mu.Lock()
			r.pending = append(append([]string{}, pending[i:]...), r.pending...)
			r.mu.Unlock()
			return
		}
		r.tracker.Observe(line)
	}
}

func (r *runner) connectLoop(ctx context.Context) {
	delay := 300 * time.Millisecond
	for {
		select {
		case <-ctx.Done():
			return
		case <-r.done:
			return
		default:
		}

		c, err := r.connectOnce(ctx)
		if err != nil {
			r.signalFirstAttempt()
			if time.Since(r.startedAt) >= r.grace() {
				r.activateFallback()
			}
			r.noteFailure()
			select {
			case <-ctx.Done():
				return
			case <-r.done:
				return
			case <-time.After(delay):
			}
			if delay < 5*time.Second {
				delay *= 2
				if delay > 5*time.Second {
					delay = 5 * time.Second
				}
			}
			continue
		}
		delay = 300 * time.Millisecond
		r.install(c)
		r.signalFirstAttempt()
		go r.pump(c)
		select {
		case <-ctx.Done():
			_ = c.Close()
			return
		case <-r.done:
			_ = c.Close()
			return
		case <-c.Done():
		}
		r.drop(c)
	}
}

func (r *runner) connectOnce(ctx context.Context) (*remote.Client, error) {
	trans := selectTransport(r.cfg.Addr)
	client, err := remote.Dial(ctx, trans, r.cfg.Addr, remote.Config{
		Client:       "shell",
		Token:        r.cfg.Token,
		PingInterval: r.cfg.PingInterval,
		IdleTimeout:  r.cfg.IdleTimeout,
	})
	if err != nil {
		return nil, err
	}

	r.mu.Lock()
	hadSession := r.hadSession
	sessionID := r.sessionID
	lastSeq := r.lastSeq
	r.mu.Unlock()
	if !hadSession {
		return client, nil
	}

	resumed, err := client.Resume(sessionID, lastSeq)
	if err != nil {
		_ = client.Close()
		return nil, err
	}
	if resumed {
		r.mu.Lock()
		r.sessionID = client.SessionID()
		r.mu.Unlock()
		r.out.line("info string uci_hub: session resumed")
		return client, nil
	}

	r.out.line("info string uci_hub: session expired, replaying state")
	state := r.tracker.Snapshot()
	if !state.Empty() {
		if err := client.Replay(state); err != nil {
			_ = client.Close()
			return nil, err
		}
	}
	r.mu.Lock()
	r.lastSeq = 0
	r.mu.Unlock()
	return client, nil
}

func (r *runner) pump(c *remote.Client) {
	for line := range c.Lines() {
		r.out.line(line)
		if seq := c.LastSeq(); seq > 0 {
			r.mu.Lock()
			if seq > r.lastSeq {
				r.lastSeq = seq
			}
			r.mu.Unlock()
		}
	}
}

func (r *runner) signalFirstAttempt() {
	r.firstOnce.Do(func() { close(r.firstAttempt) })
}

// grace bounds how long the shell waits for its first connection before
// answering handshake commands locally.
func (r *runner) grace() time.Duration {
	g := time.Second
	if r.cfg.ReconnectWindow > 0 && r.cfg.ReconnectWindow < g {
		g = r.cfg.ReconnectWindow
	}
	return g
}

func (r *runner) noteFailure() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.warned || r.lostAt.IsZero() {
		return
	}
	if time.Since(r.lostAt) > r.cfg.ReconnectWindow {
		r.warned = true
		r.out.line(fmt.Sprintf("info string uci_hub: reconnect window %s elapsed, retrying", r.cfg.ReconnectWindow))
	}
}
