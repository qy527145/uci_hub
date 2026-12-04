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
	"sort"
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
	// Client binaries are meant to be saved, not rendered inline.
	files := http.FileServer(http.Dir(dlDir))
	mux.Handle("/downloads/", http.StripPrefix("/downloads/", http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "" && r.URL.Path != "/" {
			rw.Header().Set("Content-Disposition", "attachment")
		}
		files.ServeHTTP(rw, r)
	})))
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

// adminSecret is the value the admin surface demands. ADMIN_TOKEN wins; the
// shared console token is the fallback, so an operator who protects the
// console keeps the admin panel at least as strict by default.
func (g *Server) adminSecret() string {
	if g.cfg.AdminToken != "" {
		return g.cfg.AdminToken
	}
	return g.cfg.Token
}

// AdminProtected reports whether the admin surface needs a token.
func (g *Server) AdminProtected() bool { return g.adminSecret() != "" }

// checkAdmin guards the engine list and the provider switches. The public
// console (status, guide, downloads) deliberately stays outside this check.
func (g *Server) checkAdmin(rw http.ResponseWriter, r *http.Request) bool {
	want := g.adminSecret()
	if want == "" {
		return true
	}
	tok := r.Header.Get("X-Admin-Token")
	if tok == "" {
		tok = strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	}
	if tok == "" {
		tok = r.URL.Query().Get("admin_token")
	}
	if tok == want {
		return true
	}
	rw.Header().Set("Content-Type", "application/json")
	rw.WriteHeader(http.StatusUnauthorized)
	_ = json.NewEncoder(rw).Encode(map[string]string{"error": "admin token required"})
	return false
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
	ID          string `json:"id"`
	Name        string `json:"name"`
	MaxSessions int    `json:"max_sessions"`
	Load        int    `json:"load"`
	Parked      int    `json:"parked,omitempty"`
	Enabled     bool   `json:"enabled"`
	Available   bool   `json:"available"`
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
			Kind:        "engine",
			ID:          e.ID,
			Name:        displayName(e),
			MaxSessions: e.MaxSessions,
			Load:        load,
			Enabled:     e.Enabled(),
			Available:   available,
		})
	}
	for _, id := range g.providerIDsLocked() {
		p := g.providers[id]
		sources = append(sources, SourceStatus{
			Kind:        "provider",
			ID:          p.nodeID,
			Name:        p.nodeID,
			MaxSessions: p.maxSessions,
			Load:        p.load,
			Parked:      p.parked(),
			Enabled:     !p.disabled,
			Available:   !p.disabled && p.parked() > 0,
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

// DownloadInfo is one client binary the console offers. Names follow
// uci_shell-<os>-<arch>[.exe], which is what scripts/build.ts produces.
type DownloadInfo struct {
	Name string `json:"name"`
	OS   string `json:"os"`
	Arch string `json:"arch"`
	Size int64  `json:"size"`
}

// listDownloads enumerates client shells under the downloads directory so the
// onboarding page only offers what actually exists.
func listDownloads() []DownloadInfo {
	dir := os.Getenv("UCI_HUB_DOWNLOADS")
	if dir == "" {
		dir = "downloads"
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return []DownloadInfo{}
	}
	out := make([]DownloadInfo, 0, len(entries))
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasPrefix(name, "uci_shell") {
			continue
		}
		osName, arch, ok := parseShellName(name)
		if !ok {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, DownloadInfo{Name: name, OS: osName, Arch: arch, Size: info.Size()})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].OS != out[j].OS {
			return osRank(out[i].OS) < osRank(out[j].OS)
		}
		return out[i].Arch < out[j].Arch
	})
	return out
}

// parseShellName splits uci_shell-linux-amd64.exe into its parts. A bare
// "uci_shell" (no suffix) describes the host build and is not offered.
func parseShellName(name string) (osName, arch string, ok bool) {
	if !strings.HasPrefix(name, "uci_shell") {
		return "", "", false
	}
	rest := strings.TrimPrefix(name, "uci_shell")
	rest = strings.TrimSuffix(rest, ".exe")
	rest = strings.TrimPrefix(rest, "-")
	parts := strings.SplitN(rest, "-", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", false
	}
	return parts[0], parts[1], true
}

// osRank orders the platform list Linux, macOS, Windows.
func osRank(name string) int {
	switch name {
	case "linux":
		return 0
	case "darwin":
		return 1
	case "windows":
		return 2
	}
	return 3
}
