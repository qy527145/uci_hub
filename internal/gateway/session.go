package gateway

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"uci_hub/internal/protocol"
	"uci_hub/internal/session"
	"uci_hub/internal/transport"
)

const resumeBufferLimit = 4096

type outLine struct {
	seq  uint64
	line string
}

// Session is one logical uci_net session. It survives upstream disconnects
// for the configured resume window, retaining its backend and a buffer of
// already-produced output.
type Session struct {
	id       string
	gateway  *Server
	engineTy string
	hops     int
	// queued is set while this session waits for a backend, including the time
	// spent in openBackend's queue, so WELCOME can say "busy" to newcomers. It
	// is atomic because the handshake reads it without taking mu.
	queued atomic.Bool
	// probe marks a health-check handshake. Probe sessions never bind a
	// backend and never write a billing record.
	probe bool

	mu       sync.Mutex
	upstream transport.Conn
	backend  *backendSession
	tracker  *session.Tracker
	// replayPending holds the snapshot to apply to the next backend opened
	// after a backend loss, so a client command racing with failover cannot
	// bind an empty engine.
	replayPending *protocol.State
	seq           uint64
	buffer        []outLine
	closed        bool
	timer         *time.Timer
	usage         sessionUsage

	openMu sync.Mutex
}

func newSession(g *Server, id string, conn transport.Conn, engineType string, hops int, probe bool) *Session {
	now := time.Now()
	return &Session{
		id:       id,
		gateway:  g,
		engineTy: engineType,
		hops:     hops,
		probe:    probe,
		upstream: conn,
		tracker:  session.NewTracker(),
		usage:    sessionUsage{createdAt: now, lastActive: now},
	}
}

// input forwards a UCI command upstream→backend, opening a backend on demand.
func (s *Session) input(ctx context.Context, line string) error {
	s.mu.Lock()
	s.usage.input(line)
	s.mu.Unlock()
	s.tracker.Observe(line)

	if err := s.ensureBackend(ctx); err != nil {
		return err
	}
	bs := s.currentBackend()
	if bs == nil {
		return errCapacity
	}
	return bs.client.Send(line)
}

// restore opens a backend and replays a snapshot (used after RESUME_MISS).
func (s *Session) restore(ctx context.Context, state protocol.State) error {
	if err := s.ensureBackend(ctx); err != nil {
		return err
	}
	bs := s.currentBackend()
	if bs == nil {
		return errCapacity
	}
	for _, line := range session.StateLines(state) {
		if err := bs.client.Send(line); err != nil {
			return err
		}
	}
	s.tracker.Restore(state)
	return nil
}

// ensureBackend binds a backend to this session, once. If a previous backend
// was lost, the pending snapshot is replayed before the session is marked
// ready.
func (s *Session) ensureBackend(ctx context.Context) error {
	s.openMu.Lock()
	defer s.openMu.Unlock()

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errSessionClosed
	}
	if s.backend != nil {
		s.mu.Unlock()
		return nil
	}
	var state *protocol.State
	if s.replayPending != nil {
		cp := *s.replayPending
		state = &cp
	}
	s.mu.Unlock()

	bs, err := s.gateway.openBackend(ctx, s.engineTy, s.hops, s.queued.Store)
	if err != nil {
		return err
	}
	if state != nil {
		for _, line := range session.StateLines(*state) {
			if err := bs.client.Send(line); err != nil {
				bs.Close()
				return err
			}
		}
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		bs.Close()
		return errSessionClosed
	}
	s.backend = bs
	s.replayPending = nil
	s.mu.Unlock()

	s.gateway.register(s)
	go s.pump(bs)
	return nil
}

// waitingOnBackend reports whether this session is still looking for compute:
// accepted but not yet bound, or lost its backend and is restoring.
func (s *Session) waitingOnBackend() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.probe && !s.closed && (s.backend == nil || s.queued.Load())
}

func (s *Session) currentBackend() *backendSession {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.backend
}

// pump streams one backend's output into the session. When the backend dies
// mid-session the Gateway transparently replays the snapshot on a new one.
func (s *Session) pump(bs *backendSession) {
	for line := range bs.client.Lines() {
		s.emit(line)
	}
	s.backendLost(bs)
}

