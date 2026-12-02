// Single-port serving for the Gateway: HTTP (web UI + status API + WS uci_net
// upgrade) and raw TCP uci_net share one port. The first byte decides routing:
// a raw uci_net frame always starts with 0x00 (the high byte of a big-endian
// uint32 length for any payload ≤ 16 MiB), while every HTTP method starts
// with an ASCII letter.
package gateway

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"uci_hub/internal/protocol"
	"uci_hub/internal/transport"
)

// ServeHTTP binds addr and serves the web UI + WS uci_net on it. The raw
// uci_net TCP listener (g.cfg.Listen) is unaffected. ServeHTTP blocks until
// ctx ends.
func (g *Server) ServeHTTP(ctx context.Context, addr string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	g.mu.Lock()
	g.wsLn = transport.NewWSListener(ln.Addr())
	wsLn := g.wsLn
	g.mu.Unlock()

	// HTTP mux: WS endpoint + status API + dashboard.
	mux := http.NewServeMux()
	mux.HandleFunc(transport.DefaultWSPath, func(rw http.ResponseWriter, r *http.Request) {
		transport.AcceptWS(rw, r, wsLn)
	})
	mux.HandleFunc("/api/status", func(rw http.ResponseWriter, r *http.Request) {
		if !g.checkWebAuth(rw, r) {
			return
		}
		rw.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(rw).Encode(g.statusSnapshot())
	})
	mux.HandleFunc("/", func(rw http.ResponseWriter, r *http.Request) {
		if !g.checkWebAuth(rw, r) {
			return
		}
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = rw.Write([]byte(dashboardHTML))
	})

	// httpLn receives connections sniffed as HTTP (non-0x00 first byte).
	httpLn := newChanListener(ln.Addr())
	// wsLn receives WS-upgraded uci_net conns.

	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(httpLn) }()

	// Feed WS-upgraded connections into the gateway's normal session loop.
	go func() {
		for {
			c, err := wsLn.Accept()
			if err != nil {
				return
			}
			g.mu.Lock()
			g.conns[c] = struct{}{}
			g.mu.Unlock()
			go func(c transport.Conn) {
				defer func() {
					g.mu.Lock()
					delete(g.conns, c)
					g.mu.Unlock()
					_ = c.Close()
				}()
				g.handleConn(ctx, c)
			}(c)
		}
	}()

	// Accept-and-sniff loop.
	go func() {
		for {
			raw, err := ln.Accept()
			if err != nil {
				httpLn.close()
				wsLn.Close()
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
					// Raw uci_net frame.
					conn := transport.NewRawConn(br, raw)
					g.mu.Lock()
					g.conns[conn] = struct{}{}
					g.mu.Unlock()
					go func() {
						defer func() {
							g.mu.Lock()
							delete(g.conns, conn)
							g.mu.Unlock()
							_ = conn.Close()
						}()
						g.handleConn(ctx, conn)
					}()
					return
				}
				// HTTP (ASCII method byte).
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
	return &chanListener{
		ch:   make(chan net.Conn, 64),
		done: make(chan struct{}),
		addr: addr,
	}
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

func (l *chanListener) close() {
	l.once.Do(func() { close(l.done) })
}

func (l *chanListener) Close() error {
	l.close()
	return nil
}

func (l *chanListener) Addr() net.Addr { return l.addr }

// --- brConn -----------------------------------------------------------------

// brConn replays buffered (peeked) bytes back to the HTTP server so it sees a
// full request.
type brConn struct {
	nc net.Conn
	br *bufio.Reader
}

func (c brConn) Read(p []byte) (int, error)  { return c.br.Read(p) }
func (c brConn) Write(p []byte) (int, error) { return c.nc.Write(p) }
func (c brConn) Close() error                { return c.nc.Close() }
func (c brConn) LocalAddr() net.Addr         { return c.nc.LocalAddr() }
func (c brConn) RemoteAddr() net.Addr        { return c.nc.RemoteAddr() }
func (c brConn) SetDeadline(t time.Time) error {
	return c.nc.SetDeadline(t)
}
func (c brConn) SetReadDeadline(t time.Time) error {
	return c.nc.SetReadDeadline(t)
}
func (c brConn) SetWriteDeadline(t time.Time) error {
	return c.nc.SetWriteDeadline(t)
}

// --- auth / status ----------------------------------------------------------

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
	Addr      string            `json:"addr"`
	Version   string            `json:"version"`
	UptimeSec int64             `json:"uptime_sec"`
	Sessions  []SessionStatus   `json:"sessions"`
	Backends  []BackendStatus   `json:"backends"`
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
