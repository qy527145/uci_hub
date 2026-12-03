// Admin API: runtime management of backends and policy, persisted to a state
// file so the console's changes survive restarts. Billing and multi-tenant
// endpoints are deliberately stubbed (reserved for stage 7).
package gateway

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"time"

	"uci_hub/internal/protocol"
	"uci_hub/internal/transport"
)

// AdminConfig is the persisted admin state.
type AdminConfig struct {
	Backends []BackendConfig `json:"backends"`
	Policy   PolicyConfig    `json:"policy"`
	Engine   *EngineConfig   `json:"engine,omitempty"`
	// Disabled is set when the operator switched the console's local-engine
	// toggle off. Engine then holds the config to restore (including the
	// remembered Path), so no re-configuration is needed on switch-on.
	Disabled bool `json:"engine_disabled,omitempty"`
	// ProviderState remembers which provider nodes the operator switched off.
	// Provider backends themselves vanish when their last link closes, and
	// capacity is declared by the compute side, so only the on/off choice is
	// the hub's to persist.
	ProviderState map[string]bool `json:"provider_disabled,omitempty"`
}

// loadState merges a previously saved state file into the config.
func (g *Server) loadState(path string) {
	g.stateFile = path
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var st AdminConfig
	if err := json.Unmarshal(data, &st); err != nil {
		g.log.Warn("gateway: bad state file, ignoring", "err", err)
		return
	}
	if len(st.Backends) > 0 {
		remotes := make([]*Backend, 0, len(st.Backends))
		for _, bc := range st.Backends {
			if bc.Addr == "" || bc.Addr == "local" {
				continue
			}
			remotes = append(remotes, newBackend(bc))
		}
		g.mu.Lock()
		g.backends = remotes
		g.mu.Unlock()
	}
	if st.Policy.Scheduler != "" {
		g.cfg.Policy.Scheduler = st.Policy.Scheduler
	}
	if st.Policy.Allocation != "" {
		g.cfg.Policy.Allocation = st.Policy.Allocation
	}
	if st.Policy.Lifecycle != "" {
		g.cfg.Policy.Lifecycle = st.Policy.Lifecycle
	}
	if st.Policy.ResumeWindow > 0 {
		g.cfg.Policy.ResumeWindow = st.Policy.ResumeWindow
	}
	if st.Policy.QueueTimeout > 0 {
		g.cfg.Policy.QueueTimeout = st.Policy.QueueTimeout
	}
	if st.Policy.ShellPath != "" {
		g.cfg.Policy.ShellPath = st.Policy.ShellPath
	}
	if st.Policy.MaxHops > 0 {
		g.cfg.Policy.MaxHops = st.Policy.MaxHops
	}
	if st.Engine != nil && st.Disabled {
		// Keep the remembered config around, but do not spawn it.
		engine := *st.Engine
		g.mu.Lock()
		g.engine, g.local = engine, nil
		g.mu.Unlock()
	} else if st.Engine != nil {
		engine := *st.Engine
		if err := engine.normalize(); err != nil {
			g.log.Warn("gateway: bad engine in state file, keeping config", "err", err)
		} else {
			engine.LastPath = ""
			g.mu.Lock()
			g.rebuildLocalLocked(engine)
			g.mu.Unlock()
		}
	}
	if st.ProviderState != nil {
		g.mu.Lock()
		g.providerState = st.ProviderState
		g.mu.Unlock()
	}
	if sched, err := NewScheduler(g.cfg.Policy.Scheduler); err == nil {
		g.sched = sched
	}
}