func (s *Session) backendLost(bs *backendSession) {
	s.mu.Lock()
	if s.closed || s.backend != bs {
		s.mu.Unlock()
		return
	}
	s.backend = nil
	state := s.tracker.Snapshot()
	s.replayPending = &state
	s.mu.Unlock()

	bs.Close()
	s.gateway.log.Warn("gateway: backend lost; restoring session", "session", s.id)

	for attempt := 0; attempt < 4; attempt++ {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt) * 200 * time.Millisecond)
		}
		s.mu.Lock()
		closed := s.closed
		s.mu.Unlock()
		if closed {
			return
		}
		if err := s.ensureBackend(context.Background()); err == nil {
			s.emit("info string uci_hub: backend restored")
			return
		}
	}
	s.emit("info string uci_hub: backend unavailable")
}

// emit assigns the next sequence number, buffers the line, and writes it to
// the currently attached upstream connection. This is the only place seq is
// incremented.
func (s *Session) emit(line string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.seq++
	seq := s.seq
	s.buffer = append(s.buffer, outLine{seq: seq, line: line})
	if len(s.buffer) > resumeBufferLimit {
		s.buffer = s.buffer[len(s.buffer)-resumeBufferLimit:]
	}
	s.usage.output(line)
	if s.upstream != nil {
		_ = s.upstream.WriteMessage(protocol.LineMessage(protocol.TypeUCIOut, s.id, seq, line))
	}
}

func (s *Session) lastSeq() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.seq
}

// attach re-binds a new upstream connection to this session and replays any
// output the client has not acknowledged. It reports false when the session
// can no longer be resumed coherently.
func (s *Session) attach(conn transport.Conn, lastSeq uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.backend == nil {
		return false
	}
	if len(s.buffer) > 0 && lastSeq+1 < s.buffer[0].seq {
		// The client fell behind the retained window; force a state replay.
		return false
	}
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	old := s.upstream
	s.upstream = conn

	ok := protocol.MustJSON(protocol.TypeResumeOK, protocol.ResumeOK{LastSeq: s.seq})
	ok.SessionID = s.id
	if err := conn.WriteMessage(ok); err != nil {
		s.upstream = old
		return false
	}
	for _, o := range s.buffer {
		if o.seq > lastSeq {
			if err := conn.WriteMessage(protocol.LineMessage(protocol.TypeUCIOut, s.id, o.seq, o.line)); err != nil {
				s.upstream = old
				return false
			}
		}
	}
	if old != nil && old != conn {
		_ = old.Close()
	}
	return true
}

// detach records that the upstream connection went away and starts the
// retention timer. If there is no backend to retain, the session is dropped.
func (s *Session) detach(conn transport.Conn) {
	s.mu.Lock()
	if s.upstream != conn {
		s.mu.Unlock()
		return
	}
	s.upstream = nil
	if s.closed || s.backend == nil {
		s.mu.Unlock()
		s.close("client disconnected")
		return
	}
	window := time.Duration(s.gateway.cfg.Policy.ResumeWindow) * time.Second
	s.timer = time.AfterFunc(window, func() {
		s.close("resume window elapsed")
	})
	s.gateway.log.Debug("gateway: session retained", "session", s.id, "window", window)
	s.mu.Unlock()
}

// abandon drops a provisional session when a RESUME replaces it. The
// provisional session shares its connection with the resumed session, so the
// connection must be left alone.
func (s *Session) abandon() {
	s.mu.Lock()
	s.upstream = nil
	s.mu.Unlock()
	s.close("replaced by resume")
}

// close tears down the session, its backend and its upstream connection.
func (s *Session) close(reason string) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	bs := s.backend
	s.backend = nil
	up := s.upstream
	s.upstream = nil
	usage := s.usage.report(s.id, s.engineTy, time.Now())
	s.mu.Unlock()

	if bs != nil {
		bs.Close()
	}
	if up != nil {
		_ = up.Close()
	}
	s.gateway.remove(s)
	if !s.probe {
		s.gateway.billing.record(usage)
	}
	s.gateway.log.Debug("gateway: session closed", "session", s.id, "reason", reason)
}
