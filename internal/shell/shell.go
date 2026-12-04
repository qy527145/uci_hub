// Package shell implements the adapter binary. It has two ports it can serve
// and two it can plug into, and --mode picks the pair:
//
//	client (default)   stdio-uci 母口 ← GUI        ws-ucinet 公口 → gateway
//	server             stdio-uci 公口 → engine     ws-ucinet 母口 → gateway
//
// In client mode a chess GUI loads the shell like an ordinary engine. In server
// mode the shell turns a local engine into compute for a gateway, dialing out so
// the machine can sit behind NAT.
package shell

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"uci_hub/internal/engine"
	"uci_hub/internal/envkv"
	"uci_hub/internal/link"
	"uci_hub/internal/protocol"
	"uci_hub/internal/transport"
	"uci_hub/internal/uci"
)

// Mode selects which pair of ports the shell presents.
const (
	ModeClient = "client"
	ModeServer = "server"
)

// EngineConfig describes the engine behind a server-mode shell.
type EngineConfig struct {
	Path    string            `json:"path" toml:"path"`
	Args    []string          `json:"args,omitempty" toml:"args"`
	Options map[string]string `json:"options,omitempty" toml:"options"`
	Env     []string          `json:"env,omitempty" toml:"env"`
}

// Config describes a Shell.
type Config struct {
	Addr  string
	Token string
	// Mode is "client" (default) or "server".
	Mode string
	// MaxSessions is how many concurrent sessions a server-mode shell offers.
	// It keeps that many provider links open, one engine session per link.
	MaxSessions int
	// NodeID identifies this machine to the gateway across reconnects. Empty
	// derives a stable value from the address and the engine path.
	NodeID string

	PingInterval time.Duration
	IdleTimeout  time.Duration

	Engine EngineConfig

	// Env holds KEY=VALUE overrides applied to this process before it dials,
	// so a chess GUI that passes no arguments still gets a proxy setting.
	Env []string

	// Insecure skips TLS verification for wss:// addresses. Intended for a
	// gateway behind a reverse proxy with a self-signed certificate.
	Insecure bool
	// CAFile adds a PEM bundle to the trust store for wss:// dials.
	CAFile string
}

// DefaultConfig returns Shell defaults.
func DefaultConfig() Config {
	return Config{
		Mode:         ModeClient,
		MaxSessions:  1,
		PingInterval: link.DefaultPingInterval,
		IdleTimeout:  link.DefaultIdleTimeout,
	}
}

// Validate normalizes and checks the config.
func (c *Config) Validate() error {
	if c.Addr == "" {
		return errors.New("shell: addr is required")
	}
	if c.Mode == "" {
		c.Mode = ModeClient
	}
	switch c.Mode {
	case ModeClient:
	case ModeServer:
		if c.Engine.Path == "" {
			return errors.New("shell: --mode server requires an engine path")
		}
		info, err := os.Stat(c.Engine.Path)
		if err != nil {
			return fmt.Errorf("shell: engine path %q: %w", c.Engine.Path, err)
		}
		if info.IsDir() {
			return fmt.Errorf("shell: engine path %q is a directory", c.Engine.Path)
		}
		if info.Mode().Perm()&0o111 == 0 {
			return fmt.Errorf("shell: engine path %q is not executable", c.Engine.Path)
		}
	default:
		return fmt.Errorf("shell: unknown mode %q (want client or server)", c.Mode)
	}
	if c.MaxSessions <= 0 {
		c.MaxSessions = 1
	}
	if c.PingInterval <= 0 {
		c.PingInterval = link.DefaultPingInterval
	}
	if c.IdleTimeout <= 0 {
		c.IdleTimeout = link.DefaultIdleTimeout
	}
	if env, err := envkv.Parse(c.Engine.Env); err != nil {
		return fmt.Errorf("shell: engine.env: %w", err)
	} else {
		c.Engine.Env = env
	}
	if c.CAFile != "" {
		if _, err := os.Stat(c.CAFile); err != nil {
			return fmt.Errorf("shell: ca file %q: %w", c.CAFile, err)
		}
	}
	return nil
}

