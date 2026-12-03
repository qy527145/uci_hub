// Package shell implements the UCI-facing shell: UCI on stdio upward, uci_net
// as a client downward. To a chess GUI it is an ordinary engine binary.
package shell

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"uci_hub/internal/envkv"
	"uci_hub/internal/protocol"
	"uci_hub/internal/remote"
	"uci_hub/internal/session"
	"uci_hub/internal/transport"
	"uci_hub/internal/uci"
)

// transportForAddr is WebSocket only now. A bare host:port is accepted and
// treated as ws://host:port, so existing init commands keep working.
func transportForAddr(string) transport.Transport {
	return transport.WS{}
}

// Config describes a Shell.
type Config struct {
	Addr            string
	Token           string
	ReconnectWindow time.Duration
	PingInterval    time.Duration
	IdleTimeout     time.Duration
	// Env holds KEY=VALUE overrides applied to this process before it dials,
	// so the dial honours e.g. a per-shell http_proxy / no_proxy that the GUI
	// cannot pass as arguments. Later entries win; Parse keeps them unique.
	Env []string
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

// drainTimeout bounds how long the shell waits for the engine to become idle
// after stdin closes or a scripted quit arrives.
const drainTimeout = 15 * time.Second

// flushGrace lets output that travels a separate path catch up. An engine's
// stderr is copied by exec on its own goroutine, so a bench summary can arrive
// just after the readyok that says the engine is done.
const flushGrace = 150 * time.Millisecond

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
	// ready receives one token per readyok, so a scripted exit can wait for the
	// engine to finish everything it was sent.
	ready chan struct{}
	// suppressReady marks the readyok answering the shell's own isready probe,
	// so a scripted exit does not add a line the caller never asked for.
	suppressReady bool
	// silence tells the user once when the link is quiet because every seat is
	// taken; it is cleared as soon as the backend speaks.
	silence *time.Timer
	// awaiting marks the window in which the new engine's opening lines may be
	// interleaved with the tail of the answer that was hidden as stale.
	awaiting bool
	awaitSeq uint64
	// owedSeq marks a search whose answer still belongs to an expired session.
	// When the resume missed, the old backend's own bestmove may still arrive
	// after the replay; answers up to this sequence number on the new session
	// are stale and dropped, so a GUI does not get an instant answer for a
	// search that has only just restarted.
	owedSeq uint64
	// lastOutput is when the backend last spoke; the flush grace measures from
	// it so a late burst is not cut in half.
	lastOutput time.Time
	// searching is true between a `go` and the matching `bestmove`; kept so the
	// shell knows an answer is still owed.
	searching bool
	// servedLocal records handshake commands answered by the local fallback.
	// Once a real connection arrives they are replayed, so the GUI is handed
	// the engine's own identity and option list instead of the placeholder.
	servedUCI     bool
	servedIsReady bool
	// scripted is true when stdin is not an interactive terminal (a pipe or a
	// redirected file). There `quit` means "end of script", so the answer to
	// an in-flight search is drained instead of dropped.
	scripted bool
	// warnedQueued keeps the "command queued" notice to one line.
	warnedQueued bool
	// warnedDial keeps the "gateway unreachable" notice to one line.
	warnedDial bool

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
	if err := envkv.Apply(cfg.Env); err != nil {
		return err
	}
	r := &runner{
		cfg:          cfg,
		out:          &lockedWriter{w: stdout},
		errOut:       stderr,
		tracker:      session.NewTracker(),
		scripted:     !stdinIsTerminal(stdin),
		ready:        make(chan struct{}, 1),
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
				// stdin closed. A piped or scripted caller usually has work in
				// flight; exiting now would throw its answer away. Wait for the
				// engine to report idle, bounded by drainTimeout.
				r.waitIdle()
				r.stop()
				return <-readErr
			}
			if r.handleLine(strings.TrimRight(line, "\r")) {
				// In a script the last line is usually `quit` right after the
				// search, so quit must behave like end-of-input: drain the
				// answer instead of dropping it. Interactively there is nobody
				// left to read the output, so quit stays immediate.
				if r.scripted {
					r.waitIdle()
				}
				r.stop()
				return nil
			}
		}
	}
}