// saveState persists the current admin-visible config. The synthetic local
// backend and inbound provider links are deliberately excluded: both are
// derived from live state and must not be resurrected after a restart.
func (g *Server) saveState() {
	if g.stateFile == "" {
		return
	}
	g.mu.Lock()
	st := AdminConfig{
		Backends:      make([]BackendConfig, 0, len(g.backends)),
		Policy:        g.cfg.Policy,
		ProviderState: make(map[string]bool, len(g.providerState)),
	}
	for node, off := range g.providerState {
		if off {
			st.ProviderState[node] = true
		}
	}
	for _, b := range g.backends {
		if b.Local() || b.Provider() {
			continue
		}
		st.Backends = append(st.Backends, b.cfg)
	}
	// A switched-off engine is saved together with the path to restore (the
	// toggle clears Path but keeps LastPath), so a restart neither spawns it
	// nor loses the operator's setup.
	if g.engine.Enabled() || g.engine.LastPath != "" {
		engine := g.engine
		st.Engine = &engine
		st.Disabled = g.engine.LastPath != ""
	}
	g.mu.Unlock()
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return
	}
	tmp := g.stateFile + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		g.log.Warn("gateway: save state failed", "err", err)
		return
	}
	_ = os.Rename(tmp, g.stateFile)
}

// AddBackend registers a new compute backend at runtime.
func (g *Server) AddBackend(cfg BackendConfig) error {
	if cfg.Addr == "" {
		return errors.New("addr is required")
	}
	if cfg.Addr == "local" {
		return errors.New("addr \"local\" is reserved for the local engine")
	}
	removed := false
	g.mu.Lock()
	for _, b := range g.backends {
		if b.cfg.Addr == cfg.Addr {
			if b.provider {
				g.mu.Unlock()
				return errors.New("addr is used by an inbound provider node; use a different addr")
			}
			g.mu.Unlock()
			return errors.New("backend already exists")
		}
	}
	if !removed {
		g.backends = append(g.backends, newBackend(cfg))
	}
	g.mu.Unlock()
	g.saveState()
	return nil
}

// RemoveBackend drops a backend; sessions already bound to it are left alone
// (they fail over naturally when it goes away).
func (g *Server) RemoveBackend(addr string) error {
	found := false
	g.mu.Lock()
	for i, b := range g.backends {
		if b.cfg.Addr == addr {
			if b.local {
				g.mu.Unlock()
				return errors.New("the local engine is disabled by clearing engine.path")
			}
			g.backends = append(g.backends[:i], g.backends[i+1:]...)
			found = true
			break
		}
	}
	g.mu.Unlock()
	if !found {
		return errors.New("backend not found")
	}
	g.saveState()
	return nil
}

// SetBackendDisabled switches one backend on or off at runtime. Local engines
// go through SetEngine (the engine config is what carries the off state); a
// provider node's choice is remembered so a reconnect respects it.
func (g *Server) SetBackendDisabled(addr string, disabled bool) error {
	g.mu.Lock()
	var target *Backend
	for _, b := range g.backends {
		if b.cfg.Addr == addr {
			target = b
			break
		}
	}
	if target != nil && target.Local() {
		g.mu.Unlock()
		return errors.New("the local engine is switched from its engine config")
	}
	if target != nil && target.provider {
		if disabled {
			g.providerState[target.nodeID] = true
		} else {
			delete(g.providerState, target.nodeID)
		}
	}
	g.mu.Unlock()
	if target == nil {
		return errors.New("backend not found")
	}
	target.SetDisabled(disabled)
	g.saveState()
	return nil
}

// SetEngine enables, updates or disables the local engine at runtime. Existing
// sessions keep the engine they are already bound to; new sessions use the new
// configuration.
func (g *Server) SetEngine(cfg EngineConfig) error {
	if err := cfg.normalize(); err != nil {
		return err
	}
	g.mu.Lock()
	g.rebuildLocalLocked(cfg)
	g.mu.Unlock()
	g.saveState()
	return nil
}

