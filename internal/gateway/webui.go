// Single-port serving for the Gateway. By default one TCP port carries both
// HTTP (React console, admin API, WS uci_net upgrade) and raw TCP uci_net.
// The first byte decides routing: a raw uci_net frame always starts with 0x00
// (high byte of a big-endian uint32 length ≤ 16 MiB), while every HTTP method
// starts with an ASCII letter.
package gateway

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"uci_hub/internal/protocol"
	"uci_hub/internal/transport"
)

// Serve binds cfg.Listen and serves the combined HTTP + raw-TCP port. It
// blocks until ctx ends or Close is called.
func (g *Server) Serve(ctx context.Context) error {
	ln, err := net.Listen("tcp", g.cfg.Listen)
	if err != nil {
		return err
	}
	g.mu.Lock()
	g.netLn = ln
	g.wsLn = transport.NewWSListener(ln.Addr())
	wsLn := g.wsLn
	g.mu.Unlock()
	return g.serve(ctx, ln, wsLn)
}

// ServeHTTP binds addr for a web-only listener (used when web_listen is set
// in addition to the combined port). It serves only HTTP + WS, no raw TCP.
func (g *Server) ServeHTTP(ctx context.Context, addr string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	wsLn := transport.NewWSListener(ln.Addr())
	g.mu.Lock()
	if g.wsLn == nil {
		g.wsLn = wsLn
	}
	g.mu.Unlock()
	httpLn := newChanListener(ln.Addr())
	srv := g.httpServer()
	go func() { _ = srv.Serve(httpLn) }()
	go func() {
		for c := range wsConnIter(wsLn) {
			g.serveConn(ctx, c)
		}
	}()
	go func() {
		for {
			raw, err := ln.Accept()
			if err != nil {
				httpLn.close()
				return
			}
			httpLn.deliver(raw)
		}
	}()
	select {
	case <-ctx.Done():
	case <-g.closeCh:
	}
	_ = ln.Close()
	shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutCtx)
	return nil
}

// serve runs the combined accept-and-sniff loop on ln.
func (g *Server) serve(ctx context.Context, ln net.Listener, wsLn *transport.WSListener) error {
	g.log.Info("gateway listening", "addr", ln.Addr().String(), "backends", len(g.backends),
		"lifecycle", g.cfg.Policy.Lifecycle, "scheduler", g.cfg.Policy.Scheduler)

	httpLn := newChanListener(ln.Addr())
	srv := g.httpServer()
	go func() { _ = srv.Serve(httpLn) }()
	go func() {
		for c := range wsConnIter(wsLn) {
			g.serveConn(ctx, c)
		}
	}()

	go func() {
		for {
			raw, err := ln.Accept()
			if err != nil {
				httpLn.close()
				return
			}
			go func(raw net.Conn) {
				br := bufio.NewReaderSize(raw, 64<<10)
				b, err := br.Peek(1)
				if err != nil {
					_ = raw.Close()
					return
				}
				if b[0] == 0x00 {
					g.serveConn(ctx, transport.NewRawConn(br, raw))
					return
				}
				httpLn.deliver(brConn{nc: raw, br: br})
			}(raw)
		}
	}()

	select {
	case <-ctx.Done():
	case <-g.closeCh:
	}
	_ = ln.Close()
	shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutCtx)
	return nil
}

// serveConn tracks one uci_net connection and runs the session loop.
func (g *Server) serveConn(ctx context.Context, c transport.Conn) {
	g.mu.Lock()
	g.conns[c] = struct{}{}
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		delete(g.conns, c)
		g.mu.Unlock()
		_ = c.Close()
	}()
	g.handleConn(ctx, c)
}

// wsConnIter turns a WSListener into a channel iteration.
func wsConnIter(l *transport.WSListener) <-chan transport.Conn {
	ch := make(chan transport.Conn)
	go func() {
		defer close(ch)
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			ch <- c
		}
	}()
	return ch
}

// httpServer builds the mux: WS endpoint, admin API, dashboard.
func (g *Server) httpServer() *http.Server {
	mux := http.NewServeMux()
	mux.HandleFunc(transport.DefaultWSPath, func(rw http.ResponseWriter, r *http.Request) {
		transport.AcceptWS(rw, r, g.wsListener())
	})
	g.registerAdminRoutes(mux)
	// Client binaries for the onboarding page: served from ./downloads (or
	// $UCI_HUB_DOWNLOADS) when present; absent files just 404.
	dlDir := os.Getenv("UCI_HUB_DOWNLOADS")
	if dlDir == "" {
		dlDir = "downloads"
	}
	mux.Handle("/downloads/", http.StripPrefix("/downloads/", http.FileServer(http.Dir(dlDir))))
	mux.HandleFunc("/", func(rw http.ResponseWriter, r *http.Request) {
		if !g.checkWebAuth(rw, r) {
			return
		}
		if r.URL.Path != "/" {
			http.NotFound(rw, r)
			return
		}
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = rw.Write([]byte(dashboardHTML))
	})
	return &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
}

