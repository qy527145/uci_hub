// Single-port serving for the Gateway. One HTTP server carries the React
// console, the admin API and the WS uci_net endpoint; there is no raw TCP
// transport any more, so no first-byte sniffing is needed.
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

// Serve binds cfg.Listen and serves the console, admin API and WS uci_net.
// It blocks until ctx ends or Close is called.
func (g *Server) Serve(ctx context.Context) error {
	ln, err := net.Listen("tcp", g.cfg.Listen)
	if err != nil {
		return err
	}
	wl := transport.NewWSListener(ln.Addr())
	g.mu.Lock()
	g.netLn = ln
	g.wsLn = wl
	g.mu.Unlock()

	srv := g.httpServer(wl)
	go func() { _ = srv.Serve(ln) }()
	go func() {
		for c := range wsConnIter(wl) {
			// One goroutine per connection: a long session must never block
			// the accept loop (that would serialize the whole gateway).
			go g.serveConn(ctx, c)
		}
	}()
	go g.peerLoop(ctx)
	go g.healthLoop(ctx)

	g.mu.Lock()
	engine := g.engine
	backendCount := len(g.backends)
	policy := g.cfg.Policy
	g.mu.Unlock()
	g.log.Info("gateway listening", "addr", ln.Addr().String(),
		"backends", backendCount, "engine", engine.Path, "engine_type", engine.Type,
		"lifecycle", policy.Lifecycle, "scheduler", policy.Scheduler)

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

	// A provider connection is handed to a backend slot pool; the pool (or
	// Server.Close) owns it from then on. Every other connection is a consumer
	// session that ends with the function.
	transferred := g.handleConn(ctx, c)
	g.mu.Lock()
	delete(g.conns, c)
	g.mu.Unlock()
	if !transferred {
		_ = c.Close()
	}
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
func (g *Server) httpServer(wl *transport.WSListener) *http.Server {
	mux := http.NewServeMux()
	accept := func(rw http.ResponseWriter, r *http.Request) {
		transport.AcceptWS(rw, r, wl)
	}
	mux.HandleFunc(transport.ClientWSPath, accept)
	// Older shells and tools dial /ucinet; keep it alive for them.
	mux.HandleFunc(transport.DefaultWSPath, accept)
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
	Name       string `json:"name,omitempty"`
	EngineType string `json:"engine_type"`
	// MaxSessions is the backend's seat limit (0 = unlimited), so the console
	// can draw the real capacity instead of a guess.
	MaxSessions int `json:"max_sessions,omitempty"`
	// Weight is the relative pick weight (see BackendConfig.Weight).
	Weight    int    `json:"weight,omitempty"`
	Sessions  int    `json:"sessions"`
	Available bool   `json:"available"`
	Local     bool   `json:"local,omitempty"`
	Disabled  bool   `json:"disabled,omitempty"`
	Provider  bool   `json:"provider,omitempty"`
	Slots     int    `json:"slots,omitempty"`
	Healthy   bool   `json:"healthy"`
	LastProbe string `json:"last_probe,omitempty"`
	LastError string `json:"last_error,omitempty"`
}

func (g *Server) statusSnapshot() StatusSnapshot {
	g.mu.Lock()
	sessions := make([]*Session, 0, len(g.session))
	for _, s := range g.session {
		sessions = append(sessions, s)
	}
	backends := append([]*Backend(nil), g.backends...)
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
	for _, b := range backends {
		healthy, lastProbe, lastErr := b.HealthState()
		entry := BackendStatus{
			Addr:        b.Addr(),
			EngineType:  b.EngineType(),
			MaxSessions: b.MaxSessions(),
			Weight:      b.Weight(),
			Sessions:    b.Load(),
			Available:   b.Available(),
			Local:       b.Local(),
			Disabled:    b.Disabled(),
			Provider:    b.Provider(),
			Slots:       b.SlotCount(),
			Healthy:     healthy,
			LastError:   lastErr,
		}
		if !lastProbe.IsZero() {
			entry.LastProbe = time.Since(lastProbe).Truncate(time.Second).String()
		}
		snap.Backends = append(snap.Backends, entry)
	}
	return snap
}