// SetPolicy hot-swaps the scheduling policy and rebuilds the scheduler.
func (g *Server) SetPolicy(p PolicyConfig) error {
	if p.Scheduler != "" {
		if _, err := NewScheduler(p.Scheduler); err != nil {
			return err
		}
	}
	g.mu.Lock()
	if p.Lifecycle != "" {
		g.cfg.Policy.Lifecycle = p.Lifecycle
	}
	if p.Allocation != "" {
		g.cfg.Policy.Allocation = p.Allocation
	}
	if p.Scheduler != "" {
		g.cfg.Policy.Scheduler = p.Scheduler
	}
	if p.ResumeWindow > 0 {
		g.cfg.Policy.ResumeWindow = p.ResumeWindow
	}
	if p.QueueTimeout > 0 {
		g.cfg.Policy.QueueTimeout = p.QueueTimeout
	}
	if p.ShellPath != "" {
		g.cfg.Policy.ShellPath = p.ShellPath
	}
	if p.MaxHops > 0 {
		g.cfg.Policy.MaxHops = p.MaxHops
	}
	if p.HealthInterval > 0 {
		g.cfg.Policy.HealthInterval = p.HealthInterval
	}
	g.mu.Unlock()
	if p.Scheduler != "" {
		if sched, err := NewScheduler(p.Scheduler); err == nil {
			g.mu.Lock()
			g.sched = sched
			g.mu.Unlock()
		}
	}
	g.saveState()
	return nil
}

// CurrentPolicy returns the effective policy.
func (g *Server) CurrentPolicy() PolicyConfig {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cfg.Policy
}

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
	mux.HandleFunc("/api/status", wrap(g.apiStatus))
	mux.HandleFunc("/api/backends", wrap(g.apiBackends))
	mux.HandleFunc("/api/engine", wrap(g.apiEngine))
	mux.HandleFunc("/api/policy", wrap(g.apiPolicy))
	mux.HandleFunc("/api/guide", wrap(g.apiGuide))
	mux.HandleFunc("/api/server-guide", wrap(g.apiServerGuide))
	mux.HandleFunc("/api/backends/probe", wrap(g.apiProbeBackend))
	mux.HandleFunc("/api/billing", wrap(g.apiBilling))
	mux.HandleFunc("/api/tenants", wrap(g.apiTenants))
}

func writeJSON(rw http.ResponseWriter, code int, v any) {
	rw.Header().Set("Content-Type", "application/json")
	rw.WriteHeader(code)
	_ = json.NewEncoder(rw).Encode(v)
}

func (g *Server) apiStatus(rw http.ResponseWriter, r *http.Request) {
	writeJSON(rw, http.StatusOK, g.statusSnapshot())
}