// tlsConfig builds the wss:// client configuration. Plain ws:// dials ignore
// it, so the flags are harmless on an unencrypted link.
func (c Config) tlsConfig() *tls.Config {
	if c.Insecure {
		return &tls.Config{InsecureSkipVerify: true} //nolint:gosec // operator choice for self-signed LAN certs
	}
	if c.CAFile == "" {
		return nil
	}
	pem, err := os.ReadFile(c.CAFile)
	if err != nil {
		return nil
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	pool.AppendCertsFromPEM(pem)
	return &tls.Config{RootCAs: pool}
}

// Run runs the Shell until stdin closes, the user sends quit, or ctx ends.
func Run(ctx context.Context, cfg Config, stdin io.Reader, stdout, stderr io.Writer) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	if err := envkv.Apply(cfg.Env); err != nil {
		return err
	}
	if cfg.Mode == ModeServer {
		return runServer(ctx, cfg, stderr)
	}
	return runClient(ctx, cfg, stdin, stdout, stderr)
}

// --- client mode ------------------------------------------------------------

const maxPending = 4096

// drainTimeout bounds how long the shell waits for the engine to become idle
// after stdin closes or a scripted quit arrives.
const drainTimeout = 15 * time.Second

// flushGrace lets output that travels a separate path catch up. An engine's
// stderr is copied by exec on its own goroutine, so a bench summary can arrive
// just after the readyok that says the engine is done.
const flushGrace = 150 * time.Millisecond

type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (o *lockedWriter) line(s string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	_, _ = io.WriteString(o.w, s+"\n")
}

// clientRunner owns stdin, the reconnecting link, and stdout.
type clientRunner struct {
	cfg    Config
	out    *lockedWriter
	errOut io.Writer

	mu         sync.Mutex
	l          *link.Link
	hadSession bool
	fallback   bool
	startedAt  time.Time
	pending    []string
	warnedDial bool

	// ready receives one token per readyok, so a scripted exit can wait for the
	// engine to finish everything it was sent.
	ready chan struct{}
	// suppressReady marks the readyok answering the shell's own isready probe,
	// so a scripted exit does not add a line the caller never asked for.
	suppressReady bool
	// servedUCI/servedReady record handshake commands answered by the local
	// fallback. Once a real connection arrives they are replayed, so the GUI is
	// handed the engine's own identity instead of the placeholder.
	servedUCI   bool
	servedReady bool
	// lastOutput is when the backend last spoke; the flush grace measures from
	// it so a late burst is not cut in half.
	lastOutput time.Time
	// scripted is true when stdin is not an interactive terminal.
	scripted bool

	done         chan struct{}
	firstAttempt chan struct{}
	firstOnce    sync.Once
	stopOnce     sync.Once
}

func runClient(ctx context.Context, cfg Config, stdin io.Reader, stdout, stderr io.Writer) error {
	r := &clientRunner{
		cfg:          cfg,
		out:          &lockedWriter{w: stdout},
		errOut:       stderr,
		startedAt:    time.Now(),
		ready:        make(chan struct{}, 1),
		scripted:     !stdinIsTerminal(stdin),
		done:         make(chan struct{}),
		firstAttempt: make(chan struct{}),
	}

	go r.connectLoop(ctx)
	fmt.Fprintf(stderr, "uci_hub: shell %s -> %s (%s)\n", protocol.Agent, cfg.Addr, cfg.Mode)

	// Give the first connection attempt a short head start so a piped or
	// queued handshake reaches a live engine instead of the local fallback.
	select {
	case <-r.firstAttempt:
	case <-time.After(time.Second):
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
				err := <-readErr
				// A terminal's EOF is also how Ctrl+C reaches us on Windows,
				// where the pending console read is aborted by the interrupt.
				// Only a script has a queue worth flushing.
				if r.drainOnEOF(ctx) {
					r.waitIdle(ctx)
				}
				r.stop()
				if ctxErr := ctx.Err(); ctxErr != nil {
					return ctxErr
				}
				return err
			}
			if r.handleLine(strings.TrimRight(line, "\r")) {
				// In a script the last line is usually `quit` right after the
				// search, so quit drains the answer instead of dropping it.
				if r.drainOnEOF(ctx) {
					r.waitIdle(ctx)
				}
				r.stop()
				return ctx.Err()
			}
		}
	}
}

