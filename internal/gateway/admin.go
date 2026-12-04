// Admin API: the engine configuration, the inbound provider list, and the
// onboarding guide. Everything here is read-or-toggle; there is no backend
// registry because the Gateway never dials anybody.
package gateway

import (
	"encoding/json"
	"net/http"

	"uci_hub/internal/protocol"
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

// apiGuide returns the facts the onboarding page needs. It deliberately does
// not build URLs: behind a reverse proxy the Gateway cannot see the public
// scheme, host or mount prefix (the proxy strips it), so any absolute address
// invented here would be wrong. The browser composes ws(s)://host<prefix>/uci_net
// from the address bar, and non-browser consumers should do the same from the
// URL they called.
func (g *Server) apiGuide(rw http.ResponseWriter, r *http.Request) {
	writeJSON(rw, http.StatusOK, map[string]any{
		"auth":      g.cfg.Token != "",
		"version":   protocol.Version,
		"engines":   len(g.Engines()),
		"admin":     g.AdminProtected(),
		"downloads": listDownloads(),
	})
}
