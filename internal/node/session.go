package node

import (
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"uci_hub/internal/engine"
	"uci_hub/internal/protocol"
	ucisession "uci_hub/internal/session"
	"uci_hub/internal/transport"
	"uci_hub/internal/uci"
)

// session is one engine process attached to one uci_net connection.
type session struct {
	cfg   Config
	conn  transport.Conn
	id    string
	log   *slog.Logger
	track *ucisession.Tracker

	mu  sync.Mutex
	eng *engine.Engine

	outMu sync.Mutex
	seq   uint64

	closed atomic.Bool
}

func newSession(cfg Config, conn transport.Conn, id string, log *slog.Logger) (*session, error) {
	s := &session{
		cfg:   cfg,
		conn:  conn,
		id:    id,
		log:   log,
		track: ucisession.NewTracker(),
	}
	if err := s.startEngine(); err != nil {
		return nil, err
	}
	return s, nil
}

// startEngine launches a fresh engine, applies configured options, and waits
// for readyok before declaring it usable.
func (s *session) startEngine() error {
	eng, err := engine.Start(engine.Config{
		Path:   s.cfg.EnginePath,
		Args:   s.cfg.EngineArgs,
		Env:    s.cfg.EngineEnv,
		Stderr: stderrWriter{s.log},
	})
	if err != nil {
		return err
	}
	for _, line := range uci.SetOptionLines(s.cfg.Options) {
		if err := eng.Send(line); err != nil {
			_ = eng.Close()
			return err
		}
	}
	if err := probeReady(eng, s.cfg.ReadyTimeout); err != nil {
		_ = eng.Close()
		return err
	}
	s.mu.Lock()
	s.eng = eng
	s.mu.Unlock()
	return nil
}

func probeReady(eng *engine.Engine, timeout time.Duration) error {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	if err := eng.Send("isready"); err != nil {
		return err
	}
	for {
		select {
		case line, ok := <-eng.Lines():
			if !ok {
				return fmt.Errorf("engine exited before ready")
			}
			if uci.IsReadyOK(line) {
				return nil
			}
			// Engines should not speak before the client asks for uci; log
			// anything stray and keep waiting.
		case <-timer.C:
			return fmt.Errorf("engine did not answer isready within %s", timeout)
		}
	}
}

func (s *session) currentEngine() *engine.Engine {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.eng
}

// Input forwards one UCI command, updating the session snapshot.
func (s *session) Input(line string) error {
	s.track.Observe(line)
	eng := s.currentEngine()
	if eng == nil {
		return fmt.Errorf("no engine")
	}
	return eng.Send(line)
}

// Replay restores a state snapshot onto the current engine.
func (s *session) Replay(state protocol.State) error {
	s.track.Restore(state)
	eng := s.currentEngine()
	if eng == nil {
		return fmt.Errorf("no engine")
	}
	for _, line := range ucisession.StateLines(state) {
		if err := eng.Send(line); err != nil {
			return err
		}
	}
	return nil
}

// pump streams engine output to the client and restarts the engine if it
// exits unexpectedly, replaying the tracked state.
func (s *session) pump() {
	eng := s.currentEngine()
	if eng == nil {
		return
	}
	for line := range eng.Lines() {
		s.sendOut(line)
	}
	if s.closed.Load() {
		return
	}
	s.log.Warn("node: engine exited; restarting", "session", s.id)

	for attempt := 0; attempt < 3; attempt++ {
		time.Sleep(time.Duration(attempt+1) * 200 * time.Millisecond)
		if s.closed.Load() {
			return
		}
		if err := s.startEngine(); err != nil {
			s.log.Error("node: engine restart failed", "session", s.id, "err", err)
			continue
		}
		s.sendOut("info string uci_hub: engine restarted")
		for _, line := range s.track.Lines() {
			if eng := s.currentEngine(); eng != nil {
				_ = eng.Send(line)
			}
		}
		go s.pump()
		return
	}
	s.sendOut("info string uci_hub: engine unavailable")
}

func (s *session) sendOut(line string) {
	s.outMu.Lock()
	defer s.outMu.Unlock()
	if s.closed.Load() {
		return
	}
	s.seq++
	m := protocol.LineMessage(protocol.TypeUCIOut, s.id, s.seq, line)
	if err := s.conn.WriteMessage(m); err != nil {
		s.log.Debug("node: write failed", "session", s.id, "err", err)
		s.closed.Store(true)
		_ = s.conn.Close()
	}
}

// LastSeq returns the last emitted output sequence number.
func (s *session) LastSeq() uint64 {
	s.outMu.Lock()
	defer s.outMu.Unlock()
	return s.seq
}

// Close stops the engine.
func (s *session) Close() {
	if s.closed.Swap(true) {
		return
	}
	s.mu.Lock()
	eng := s.eng
	s.eng = nil
	s.mu.Unlock()
	if eng != nil {
		_ = eng.Close()
	}
}

// stderrWriter routes engine stderr into the node log at debug level.
type stderrWriter struct{ log *slog.Logger }

func (w stderrWriter) Write(p []byte) (int, error) {
	for _, line := range strings.Split(strings.TrimRight(string(p), "\n"), "\n") {
		if line != "" {
			w.log.Debug("engine stderr", "line", line)
		}
	}
	return len(p), nil
}