// stdinIsTerminal reports whether r is an interactive terminal.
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

// handleLine processes one stdin line and reports whether the shell should exit.
func (r *clientRunner) handleLine(line string) bool {
	if strings.TrimSpace(line) == "" {
		return false
	}
	if strings.TrimSpace(line) == "quit" {
		return true
	}

	r.mu.Lock()
	l := r.l
	r.mu.Unlock()

	if l != nil {
		if err := l.Send(line); err == nil {
			return false
		}
		r.drop(l)
	}
	if r.canFallback() && r.localFallback(line) {
		return false
	}
	r.buffer(line)
	return false
}

// canFallback reports whether local answers are allowed: yes once a session was
// established and lost, or once the initial connect grace period expired.
func (r *clientRunner) canFallback() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.hadSession || r.fallback
}

// activateFallback flips on local answers and answers any handshake lines
// already queued.
func (r *clientRunner) activateFallback() {
	r.mu.Lock()
	if r.hadSession || r.fallback {
		r.mu.Unlock()
		return
	}
	r.fallback = true
	pending := r.pending
	r.pending = nil
	r.mu.Unlock()

	// Answer the handshake locally, and put everything else back so it still
	// reaches the engine once the link comes up.
	remain := make([]string, 0, len(pending))
	for _, line := range pending {
		if !r.localFallback(line) {
			remain = append(remain, line)
		}
	}
	r.mu.Lock()
	r.pending = append(remain, r.pending...)
	r.mu.Unlock()
}

// localFallback answers the two idempotent queries while disconnected so the
// GUI does not hang. Everything else is buffered: a `stop` answered locally
// would be lost and leave the real engine searching forever.
func (r *clientRunner) localFallback(line string) bool {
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
		r.servedReady = true
		r.mu.Unlock()
		r.out.line("readyok")
		return true
	}
	return false
}

// replayHandshake re-sends the handshake the fallback already answered, so the
// GUI receives the real engine's identity and options.
func (r *clientRunner) replayHandshake() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	if r.servedUCI {
		out = append(out, "uci")
		r.servedUCI = false
	}
	if r.servedReady {
		out = append(out, "isready")
		r.servedReady = false
	}
	return out
}

func (r *clientRunner) buffer(line string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.pending) >= maxPending {
		r.pending = r.pending[1:]
	}
	r.pending = append(r.pending, line)
}

// drop detaches a dead link and turns the fallback back on.
func (r *clientRunner) drop(l *link.Link) {
	r.mu.Lock()
	if r.l == l {
		r.l = nil
		r.fallback = true
	}
	r.mu.Unlock()
	l.Kill()
}

// install attaches a freshly connected link and flushes buffered commands.
func (r *clientRunner) install(l *link.Link) {
	r.mu.Lock()
	r.l = l
	r.hadSession = true
	r.fallback = false
	pending := r.pending
	r.pending = nil
	r.mu.Unlock()

	pending = append(r.replayHandshake(), pending...)
	for i, line := range pending {
		if err := l.Send(line); err != nil {
			r.mu.Lock()
			r.pending = append(append([]string{}, pending[i:]...), r.pending...)
			r.mu.Unlock()
			return
		}
	}
}