// stdinIsTerminal reports whether r is an interactive terminal. A pipe or a
// redirected file is not: those callers drive the shell from a script.
func stdinIsTerminal(r io.Reader) bool {
	f, ok := r.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

// waitIdle asks the engine `isready` and waits for `readyok`. Engines process
// commands in order, and synchronous commands such as Pikafish's bench answer
// only once they finish, so this waits out exactly the work the script queued —
// a search's bestmove and a bench summary included. Bounded by drainTimeout.
func (r *runner) waitIdle() {
	r.mu.Lock()
	c := r.client
	r.mu.Unlock()
	if c == nil {
		return
	}
	// Drop a stale readyok from an earlier exchange before queueing this one.
	select {
	case <-r.ready:
	default:
	}
	r.mu.Lock()
	r.suppressReady = true
	r.mu.Unlock()
	if err := c.Send("isready"); err != nil {
		return
	}
	timer := time.NewTimer(drainTimeout)
	defer timer.Stop()
	select {
	case <-r.ready:
		r.waitQuiet(flushGrace)
	case <-r.done:
	case <-timer.C:
	}
}

// waitQuiet blocks until the backend has been silent for d, capped at one
// second so a chatty session cannot hold the exit open.
func (r *runner) waitQuiet(d time.Duration) {
	deadline := time.Now().Add(time.Second)
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for time.Now().Before(deadline) {
		select {
		case <-r.done:
			return
		case <-tick.C:
		}
		r.mu.Lock()
		last := r.lastOutput
		r.mu.Unlock()
		if time.Since(last) >= d {
			return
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
			r.markSent(line)
			r.noteEngineCommand(line)
			return false
		}
		// The connection died between the health check and the write.
		r.drop(c)
	}

	if r.canFallback() && r.localFallback(line) {
		return false
	}
	if !r.canFallback() {
		r.noteQueued(line)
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
//
// Only idempotent queries are answered: `uci` and `isready`. Everything else,
// `stop` included, is buffered instead — a `stop` answered locally would be
// lost and leave the real engine searching forever once the link comes up.
func (r *runner) localFallback(line string) bool {
	switch strings.TrimSpace(line) {
	case "uci":
		r.mu.Lock()
		r.servedUCI = true
		r.mu.Unlock()
		r.out.line("id name uci_hub shell")
		r.out.line("id author uci_hub")
		r.out.line("uciok")
		return true
	case "isready":
		r.mu.Lock()
		r.servedIsReady = true
		r.mu.Unlock()
		r.out.line("readyok")
		return true
	}
	return false
}

// markSent records the effect a forwarded command has on local bookkeeping.
func (r *runner) markSent(line string) {
	switch uci.Classify(line) {
	case uci.Go:
		r.mu.Lock()
		r.searching = true
		r.mu.Unlock()
	case uci.Stop:
		r.mu.Lock()
		r.searching = false
		r.mu.Unlock()
	}
}

// noteExpired records the transcript position at which the old session died.
// When a search was running, the expired backend's own bestmove may still race
// in after the replay, so answers up to that position are dropped.
func (r *runner) noteExpired() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.searching {
		return
	}
	// Anything the expired session already produced is in lastSeq; one past it
	// is the first answer the fresh session could give.
	r.owedSeq = r.lastSeq + 1
	r.searching = false
}

// takeStaleBestmove reports whether line is the bestmove of a search the
// expired session already answered, and hides it.
func (r *runner) takeStaleBestmove(line string) bool {
	if !uci.IsBestMove(line) {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.owedSeq == 0 {
		return false
	}
	if r.lastSeq <= r.owedSeq {
		// The expired engine's summary lines can arrive after its bestmove, so
		// swallow the rest of the old answer until the new engine has clearly
		// started: its first answer will carry a higher sequence number.
		r.owedSeq = 0
		r.awaiting = true
		r.awaitSeq = r.lastSeq
		return true
	}
	return false
}

// takeMuted reports whether line still belongs to the answer that was hidden
// as stale: after the expired engine's bestmove, its running reports and
// summary are dropped until the new engine speaks.
func (r *runner) takeMuted(c *remote.Client, line string) bool {
	seq := c.LastSeq()
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.awaiting {
		return false
	}
	// Once a line arrives beyond anything the link had delivered at staleness
	// time, the new engine has clearly started answering.
	if seq > r.awaitSeq && seq > 0 {
		r.awaiting = false
		return false
	}
	if uci.IsReadyOK(line) {
		return false
	}
	return true
}

// noteEngineCommand marks a custom (non-UCI) engine command as a search. It
// cannot be replayed after a session expires and, unlike `go`, no `stop` will
// ever end it, so anything that answers with bestmove is a search.
func (r *runner) noteEngineCommand(line string) {
	if uci.Classify(line) != uci.Unknown {
		return
	}
	r.mu.Lock()
	r.searching = true
	r.mu.Unlock()
}

// takeProbeReady reports whether line is the readyok answering the shell's own
// isready probe, which must be kept out of the transcript.
func (r *runner) takeProbeReady(line string) bool {
	if !uci.IsReadyOK(line) {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.suppressReady {
		return false
	}
	r.suppressReady = false
	return true
}

// markOutput records that the backend spoke.
func (r *runner) markOutput(line string) {
	r.mu.Lock()
	r.lastOutput = time.Now()
	if uci.IsBestMove(line) {
		r.searching = false
	}
	if r.silence != nil {
		r.silence.Stop()
		r.silence = nil
	}
	r.mu.Unlock()
	if uci.IsReadyOK(line) {
		select {
		case r.ready <- struct{}{}:
		default:
		}
	}
}

// noteQueued tells the user once that commands are being held for the
// connection instead of being dropped.
func (r *runner) noteQueued(line string) {
	if uci.Classify(line) != uci.Go {
		return
	}
	r.mu.Lock()
	already := r.warnedQueued
	r.warnedQueued = true
	r.mu.Unlock()
	if !already {
		r.out.line("info string uci_hub: not connected, command queued until the gateway is reachable")
	}
}

// replayHandshake re-sends the handshake after the local fallback already
// answered it, so the GUI receives the real engine's identity and options.
// Engines tolerate a repeated `uci`; the cost is one extra option dump.
func (r *runner) replayHandshake() []string {
	r.mu.Lock()
	needUCI := r.servedUCI
	needReady := r.servedIsReady
	r.servedUCI = false
	r.servedIsReady = false
	r.mu.Unlock()

	var out []string
	if needUCI {
		out = append(out, "uci")
	}
	if needReady {
		out = append(out, "isready")
	}
	return out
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
	// A live link means the placeholder answers are over. Leaving this set
	// would keep the local fallback alive across every later hiccup.
	r.fallbackOn = false
	r.lostAt = time.Time{}
	pending := r.pending
	r.pending = nil
	r.mu.Unlock()

	// The fallback may already have answered `uci`; ask the real engine again
	// so the GUI learns its actual name and option list.
	pending = append(r.replayHandshake(), pending...)

	for i, line := range pending {
		if err := c.Send(line); err != nil {
			r.mu.Lock()
			r.pending = append(append([]string{}, pending[i:]...), r.pending...)
			r.mu.Unlock()
			return
		}
		r.tracker.Observe(line)
		r.markSent(line)
		r.noteEngineCommand(line)
	}
	r.startSilenceWatch(c)
}

// startSilenceWatch tells a waiting client once why nothing is happening. The
// upstream Gateway reports in WELCOME how many of its engine seats were
// already taken when this link arrived; a full engine plus a link that has
// heard nothing back means we are queued behind other clients (or a queued
// command), and a GUI would otherwise see a silent engine and not know
// whether to wait or to give up.
func (r *runner) startSilenceWatch(c *remote.Client) {
	r.mu.Lock()
	if r.silence != nil {
		r.silence.Stop()
		r.silence = nil
	}
	r.mu.Unlock()
	slots, full := c.Capacity(), c.Full()
	if slots <= 0 || full < slots || !c.Waiting() {
		return
	}
	var t *time.Timer
	t = time.AfterFunc(2*time.Second, func() {
		r.mu.Lock()
		quiet := r.client == c && r.silence == t
		if quiet {
			r.silence = nil
		}
		r.mu.Unlock()
		if !quiet {
			return
		}
		r.out.line(fmt.Sprintf("info string uci_hub: engine busy — %d/%d seats in use upstream, queued until one frees up", full, slots))
	})
	r.mu.Lock()
	r.silence = t
	r.mu.Unlock()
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
			r.noteConnectError(err)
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
	trans := transportForAddr(r.cfg.Addr)
	// The shell dials its own endpoint, not the one printed in the console's
	// guide: that URL shows up in logs and bookmarks and is often fetched, and
	// a client session must not be shared with whatever fetched it.
	addr := transport.WithPath(r.cfg.Addr, transport.ClientWSPath)
	client, err := remote.Dial(ctx, trans, addr, remote.Config{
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
	// A search in flight when the session died restarts on the fresh backend,
	// but it is not `go`: bench runs, ponder and analysis have no single line
	// to repeat. Marking the search unfinished also lets the next `go` to the
	// new engine be recognised, since the old one will never report idle.
	r.noteExpired()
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
		r.recordSeq(c.LastSeq())
		if r.takeStaleBestmove(line) || r.takeMuted(c, line) {
			r.markOutput(line)
			continue
		}
		r.markOutput(line)
		if r.takeProbeReady(line) {
			continue
		}
		r.out.line(line)
	}
}

// recordSeq notes the highest sequence number received on a link.
func (r *runner) recordSeq(seq uint64) {
	if seq == 0 {
		return
	}
	r.mu.Lock()
	if seq > r.lastSeq {
		r.lastSeq = seq
	}
	r.mu.Unlock()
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

// noteConnectError reports the first dial failure once, on stdout as an info
// string so a GUI shows it, and on stderr for a terminal user. Without it a
// wrong address looks exactly like a healthy engine that answers nothing.
func (r *runner) noteConnectError(err error) {
	if err == nil {
		return
	}
	r.mu.Lock()
	already := r.warnedDial
	if !already {
		r.warnedDial = true
	}
	r.mu.Unlock()
	if already {
		return
	}
	msg := err.Error()
	if hint := dialHint(r.cfg.Addr, msg); hint != "" {
		msg += " — " + hint
	}
	fmt.Fprintf(r.errOut, "uci_hub: cannot reach %s: %s\n", r.cfg.Addr, msg)
	r.out.line("info string uci_hub: gateway unreachable (" + msg + ")")
}

// dialHint turns the two failure modes that look like "the engine is silent"
// into something actionable: an unresolvable name, and a proxy intercepting a
// loopback address.
func dialHint(addr, errMsg string) string {
	if strings.Contains(errMsg, "no such host") {
		host := addr
		if after := strings.SplitN(addr, "://", 2); len(after) == 2 {
			host = after[1]
		}
		if i := strings.IndexAny(host, ":/"); i >= 0 {
			host = host[:i]
		}
		return fmt.Sprintf("host %q does not resolve; use 127.0.0.1:%s, or add \"127.0.0.1 %s\" to /etc/hosts",
			host, portOf(addr), host)
	}
	if strings.Contains(errMsg, "context deadline exceeded") || strings.Contains(errMsg, "proxyconnect") {
		return "a proxy may be intercepting the connection; add the host to the NO_PROXY list"
	}
	return ""
}

// portOf extracts the port from addr, defaulting to the uci_net default.
func portOf(addr string) string {
	i := strings.LastIndex(addr, ":")
	if i < 0 || i == len(addr)-1 {
		return "11717"
	}
	return addr[i+1:]
}
