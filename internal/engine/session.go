package engine

import (
	"bytes"
	"fmt"
	"strings"
	"sync"
	"time"

	"uci_hub/internal/uci"
)

// Session is one engine process wired for a single UCI session: options applied,
// readyok awaited, stdout and stderr merged into one line stream.
type Session struct {
	*Engine
	lines <-chan string
}

// Lines streams the engine's stdout and stderr, one line per value. The channel
// closes when the process exits and both streams have been flushed.
func (s *Session) Lines() <-chan string { return s.lines }

// stderrBuffer bounds stderr lines queued for the session. Writing to it must
// never block: the engine writes its diagnostics to stderr, and a stalled
// writer would stall the engine.
const stderrBuffer = 256

// stderrForwarder turns an engine's stderr into session output. Some engines
// report results there rather than on stdout — Pikafish's `bench` summary is the
// motivating case — and this is the only place that can turn stderr into lines.
// Lines are forwarded verbatim: the client should see exactly what the engine
// printed, spacing included.
type stderrForwarder struct {
	out chan string

	mu     sync.Mutex
	buf    []byte
	closed bool
}

func newStderrForwarder() *stderrForwarder {
	return &stderrForwarder{out: make(chan string, stderrBuffer)}
}

func (w *stderrForwarder) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return len(p), nil
	}
	w.buf = append(w.buf, p...)
	for {
		i := bytes.IndexByte(w.buf, '\n')
		if i < 0 {
			break
		}
		line := strings.TrimRight(string(w.buf[:i]), "\r")
		w.buf = w.buf[i+1:]
		w.push(line)
	}
	// A run of bytes with no newline is not worth holding forever.
	if len(w.buf) > 64<<10 {
		w.push(string(w.buf))
		w.buf = nil
	}
	return len(p), nil
}

// push queues one line verbatim, without blocking: a slow client must never
// stall the engine. Blank lines are forwarded too, because engines use them to
// set a summary apart.
func (w *stderrForwarder) push(line string) {
	select {
	case w.out <- line:
	default:
	}
}

// finish flushes a trailing unterminated line and closes the channel.
func (w *stderrForwarder) finish() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return
	}
	if len(w.buf) > 0 {
		w.push(string(w.buf))
		w.buf = nil
	}
	w.closed = true
	close(w.out)
}

// mergeLines interleaves two output channels into one, closing the result when
// both inputs are closed.
func mergeLines(a, b <-chan string) <-chan string {
	out := make(chan string, stderrBuffer)
	go func() {
		defer close(out)
		for a != nil || b != nil {
			select {
			case line, ok := <-a:
				if !ok {
					a = nil
					continue
				}
				out <- line
			case line, ok := <-b:
				if !ok {
					b = nil
					continue
				}
				out <- line
			}
		}
	}()
	return out
}

// StartSession launches an engine, applies options, and waits for readyok. A
// failed handshake kills the process so a broken engine cannot leak.
func StartSession(cfg Config, options map[string]string, readyTimeout time.Duration) (*Session, error) {
	if readyTimeout <= 0 {
		readyTimeout = 30 * time.Second
	}
	stderr := newStderrForwarder()
	cfg.Stderr = stderr
	eng, err := Start(cfg)
	if err != nil {
		return nil, err
	}
	// stderr is fully copied before Wait returns, so finishing here flushes the
	// last line before the merged channel closes.
	go func() {
		<-eng.Done()
		stderr.finish()
	}()
	lines := mergeLines(eng.Lines(), stderr.out)

	for _, line := range uci.SetOptionLines(options) {
		if err := eng.Send(line); err != nil {
			_ = eng.Close()
			return nil, err
		}
	}
	if err := probeReady(eng, lines, readyTimeout); err != nil {
		_ = eng.Close()
		return nil, err
	}
	return &Session{Engine: eng, lines: lines}, nil
}

// probeReady sends isready and waits for readyok. Any other line is delivered
// nowhere: an engine must not speak before it is asked, and stdout noise during
// startup is not worth forwarding.
func probeReady(eng *Engine, lines <-chan string, timeout time.Duration) error {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	if err := eng.Send("isready"); err != nil {
		return err
	}
	for {
		select {
		case line, ok := <-lines:
			if !ok {
				return fmt.Errorf("engine exited before ready")
			}
			if uci.IsReadyOK(line) {
				return nil
			}
		case <-timer.C:
			return fmt.Errorf("engine did not answer isready within %s", timeout)
		}
	}
}