func (r *clientRunner) connectLoop(ctx context.Context) {
	delay := 300 * time.Millisecond
	for {
		select {
		case <-ctx.Done():
			return
		case <-r.done:
			return
		default:
		}

		l, err := r.connectOnce(ctx)
		if err != nil {
			if errors.Is(err, ctx.Err()) {
				return
			}
			r.signalFirstAttempt()
			r.noteConnectError(err)
			if time.Since(r.startedAt) >= time.Second {
				r.activateFallback()
			}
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
		r.install(l)
		r.signalFirstAttempt()
		go r.pump(l)
		select {
		case <-ctx.Done():
			_ = l.Close()
			return
		case <-r.done:
			_ = l.Close()
			return
		case <-l.Done():
		}
		r.drop(l)
	}
}

func (r *clientRunner) connectOnce(ctx context.Context) (*link.Link, error) {
	addr := transport.WithPath(r.cfg.Addr, transport.ClientWSPath)
	return link.Dial(ctx, transport.WS{TLS: r.cfg.tlsConfig()}, addr, link.DialConfig{
		Token:        r.cfg.Token,
		Agent:        protocol.Agent,
		Role:         protocol.RoleConsumer,
		PingInterval: r.cfg.PingInterval,
		IdleTimeout:  r.cfg.IdleTimeout,
	})
}

// pump copies engine output to stdout.
func (r *clientRunner) pump(l *link.Link) {
	for line := range l.Outputs() {
		r.markOutput()
		if uci.IsReadyOK(line) {
			select {
			case r.ready <- struct{}{}:
			default:
			}
			r.mu.Lock()
			suppress := r.suppressReady
			if suppress {
				r.suppressReady = false
			}
			r.mu.Unlock()
			if suppress {
				continue
			}
		}
		r.out.line(line)
	}
}

// waitIdle asks the engine `isready` and waits for `readyok`. Engines process
// commands in order, so this waits out exactly the work a script queued. An
// interrupt ends the wait: Ctrl+C means stop now, not "finish the queue".
func (r *clientRunner) waitIdle(ctx context.Context) {
	r.mu.Lock()
	l := r.l
	r.mu.Unlock()
	if l == nil {
		return
	}
	select {
	case <-r.ready:
	default:
	}
	r.mu.Lock()
	r.suppressReady = true
	r.mu.Unlock()
	if err := l.Send("isready"); err != nil {
		return
	}
	timer := time.NewTimer(drainTimeout)
	defer timer.Stop()
	select {
	case <-r.ready:
		r.waitQuiet(flushGrace)
	case <-r.done:
	case <-ctx.Done():
	case <-timer.C:
	}
}

// drainOnEOF reports whether the queue should be flushed before exiting.
// Only a script has a queue worth flushing, and never once an interrupt has
// arrived: on Windows Ctrl+C aborts the pending console read, so a terminal's
// EOF is the interrupt too, and waiting drainTimeout on a peer that never
// answers readyok is exactly the stall this avoids.
func (r *clientRunner) drainOnEOF(ctx context.Context) bool {
	return r.scripted && ctx.Err() == nil
}

// waitQuiet blocks until the backend has been silent for d, capped at one
// second so a chatty session cannot hold the exit open.
func (r *clientRunner) waitQuiet(d time.Duration) {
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

// markOutput records that the backend spoke.
func (r *clientRunner) markOutput() {
	r.mu.Lock()
	r.lastOutput = time.Now()
	r.mu.Unlock()
}

func (r *clientRunner) stop() {
	r.stopOnce.Do(func() {
		close(r.done)
		r.mu.Lock()
		l := r.l
		r.l = nil
		r.mu.Unlock()
		if l != nil {
			_ = l.Close()
		}
	})
}

func (r *clientRunner) signalFirstAttempt() {
	r.firstOnce.Do(func() { close(r.firstAttempt) })
}

// noteConnectError reports the first dial failure once, on stdout as an info
// string so a GUI shows it, and on stderr for a terminal user.
func (r *clientRunner) noteConnectError(err error) {
	if err == nil {
		return
	}
	r.mu.Lock()
	already := r.warnedDial
	r.warnedDial = true
	r.mu.Unlock()
	if already {
		return
	}
	msg := err.Error()
	if hint := dialHint(msg); hint != "" {
		msg += " — " + hint
	}
	fmt.Fprintf(r.errOut, "uci_hub: cannot reach %s: %s\n", r.cfg.Addr, msg)
	r.out.line("info string uci_hub: gateway unreachable (" + msg + ")")
}

// dialHint turns the two failure modes that look like "the engine is silent"
// into something actionable.
func dialHint(errMsg string) string {
	if strings.Contains(errMsg, "no such host") {
		return "the host does not resolve; use an IP address, or add it to /etc/hosts"
	}
	if strings.Contains(errMsg, "context deadline exceeded") || strings.Contains(errMsg, "proxyconnect") {
		return "a proxy may be intercepting the connection; add the host to the NO_PROXY list"
	}
	return ""
}

// --- server mode ------------------------------------------------------------

// runServer keeps cfg.MaxSessions provider links open to the gateway. Each link is
// one engine session; the engine is spawned when the gateway sends its first
// command, so idle sessions cost nothing.
func runServer(ctx context.Context, cfg Config, stderr io.Writer) error {
	unit := "sessions"
	if cfg.MaxSessions == 1 {
		unit = "session"
	}
	fmt.Fprintf(stderr, "uci_hub: shell %s -> %s (server, %d %s, engine %s)\n",
		protocol.Agent, cfg.Addr, cfg.MaxSessions, unit, cfg.Engine.Path)
	var wg sync.WaitGroup
	for i := 0; i < cfg.MaxSessions; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			serveSlot(ctx, cfg)
		}()
	}
	wg.Wait()
	return nil
}