func (g *Server) wsListener() *transport.WSListener {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.wsLn
}

// --- chanListener -----------------------------------------------------------

// chanListener is a net.Listener backed by a channel; it feeds pre-peeked
// connections to the HTTP server.
type chanListener struct {
	ch   chan net.Conn
	once sync.Once
	done chan struct{}
	addr net.Addr
}

func newChanListener(addr net.Addr) *chanListener {
	return &chanListener{ch: make(chan net.Conn, 64), done: make(chan struct{}), addr: addr}
}

func (l *chanListener) deliver(c net.Conn) {
	select {
	case l.ch <- c:
	case <-l.done:
		_ = c.Close()
	}
}

func (l *chanListener) Accept() (net.Conn, error) {
	select {
	case c, ok := <-l.ch:
		if !ok {
			return nil, net.ErrClosed
		}
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *chanListener) close() { l.once.Do(func() { close(l.done) }) }
func (l *chanListener) Close() error {
	l.close()
	return nil
}
func (l *chanListener) Addr() net.Addr { return l.addr }

// --- brConn -----------------------------------------------------------------

// brConn replays buffered (peeked) bytes back to the HTTP server.
type brConn struct {
	nc net.Conn
	br *bufio.Reader
}

func (c brConn) Read(p []byte) (int, error)         { return c.br.Read(p) }
func (c brConn) Write(p []byte) (int, error)        { return c.nc.Write(p) }
func (c brConn) Close() error                       { return c.nc.Close() }
func (c brConn) LocalAddr() net.Addr                { return c.nc.LocalAddr() }
func (c brConn) RemoteAddr() net.Addr               { return c.nc.RemoteAddr() }
func (c brConn) SetDeadline(t time.Time) error      { return c.nc.SetDeadline(t) }
func (c brConn) SetReadDeadline(t time.Time) error  { return c.nc.SetReadDeadline(t) }
func (c brConn) SetWriteDeadline(t time.Time) error { return c.nc.SetWriteDeadline(t) }

// --- auth / status ----------------------------------------------------------

// checkWebAuth enforces the shared token on the console/API via Bearer or
// ?token= when one is configured.
func (g *Server) checkWebAuth(rw http.ResponseWriter, r *http.Request) bool {
	if g.cfg.Token == "" {
		return true
	}
	tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if tok == "" {
		tok = r.URL.Query().Get("token")
	}
	if tok == g.cfg.Token {
		return true
	}
	rw.Header().Set("Content-Type", "application/json")
	rw.WriteHeader(http.StatusUnauthorized)
	_ = json.NewEncoder(rw).Encode(map[string]string{"error": "invalid or missing token"})
	return false
}

// StatusSnapshot is the JSON payload of GET /api/status.
type StatusSnapshot struct {
	Addr      string          `json:"addr"`
	Version   string          `json:"version"`
	UptimeSec int64           `json:"uptime_sec"`
	Sessions  []SessionStatus `json:"sessions"`
	Backends  []BackendStatus `json:"backends"`
}

// SessionStatus is one entry in StatusSnapshot.Sessions.
type SessionStatus struct {
	ID         string `json:"id"`
	EngineType string `json:"engine_type"`
	Attached   bool   `json:"attached"`
	GoCount    int    `json:"go_count"`
	LastActive string `json:"last_active"`
}

// BackendStatus is one entry in StatusSnapshot.Backends.
type BackendStatus struct {
	Addr       string `json:"addr"`
	EngineType string `json:"engine_type"`
	Sessions   int    `json:"sessions"`
	Available  bool   `json:"available"`
}

func (g *Server) statusSnapshot() StatusSnapshot {
	g.mu.Lock()
	sessions := make([]*Session, 0, len(g.session))
	for _, s := range g.session {
		sessions = append(sessions, s)
	}
	g.mu.Unlock()

	snap := StatusSnapshot{
		Addr:      g.Addr(),
		Version:   protocol.Version,
		UptimeSec: int64(time.Since(g.startedAt).Seconds()),
		Sessions:  []SessionStatus{},
		Backends:  []BackendStatus{},
	}
	for _, s := range sessions {
		s.mu.Lock()
		snap.Sessions = append(snap.Sessions, SessionStatus{
			ID:         s.id,
			EngineType: s.engineTy,
			Attached:   s.upstream != nil,
			GoCount:    s.usage.goCount,
			LastActive: time.Since(s.usage.lastActive).Truncate(time.Second).String(),
		})
		s.mu.Unlock()
	}
	for _, b := range g.backends {
		snap.Backends = append(snap.Backends, BackendStatus{
			Addr:       b.Addr(),
			EngineType: b.EngineType(),
			Sessions:   b.Load(),
			Available:  b.Available(),
		})
	}
	return snap
}
