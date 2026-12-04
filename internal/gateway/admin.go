// Admin API: the engine configuration, the inbound provider list, and the
// onboarding guide. Everything here is read-or-toggle; there is no backend
// registry because the Gateway never dials anybody.
package gateway

import (
	"encoding/json"
	"net/http"
	"strings"

	"uci_hub/internal/protocol"
	"uci_hub/internal/transport"
)

// registerAdminRoutes mounts the admin API on mux.
func (g *Server) registerAdminRoutes(mux *http.ServeMux) {
	wrap := func(h http.HandlerFunc) http.HandlerFunc {
		return func(rw http.ResponseWriter, r *http.Request) {
			if !g.checkWebAuth(rw, r) {
				return
			}
			h(rw, r)
		}
	}
	wrapAdmin := func(h http.HandlerFunc) http.HandlerFunc {
		return func(rw http.ResponseWriter, r *http.Request) {
			if !g.checkWebAuth(rw, r) || !g.checkAdmin(rw, r) {
				return
			}
			h(rw, r)
		}
	}
	mux.HandleFunc("/api/status", wrap(g.apiStatus))
	mux.HandleFunc("/api/engines", wrapAdmin(g.apiEngines))
	mux.HandleFunc("/api/providers", wrapAdmin(g.apiProviders))
	mux.HandleFunc("/api/guide", wrap(g.apiGuide))
}

func writeJSON(rw http.ResponseWriter, code int, v any) {
	rw.Header().Set("Content-Type", "application/json")
	rw.WriteHeader(code)
	_ = json.NewEncoder(rw).Encode(v)
}

func (g *Server) apiStatus(rw http.ResponseWriter, r *http.Request) {
	writeJSON(rw, http.StatusOK, g.statusSnapshot())
}

// apiEngines reads or replaces the local engine list. Token enforcement (when
// a token is configured) happens in the route wrapper; a tokenless Gateway lets
// the console manage engines freely, which is what the operator chose by
// leaving the console open.
func (g *Server) apiEngines(rw http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(rw, http.StatusOK, g.Engines())
	case http.MethodPut:
		var list []EngineConfig
		if err := json.NewDecoder(r.Body).Decode(&list); err != nil {
			writeJSON(rw, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if err := g.SetEngines(list); err != nil {
			writeJSON(rw, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(rw, http.StatusOK, g.Engines())
	default:
		writeJSON(rw, http.StatusMethodNotAllowed, nil)
	}
}

// apiProviders toggles one inbound compute node on or off.
func (g *Server) apiProviders(rw http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPatch {
		writeJSON(rw, http.StatusMethodNotAllowed, nil)
		return
	}
	node := r.URL.Query().Get("node")
	if node == "" {
		writeJSON(rw, http.StatusBadRequest, map[string]string{"error": "node is required"})
		return
	}
	var body struct {
		Disabled bool `json:"disabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(rw, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := g.setProviderDisabled(node, body.Disabled); err != nil {
		writeJSON(rw, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(rw, http.StatusOK, map[string]any{"node": node, "disabled": body.Disabled})
}

// forwardedHTTPS reports whether a TLS-terminating proxy in front of us served
// the request over https. Without it the console would hand out ws:// URLs to
// guidance consumers even though the browser page is https.
func forwardedHTTPS(r *http.Request) bool {
	proto := r.Header.Get("X-Forwarded-Proto")
	if i := strings.IndexByte(proto, ','); i >= 0 {
		proto = proto[:i]
	}
	return strings.EqualFold(strings.TrimSpace(proto), "https")
}

// apiGuide returns the commands for both ports. The URLs are derived from the
// request, so a reverse proxy prefix and TLS termination both survive.
func (g *Server) apiGuide(rw http.ResponseWriter, r *http.Request) {
	scheme := "ws"
	if r.TLS != nil || forwardedHTTPS(r) {
		scheme = "wss"
	}
	wsURL := scheme + "://" + r.Host + transport.ClientWSPath
	token := ""
	if g.cfg.Token != "" {
		token = " --token YOUR_TOKEN"
	}
	writeJSON(rw, http.StatusOK, map[string]any{
		"ws_url":    wsURL,
		"auth":      g.cfg.Token != "",
		"version":   protocol.Version,
		"engines":   len(g.Engines()),
		"admin":     g.AdminProtected(),
		"downloads": listDownloads(),
		// Client shell: stdio-uci socket for the GUI, ws-ucinet plug toward us.
		"client_cmd":  "./uci_shell --addr " + wsURL + token,
		"client_init": "./uci_shell init --addr " + wsURL + token,
		// Compute shell: ws-ucinet socket toward us, stdio-uci plug into a
		// local engine.
		"compute_cmd":  "./uci_shell --addr " + wsURL + " --mode server --engine-path ENGINE_PATH" + token,
		"compute_init": "./uci_shell init --addr " + wsURL + " --mode server --engine-path ENGINE_PATH" + token,
	})
}
