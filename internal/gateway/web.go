// Single-port serving for the Gateway. One HTTP server carries the React
// console, the admin API and the ws-ucinet endpoint; there is no second port
// and no first-byte sniffing.
package gateway

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"uci_hub/internal/protocol"
	"uci_hub/internal/transport"
)

// Serve binds the configured address and serves the console, admin API and
// ws-ucinet. It blocks until ctx ends or Close is called.
func (g *Server) Serve(ctx context.Context) error {
	ln, err := net.Listen("tcp", g.cfg.Listen)
	if err != nil {
		return err
	}
	wl := transport.NewWSListener(ln.Addr())
	g.mu.Lock()
	g.netLn = ln
	g.mu.Unlock()

	srv := g.httpServer(wl)
	go func() { _ = srv.Serve(ln) }()
	go func() {
		for c := range wsConnIter(wl) {
			// One goroutine per connection: a long session must never block
			// the accept loop.
			go g.serveConn(c)
		}
	}()

	g.mu.Lock()
	engines := len(g.engines)
	g.mu.Unlock()
	g.log.Info("gateway listening", "addr", ln.Addr().String(), "engines", engines)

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

// serveConn tracks one ws-ucinet connection for shutdown and hands it to the
// role-specific handler.
func (g *Server) serveConn(c transport.Conn) {
	g.mu.Lock()
	g.conns[c] = struct{}{}
	closed := g.closed
	g.mu.Unlock()
	if closed {
		_ = c.Close()
		return
	}
	defer func() {
		g.mu.Lock()
		delete(g.conns, c)
		g.mu.Unlock()
	}()
	g.handleConn(c)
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

// httpServer builds the mux: WS endpoint, admin API, console.
func (g *Server) httpServer(wl *transport.WSListener) *http.Server {
	mux := http.NewServeMux()
	mux.HandleFunc(transport.ClientWSPath, func(rw http.ResponseWriter, r *http.Request) {
		transport.AcceptWS(rw, r, wl)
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
	Sources   []SourceStatus  `json:"sources"`
}

// SessionStatus is one consumer session.
type SessionStatus struct {
	ID         string `json:"id"`
	Commands   int    `json:"commands"`
	GoCount    int    `json:"go_count"`
	LastActive string `json:"last_active"`
	Backend    string `json:"backend,omitempty"`
}

// SourceStatus is one place a session can run: the local engine or an inbound
// compute machine.
type SourceStatus struct {
	Kind string `json:"kind"` // "engine" | "provider"
	// ID is the engine id or the provider node id; the console uses it to
	// toggle the source.
	ID        string `json:"id"`
	Name      string `json:"name"`
	Capacity  int    `json:"capacity"`
	Load      int    `json:"load"`
	Parked    int    `json:"parked,omitempty"`
	Enabled   bool   `json:"enabled"`
	Available bool   `json:"available"`
}

func (g *Server) statusSnapshot() StatusSnapshot {
	g.mu.Lock()
	sessions := make([]*session, 0, len(g.sessions))
	for _, s := range g.sessions {
		sessions = append(sessions, s)
	}
	sources := make([]SourceStatus, 0, len(g.providers)+len(g.engines))
	for _, e := range g.engines {
		load := g.loads[e.ID]
		available := e.Enabled() && (e.MaxSessions <= 0 || load < e.MaxSessions)
		sources = append(sources, SourceStatus{
			Kind:      "engine",
			ID:        e.ID,
			Name:      displayName(e),
			Capacity:  e.MaxSessions,
			Load:      load,
			Enabled:   e.Enabled(),
			Available: available,
		})
	}
	for _, id := range g.providerIDsLocked() {
		p := g.providers[id]
		sources = append(sources, SourceStatus{
			Kind:      "provider",
			ID:        p.nodeID,
			Name:      p.nodeID,
			Capacity:  p.capacity,
			Load:      p.load,
			Parked:    p.parked(),
			Enabled:   !p.disabled,
			Available: !p.disabled && p.parked() > 0,
		})
	}
	addr := g.cfg.Listen
	if g.netLn != nil {
		addr = g.netLn.Addr().String()
	}
	g.mu.Unlock()

	snap := StatusSnapshot{
		Addr:      addr,
		Version:   protocol.Version,
		UptimeSec: int64(time.Since(g.startedAt).Seconds()),
		Sessions:  []SessionStatus{},
		Sources:   sources,
	}
	for _, s := range sessions {
		s.mu.Lock()
		backendName := ""
		if s.backend != nil {
			backendName = s.backend.Source()
		}
		snap.Sessions = append(snap.Sessions, SessionStatus{
			ID:         s.id,
			Commands:   s.commands,
			GoCount:    s.goCount,
			LastActive: time.Since(s.lastActive).Truncate(time.Second).String(),
			Backend:    backendName,
		})
		s.mu.Unlock()
	}
	return snap
}

// listDownloads enumerates binaries available under the downloads directory so
// onboarding pages only offer what actually exists.
func listDownloads(prefixes ...string) []string {
	dir := os.Getenv("UCI_HUB_DOWNLOADS")
	if dir == "" {
		dir = "downloads"
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return []string{}
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		for _, prefix := range prefixes {
			if strings.HasPrefix(e.Name(), prefix) {
				out = append(out, e.Name())
				break
			}
		}
	}
	return out
}
