// Persisted admin state: the operator's on/off choice per inbound provider
// node. Engine definitions live in the config file and are written back through
// the persist callback, so there is exactly one source of truth for them.
package hub

import (
	"encoding/json"
	"os"
)

type adminState struct {
	// Providers remembers which compute nodes the operator switched off.
	// The session limit is declared by the compute side, so only the switch is ours.
	Providers map[string]bool `json:"providers_disabled,omitempty"`
}

// loadState merges a previously saved state file into the config.
func (g *Server) loadState(path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var st adminState
	if err := json.Unmarshal(data, &st); err != nil {
		g.log.Warn("hub: bad state file, ignoring", "path", path, "err", err)
		return
	}
	if len(st.Providers) > 0 {
		g.mu.Lock()
		for node, off := range st.Providers {
			if off {
				g.nodesOff[node] = true
				if p := g.providers[node]; p != nil {
					p.disabled = true
				}
			}
		}
		g.mu.Unlock()
	}
}

// saveState persists the provider switches. Live links and sessions are
// deliberately excluded: they must not be resurrected after a restart.
func (g *Server) saveState() {
	if g.stateFile == "" {
		return
	}
	g.mu.Lock()
	st := adminState{Providers: map[string]bool{}}
	for node, off := range g.nodesOff {
		if off {
			st.Providers[node] = true
		}
	}
	g.mu.Unlock()

	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return
	}
	tmp := g.stateFile + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		g.log.Warn("hub: save state failed", "path", g.stateFile, "err", err)
		return
	}
	_ = os.Rename(tmp, g.stateFile)
}

// SetEngines replaces the local engine list. Existing sessions keep the process
// they are bound to; new sessions use the new list. The change is written back
// to the config file when a persist callback is installed.
func (g *Server) SetEngines(list []EngineConfig) error {
	engines, err := normalizeEngines(list, g.cfg.BaseDir)
	if err != nil {
		return err
	}
	for i := range engines {
		if engines[i].Path != "" && engines[i].MaxSessions <= 0 {
			engines[i].MaxSessions = 4
		}
	}

	g.mu.Lock()
	g.engines = engines
	g.cfg.Engines = engines
	// Forget load counters for engines that no longer exist. A removed engine
	// may still have sessions; their release callback just decrements a value
	// nobody reads any more.
	keep := make(map[string]bool, len(engines))
	for _, e := range engines {
		keep[e.ID] = true
	}
	for id := range g.loads {
		if !keep[id] {
			delete(g.loads, id)
		}
	}
	persist := g.persist
	cfg := g.cfg
	cfg.Engines = append([]EngineConfig(nil), engines...)
	g.mu.Unlock()

	if persist != nil {
		persist(cfg)
	}
	return nil
}