func serveSlot(ctx context.Context, cfg Config) {
	backoff := 500 * time.Millisecond
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		l, err := link.Dial(ctx, transport.WS{TLS: cfg.tlsConfig()}, transport.WithPath(cfg.Addr, transport.ClientWSPath), link.DialConfig{
			Token:        cfg.Token,
			Agent:        protocol.Agent,
			Role:         protocol.RoleProvider,
			NodeID:       nodeID(cfg),
			MaxSessions:  cfg.MaxSessions,
			PingInterval: cfg.PingInterval,
			IdleTimeout:  cfg.IdleTimeout,
		})
		if err != nil {
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			if backoff < 10*time.Second {
				backoff *= 2
			}
			continue
		}
		backoff = 500 * time.Millisecond
		serveProviderLink(ctx, cfg, l)
	}
}

// serveProviderLink is the provision half of one link: commands in, engine
// lines out. When the engine or the link ends the slot is dropped, and the
// caller reconnects.
func serveProviderLink(ctx context.Context, cfg Config, l *link.Link) {
	defer l.Close()

	var eng *engine.Session
	defer func() {
		if eng != nil {
			_ = eng.Close()
		}
	}()

	for {
		select {
		case <-ctx.Done():
			return
		case <-l.Done():
			return
		case line, ok := <-l.Commands():
			if !ok {
				return
			}
			if eng == nil {
				e, err := engine.StartSession(engine.Config{
					Path: cfg.Engine.Path,
					Args: cfg.Engine.Args,
					Env:  cfg.Engine.Env,
				}, cfg.Engine.Options, 30*time.Second)
				if err != nil {
					_ = l.SendOutput("info string uci_hub: engine failed: " + err.Error())
					return
				}
				eng = e
				go pumpEngine(l, e)
			}
			if err := eng.Send(line); err != nil {
				return
			}
			if isQuit(line) {
				return
			}
		}
	}
}

// pumpEngine pushes engine output back, then closes the link when the engine
// exits so the hub sees the slot disappear instead of waiting forever.
func pumpEngine(l *link.Link, eng *engine.Session) {
	for line := range eng.Lines() {
		if err := l.SendOutput(line); err != nil {
			return
		}
	}
	_ = l.Close()
}

// nodeID is the stable identity a provider announces. The hub aggregates every
// link with the same ID into one compute node, so it must not change across
// reconnects or restarts.
func nodeID(cfg Config) string {
	if cfg.NodeID != "" {
		return cfg.NodeID
	}
	host, err := os.Hostname()
	if err != nil || host == "" {
		host = "shell"
	}
	return host + "-" + shortHash(host+"|"+cfg.Addr+"|"+cfg.Engine.Path)
}

func shortHash(s string) string {
	const hexDigits = "0123456789abcdef"
	// FNV-1a, four bytes, enough to keep two shells on one host apart.
	var h uint32 = 2166136261
	for i := 0; i < len(s); i++ {
		h ^= uint32(s[i])
		h *= 16777619
	}
	out := make([]byte, 8)
	for i := 0; i < 4; i++ {
		b := byte(h >> (24 - 8*i))
		out[2*i] = hexDigits[b>>4]
		out[2*i+1] = hexDigits[b&0x0f]
	}
	return string(out)
}

// isQuit reports whether line is a bare UCI quit.
func isQuit(line string) bool {
	for len(line) > 0 && (line[0] == ' ' || line[0] == '\t') {
		line = line[1:]
	}
	return line == "quit"
}
