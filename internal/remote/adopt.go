package remote

import (
	"errors"
	"sync"

	"uci_hub/internal/protocol"
	"uci_hub/internal/transport"
)

// Endpoint is the consumer half of a connection that was established the
// other way round: a compute Gateway dialed its hub and declared Role
// "provider", so the hub never performs a handshake on this link. It just
// starts using it.
//
// Endpoint deliberately has none of Client's machinery — no handshake, no
// RESUME, no sequence accounting, no idle timeout. A provider link is a
// one-shot session slot: when it dies the hub replays the state snapshot on a
// fresh slot, which is the same recovery path it already uses when a backend
// disappears.
type Endpoint struct {
	conn transport.Conn

	lines chan string
	done  chan struct{}
	once  sync.Once

	errMu sync.Mutex
	err   error
}

// Adopt wraps an already negotiated connection in consumer semantics: Send
// writes UCI_IN, Lines yields UCI_OUT. It is safe to call before the link is
// handed to a session; output produced early is buffered.
func Adopt(conn transport.Conn) *Endpoint {
	e := &Endpoint{
		conn:  conn,
		lines: make(chan string, 1024),
		done:  make(chan struct{}),
	}
	go e.readLoop()
	return e
}

func (e *Endpoint) readLoop() {
	defer close(e.lines)
	defer close(e.done)
	for {
		m, err := e.conn.ReadMessage()
		if err != nil {
			e.setErr(err)
			return
		}
		switch m.Type {
		case protocol.TypeUCIOut:
			line, err := m.Line()
			if err != nil {
				e.setErr(err)
				return
			}
			select {
			case e.lines <- line:
			case <-e.done:
				return
			}
		case protocol.TypePing:
			_ = e.conn.WriteMessage(&protocol.Message{Type: protocol.TypePong, Payload: m.Payload})
		case protocol.TypePong:
			// Liveness of an idle slot is the provider's problem; it pings.
		case protocol.TypeClose:
			e.setErr(ErrClosed)
			return
		case protocol.TypeError:
			e.setErr(errors.New("remote: provider error: " + m.Error))
			return
		}
	}
}

func (e *Endpoint) setErr(err error) {
	e.errMu.Lock()
	if e.err == nil {
		e.err = err
	}
	e.errMu.Unlock()
}

// Send writes one UCI command line to the provider.
func (e *Endpoint) Send(line string) error {
	select {
	case <-e.done:
		return e.Err()
	default:
	}
	if err := e.conn.WriteMessage(protocol.LineMessage(protocol.TypeUCIIn, "", 0, line)); err != nil {
		e.setErr(err)
		return err
	}
	return nil
}

// Lines streams engine output from the provider.
func (e *Endpoint) Lines() <-chan string { return e.lines }

// Done is closed when the link ends.
func (e *Endpoint) Done() <-chan struct{} { return e.done }

// Alive reports whether the link is still open. A dead slot is discarded the
// next time the backend picks one.
func (e *Endpoint) Alive() bool {
	select {
	case <-e.done:
		return false
	default:
		return true
	}
}

// SessionID is always empty: provider links carry no server-assigned session.
func (e *Endpoint) SessionID() string { return "" }

// Err reports why the link ended, if it has ended.
func (e *Endpoint) Err() error {
	e.errMu.Lock()
	defer e.errMu.Unlock()
	return e.err
}

// Close drops the link.
func (e *Endpoint) Close() error {
	e.once.Do(func() {
		select {
		case <-e.done:
		default:
			_ = e.conn.WriteMessage(&protocol.Message{Type: protocol.TypeClose})
		}
		_ = e.conn.Close()
	})
	return nil
}