// apiEngine reads or replaces the local engine configuration. Token
// enforcement (when a token is configured) happens in the route wrapper; a
// tokenless Gateway lets the console manage the engine freely, which is what
// the operator chose by leaving [engine] path in their own config file.
func (g *Server) apiEngine(rw http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(rw, http.StatusOK, g.LocalEngine())
	case http.MethodPut:
		var cfg EngineConfig
		if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
			writeJSON(rw, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if err := g.SetEngine(cfg); err != nil {
			writeJSON(rw, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(rw, http.StatusOK, g.LocalEngine())
	default:
		writeJSON(rw, http.StatusMethodNotAllowed, nil)
	}
}

func (g *Server) apiBackends(rw http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		g.mu.Lock()
		list := make([]BackendStatus, 0, len(g.backends))
		for _, b := range g.backends {
			healthy, lastProbe, lastErr := b.HealthState()

			entry := BackendStatus{
				Addr:        b.Addr(),
				Name:        b.Name(),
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
			list = append(list, entry)
		}
		g.mu.Unlock()
		writeJSON(rw, http.StatusOK, list)
	case http.MethodPost:
		var cfg BackendConfig
		if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
			writeJSON(rw, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if err := g.AddBackend(cfg); err != nil {
			writeJSON(rw, http.StatusConflict, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(rw, http.StatusCreated, cfg)
	case http.MethodPatch:
		addr := r.URL.Query().Get("addr")
		var body struct {
			Disabled bool `json:"disabled"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(rw, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if err := g.SetBackendDisabled(addr, body.Disabled); err != nil {
			writeJSON(rw, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(rw, http.StatusOK, map[string]any{"addr": addr, "disabled": body.Disabled})
	case http.MethodDelete:
		addr := r.URL.Query().Get("addr")
		if err := g.RemoveBackend(addr); err != nil {
			writeJSON(rw, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(rw, http.StatusOK, map[string]string{"removed": addr})
	default:
		writeJSON(rw, http.StatusMethodNotAllowed, nil)
	}
}

func (g *Server) apiPolicy(rw http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		p := g.CurrentPolicy()
		writeJSON(rw, http.StatusOK, map[string]any{
			"lifecycle":       p.Lifecycle,
			"allocation":      p.Allocation,
			"scheduler":       p.Scheduler,
			"resume_window":   p.ResumeWindow,
			"queue_timeout":   p.QueueTimeout,
			"max_hops":        p.MaxHops,
			"health_interval": p.HealthInterval,
			"shell_path":      p.ShellPath,
		})
	case http.MethodPut:
		var body struct {
			Lifecycle      string `json:"lifecycle"`
			Allocation     string `json:"allocation"`
			Scheduler      string `json:"scheduler"`
			ResumeWindow   int64  `json:"resume_window"`
			QueueTimeout   int64  `json:"queue_timeout"`
			MaxHops        int    `json:"max_hops"`
			HealthInterval int64  `json:"health_interval"`
			ShellPath      string `json:"shell_path"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(rw, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if err := g.SetPolicy(PolicyConfig{
			Lifecycle:      body.Lifecycle,
			Allocation:     body.Allocation,
			Scheduler:      body.Scheduler,
			ResumeWindow:   body.ResumeWindow,
			QueueTimeout:   body.QueueTimeout,
			MaxHops:        body.MaxHops,
			HealthInterval: body.HealthInterval,
			ShellPath:      body.ShellPath,
		}); err != nil {
			writeJSON(rw, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		p := g.CurrentPolicy()
		writeJSON(rw, http.StatusOK, map[string]any{
			"lifecycle":       p.Lifecycle,
			"allocation":      p.Allocation,
			"scheduler":       p.Scheduler,
			"resume_window":   p.ResumeWindow,
			"queue_timeout":   p.QueueTimeout,
			"max_hops":        p.MaxHops,
			"health_interval": p.HealthInterval,
			"shell_path":      p.ShellPath,
		})
	default:
		writeJSON(rw, http.StatusMethodNotAllowed, nil)
	}
}

// apiGuide returns what the client-onboarding page needs.
func (g *Server) apiGuide(rw http.ResponseWriter, r *http.Request) {
	scheme := "ws"
	if r.TLS != nil {
		scheme = "wss"
	}
	host := r.Host
	wsURL := scheme + "://" + host + transport.ClientWSPath
	engine := g.LocalEngine()
	writeJSON(rw, http.StatusOK, map[string]any{
		"ws_url":      wsURL,
		"auth":        g.cfg.Token != "",
		"engine_path": engine.Path,
		"shell_cmds": map[string]string{
			"macos":   "./uci_shell --addr " + wsURL,
			"linux":   "./uci_shell --addr " + wsURL,
			"windows": "uci_shell.exe --addr " + wsURL,
		},
		// init writes shell.toml beside the binary; the GUI can then load the
		// binary with no arguments. Token is left as a placeholder, as it is
		// in the other guide commands.
		"init_cmd":     "./uci_shell init --addr " + wsURL + tokenPlaceholder(g.cfg.Token),
		"run_cmd":      "./uci_shell",
		"version":      protocolVersion(),
		"downloads":    listDownloads("uci_shell"),
		"reservations": []string{"billing", "tenants"},
	})
}

// tokenPlaceholder returns " --token YOUR_TOKEN" when the gateway requires a
// bearer token, and "" otherwise.
func tokenPlaceholder(token string) string {
	if token == "" {
		return ""
	}
	return " --token YOUR_TOKEN"
}

// apiServerGuide returns everything needed to attach another machine to this
// Gateway as compute. The compute machine dials in and declares Role
// "provider"; the hub never dials it, so no address has to be advertised and
// no registration endpoint exists.
func (g *Server) apiServerGuide(rw http.ResponseWriter, r *http.Request) {
	wsScheme := "ws"
	if r.TLS != nil {
		wsScheme = "wss"
	}
	wsURL := wsScheme + "://" + r.Host + transport.ClientWSPath
	token := g.cfg.Token
	tokenFlag := ""
	tokenLine := ""
	if token != "" {
		tokenFlag = " --upstream-token " + token
		tokenLine = "token = \"" + token + "\"\n"
	}

	// Two routes to the same state: one command that runs right away, or an
	// init that writes gateway.toml (so restarts and services keep the
	// settings) followed by a bare launch. MAX_SESSIONS is the number of
	// links the compute machine will keep open.
	flags := " --upstream " + wsURL + " --upstream-mode provider" +
		" --engine-path ENGINE_PATH --engine-max MAX_SESSIONS"
	launchCmd := "./uci_gateway" + flags + tokenFlag
	initCmd := "./uci_gateway init" + flags + tokenFlag
	configTOML := "[engine]\nname = \"ENGINE_NAME\"\npath = \"ENGINE_PATH\"\nmax_sessions = MAX_SESSIONS\n\n" +
		"[upstream]\nurl = \"" + wsURL + "\"\nmode = \"provider\"\n" + tokenLine
	installCmd := "GATEWAY_BIN=./uci_gateway ENGINE_PATH=/opt/pikafish ENGINE_NAME=pikafish" +
		" UPSTREAM_URL=" + wsURL
	if token != "" {
		installCmd += " UPSTREAM_TOKEN=" + token
	}
	installCmd += " sh scripts/install-gateway.sh"

	writeJSON(rw, http.StatusOK, map[string]any{
		"ws_url":      wsURL,
		"auth":        token != "",
		"launch_cmd":  launchCmd,
		"init_cmd":    initCmd,
		"run_cmd":     "./uci_gateway",
		"config_toml": configTOML,
		"install_cmd": installCmd,
		"slots":       g.desiredSlots(),
		"version":     protocolVersion(),
		"downloads":   listDownloads("uci_gateway"),
	})
}

// apiProbeBackend runs one explicit health probe and reports the result.
func (g *Server) apiProbeBackend(rw http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(rw, http.StatusMethodNotAllowed, nil)
		return
	}
	addr := r.URL.Query().Get("addr")
	if addr == "" {
		writeJSON(rw, http.StatusBadRequest, map[string]string{"error": "addr is required"})
		return
	}
	if err := g.ProbeBackendNow(r.Context(), addr); err != nil {
		writeJSON(rw, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(rw, http.StatusOK, map[string]string{"probed": addr})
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

func (g *Server) apiBilling(rw http.ResponseWriter, r *http.Request) {
	// Reserved for stage 7: usage is metered per session (see billing.go) but
	// no tenant ledger or invoicing exists yet.
	writeJSON(rw, http.StatusOK, map[string]any{
		"enabled":  g.cfg.Billing.Enabled,
		"metering": g.cfg.Billing.Metering,
		"ledger":   nil, // reserved: per-tenant accounting
		"plans":    nil, // reserved: pricing plans
	})
}

func (g *Server) apiTenants(rw http.ResponseWriter, r *http.Request) {
	// Reserved for stage 7: single-tenant today; the endpoint shape is fixed
	// so the console can grow into it without breaking clients.
	writeJSON(rw, http.StatusOK, map[string]any{
		"enabled": false,
		"tenants": []map[string]any{},
		"quota":   nil, // reserved: per-tenant session/time quotas
	})
}

// protocolVersion avoids an import cycle in this file's imports.
func protocolVersion() string { return protocol.Version }

var _ = time.Second
