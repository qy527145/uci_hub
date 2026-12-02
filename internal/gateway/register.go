// Registration: a Gateway can announce itself as compute to an upstream
// Gateway, and an upstream can accept those announcements. Registration is a
// lease, not a handshake — the upstream only trusts an entry while it keeps
// hearing from it. It never replaces health checking; it supplies the address
// and capacity that health checking would otherwise need to discover.
package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"uci_hub/internal/protocol"
)

const (
	defaultRegistrationTTL = 60 * time.Second
	minRegistrationTTL     = 10 * time.Second
	maxRegistrationTTL     = 600 * time.Second
)

// registrationLoop keeps this Gateway registered with its upstream. Failures
// are logged and retried; local serving is never blocked or degraded.
func (g *Server) registrationLoop(ctx context.Context) {
	up := g.cfg.Upstream
	if up.URL == "" {
		return
	}
	if up.Interval <= 0 {
		up.Interval = 15 * time.Second
	}
	addr := up.AdvertiseAddr
	if addr == "" {
		// Use the bound address, not the configured one: a listen port of 0
		// would otherwise advertise an unusable ":0".
		addr = defaultAdvertiseAddr(g.Addr())
	}
	ttl := 3 * up.Interval
	if ttl < defaultRegistrationTTL {
		ttl = defaultRegistrationTTL
	}

	send := func() {
		engine := g.LocalEngine()
		reg := Registration{
			Addr:       addr,
			EngineType: engine.Type,
			Capacity:   engine.MaxSessions,
			Version:    protocol.Version,
			TTLSeconds: int(ttl / time.Second),
			Token:      g.cfg.Token,
		}
		if !engine.Enabled() && len(g.statusBackends()) == 0 {
			g.log.Warn("gateway: registered upstream but exposes no compute")
		}
		if err := postRegistration(ctx, up, reg); err != nil {
			g.log.Debug("gateway: register upstream failed", "upstream", up.URL, "err", err)
			return
		}
		g.log.Debug("gateway: registered upstream", "upstream", up.URL, "addr", addr)
	}

	send()
	ticker := time.NewTicker(up.Interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-g.closeCh:
			return
		case <-ticker.C:
			send()
		}
	}
}

func (g *Server) statusBackends() []*Backend {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]*Backend, 0, len(g.backends))
	for _, b := range g.backends {
		if !b.local {
			out = append(out, b)
		}
	}
	return out
}

func postRegistration(ctx context.Context, up UpstreamConfig, reg Registration) error {
	u := up.URL
	switch {
	case strings.HasPrefix(u, "wss://"):
		u = "https://" + strings.TrimPrefix(u, "wss://")
	case strings.HasPrefix(u, "ws://"):
		u = "http://" + strings.TrimPrefix(u, "ws://")
	case !strings.Contains(u, "://"):
		u = "http://" + u
	}
	u = strings.TrimRight(u, "/") + "/api/register"
	body, err := json.Marshal(reg)
	if err != nil {
		return err
	}
	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if up.Token != "" {
		req.Header.Set("Authorization", "Bearer "+up.Token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return errors.New("upstream returned " + resp.Status)
	}
	return nil
}

// apiRegister accepts one lease renewal or first announcement.
func (g *Server) apiRegister(rw http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(rw, http.StatusMethodNotAllowed, nil)
		return
	}
	var reg Registration
	if err := json.NewDecoder(r.Body).Decode(&reg); err != nil {
		writeJSON(rw, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := g.UpsertRegistration(reg); err != nil {
		writeJSON(rw, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(rw, http.StatusOK, map[string]string{"registered": reg.Addr})
}

// UpsertRegistration creates or refreshes a dynamic backend.
func (g *Server) UpsertRegistration(reg Registration) error {
	if reg.Addr == "" {
		return errors.New("addr is required")
	}
	if reg.Addr == "local" {
		return errors.New("addr \"local\" is reserved")
	}
	if reg.Capacity < 0 {
		return errors.New("capacity cannot be negative")
	}
	ttl := time.Duration(reg.TTLSeconds) * time.Second
	if ttl <= 0 {
		ttl = defaultRegistrationTTL
	}
	if ttl < minRegistrationTTL {
		ttl = minRegistrationTTL
	}
	if ttl > maxRegistrationTTL {
		ttl = maxRegistrationTTL
	}

	now := time.Now()
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, b := range g.backends {
		if b.local || b.cfg.Addr != reg.Addr {
			continue
		}
		if !b.dynamic {
			return errors.New("backend is statically configured")
		}
		b.cfg.EngineType = reg.EngineType
		b.cfg.MaxSessions = reg.Capacity
		b.cfg.Token = reg.Token
		b.lastSeen = now
		b.expires = now.Add(ttl)
		return nil
	}
	b := newBackend(BackendConfig{
		Addr:        reg.Addr,
		EngineType:  reg.EngineType,
		MaxSessions: reg.Capacity,
		Token:       reg.Token,
	})
	b.dynamic = true
	b.lastSeen = now
	b.expires = now.Add(ttl)
	g.backends = append(g.backends, b)
	g.log.Info("gateway: backend registered", "addr", reg.Addr, "engine_type", reg.EngineType, "capacity", reg.Capacity, "ttl", ttl)
	return nil
}

// sweepRegistrations drops dynamic backends whose lease expired. Sessions
// already bound to one are not interrupted; they fail over as usual.
func (g *Server) sweepRegistrations() {
	now := time.Now()
	g.mu.Lock()
	defer g.mu.Unlock()
	kept := g.backends[:0]
	for _, b := range g.backends {
		if b.dynamic && !b.expires.IsZero() && now.After(b.expires) {
			g.log.Info("gateway: registration expired", "addr", b.cfg.Addr)
			continue
		}
		kept = append(kept, b)
	}
	g.backends = kept
}

func (g *Server) sweepLoop(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-g.closeCh:
			return
		case <-ticker.C:
			g.sweepRegistrations()
		}
	}
}

// defaultAdvertiseAddr turns a listen address into an address an upstream can
// dial: wildcard hosts are replaced by the first non-loopback IPv4.
func defaultAdvertiseAddr(listen string) string {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return listen
	}
	if host != "" && host != "0.0.0.0" && host != "::" {
		return listen
	}
	addrs, err := net.InterfaceAddrs()
	if err == nil {
		for _, a := range addrs {
			ipnet, ok := a.(*net.IPNet)
			if !ok || ipnet.IP.IsLoopback() {
				continue
			}
			if v4 := ipnet.IP.To4(); v4 != nil {
				return net.JoinHostPort(v4.String(), port)
			}
		}
	}
	return net.JoinHostPort("127.0.0.1", port)
}
