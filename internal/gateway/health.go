package gateway

import (
	"context"
	"sync"
	"time"

	"uci_hub/internal/remote"
	"uci_hub/internal/transport"
)

// Active health probing, for statically configured backends only. A provider
// link proves itself by staying open, so it never shows up here; a static
// [[backends]] entry is just an address, and an address can go stale. Probes
// close that gap with a plain WS handshake: HELLO / WELCOME / CLOSE. The peer's
// session handler only spawns an engine on the first UCI command, so a probe
// costs no engine and no session slot.
func (g *Server) healthLoop(ctx context.Context) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	g.ProbeAll(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-g.closeCh:
			return
		case <-ticker.C:
			g.ProbeAll(ctx)
		}
	}
}

// ProbeAll probes every remote backend whose last probe is older than the
// policy interval. It blocks until all probes finish; tests call it directly.
func (g *Server) ProbeAll(ctx context.Context) {
	interval := time.Duration(g.CurrentPolicy().HealthInterval) * time.Second
	if interval <= 0 {
		interval = 15 * time.Second
	}

	g.mu.Lock()
	due := make([]*Backend, 0, len(g.backends))
	for _, b := range g.backends {
		if b.NeedsProbe(interval) {
			due = append(due, b)
		}
	}
	g.mu.Unlock()

	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for _, b := range due {
		wg.Add(1)
		sem <- struct{}{}
		go func(b *Backend) {
			defer wg.Done()
			defer func() { <-sem }()
			g.probeBackend(ctx, b)
		}(b)
	}
	wg.Wait()
}

func (g *Server) probeBackend(ctx context.Context, b *Backend) {
	pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	client, err := remote.Dial(pctx, transport.WS{}, b.cfg.Addr, remote.Config{
		Client:       "probe",
		Token:        b.cfg.Token,
		DialTimeout:  5 * time.Second,
		PingInterval: 30 * time.Second,
		IdleTimeout:  60 * time.Second,
	})
	if err != nil {
		b.MarkProbe(false, err)
		g.log.Debug("gateway: backend probe failed", "addr", b.cfg.Addr, "err", err)
		return
	}
	b.SetAdvertised(client.Capacity(), client.EngineType())
	_ = client.Close()
	b.MarkProbe(true, nil)
}

// ProbeBackendNow probes one backend and returns its resulting health. Used by
// the admin API for an explicit "test now" action.
func (g *Server) ProbeBackendNow(ctx context.Context, addr string) error {
	g.mu.Lock()
	var target *Backend
	for _, b := range g.backends {
		if b.cfg.Addr == addr {
			target = b
			break
		}
	}
	g.mu.Unlock()
	if target == nil {
		return errBackendNotFound
	}
	g.probeBackend(ctx, target)
	if !target.Healthy() {
		_, _, lastErr := target.HealthState()
		if lastErr != "" {
			return &probeError{lastErr}
		}
		return errBackendUnhealthy
	}
	return nil
}
