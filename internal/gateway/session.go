package gateway

import (
	"sync"
	"time"

	"uci_hub/internal/link"
	"uci_hub/internal/uci"
)

// session is one consumer connection: a client shell, in practice. It binds one
// backend lazily and relays lines between the link and that backend.
type session struct {
	id  string
	srv *Server
	l   *link.Link

	bindMu sync.Mutex

	mu         sync.Mutex
	backend    *backend
	commands   int
	goCount    int
	lastActive time.Time
	notified   bool
	closed     bool

	closeOnce sync.Once
}

func newSession(srv *Server, l *link.Link) *session {
	return &session{
		id:         l.SessionID(),
		srv:        srv,
		l:          l,
		lastActive: time.Now(),
	}
}

// serveConsumer runs one consumer session until the link ends.
func (g *Server) serveConsumer(l *link.Link) {
	s := newSession(g, l)
	g.register(s)
	g.log.Debug("gateway: consumer attached", "session", s.id, "peer", l.PeerAgent())

	// Bind now rather than on the first command: spawning an engine means
	// loading NNUE, allocating Hash and sizing threads, and doing that lazily
	// puts the whole cost on the client's first `go`.
	go func() { _, _ = s.ensure() }()

	defer s.close()
	for {
		select {
		case <-g.closeCh:
			return
		case <-l.Done():
			return
		case line, ok := <-l.Commands():
			if !ok {
				return
			}
			s.input(line)
			if isQuit(line) {
				return
			}
		}
	}
}

// input forwards one UCI command to the bound backend, binding on demand.
func (s *session) input(line string) {
	s.mu.Lock()
	s.commands++
	s.lastActive = time.Now()
	if uci.Classify(line) == uci.Go {
		s.goCount++
	}
	s.mu.Unlock()

	b, err := s.ensure()
	if err != nil {
		s.notify("info string uci_hub: " + err.Error())
		return
	}
	if err := b.Send(line); err != nil {
		s.notify("info string uci_hub: compute lost")
		s.close()
	}
}

// ensure binds a backend for this session once and starts pumping its output.
func (s *session) ensure() (*backend, error) {
	s.bindMu.Lock()
	defer s.bindMu.Unlock()

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, errSessionClosed
	}
	if s.backend != nil {
		b := s.backend
		s.mu.Unlock()
		return b, nil
	}
	s.mu.Unlock()

	b, err := s.srv.bind(s.id)
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		b.Close()
		return nil, errSessionClosed
	}
	s.backend = b
	s.notified = false
	s.mu.Unlock()

	go s.pump(b)
	return b, nil
}

// pump streams one backend's output to the client. There is no replay: when the
// backend disappears the session ends, and the client shell reconnects.
func (s *session) pump(b *backend) {
	for line := range b.Lines() {
		s.emit(line)
	}
	s.lost(b)
}

func (s *session) lost(b *backend) {
	s.mu.Lock()
	if s.closed || s.backend != b {
		s.mu.Unlock()
		return
	}
	s.backend = nil
	s.mu.Unlock()

	b.Close()
	_ = s.l.SendOutput("info string uci_hub: compute lost, reconnect to continue")
	s.close()
}

// emit writes one engine output line to the client and records usage.
func (s *session) emit(line string) {
	s.mu.Lock()
	s.lastActive = time.Now()
	s.mu.Unlock()
	_ = s.l.SendOutput(line)
}

// notify sends one informational line, at most once per unbound period.
func (s *session) notify(line string) {
	s.mu.Lock()
	already := s.notified
	s.notified = true
	s.mu.Unlock()
	if !already {
		_ = s.l.SendOutput(line)
	}
}

func (s *session) close() {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		b := s.backend
		s.backend = nil
		s.mu.Unlock()

		if b != nil {
			b.Close()
		}
		_ = s.l.Close()
		s.srv.remove(s)
		s.srv.log.Debug("gateway: consumer detached", "session", s.id)
	})
}
