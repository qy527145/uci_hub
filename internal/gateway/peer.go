// Peer links: the compute side of the topology dials the hub.
//
// A hub is the only machine everyone can reach; compute machines and shells
// sit behind NAT. So the hub never dials a compute node — the compute node
// dials the hub, declares Role "provider" in HELLO, and parks N idle links
// that the hub can adopt one at a time. There is no registration lease and no
// advertised address: the link itself is the registration, its liveness is the
// health check, and closing it removes capacity.
package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"time"

	"uci_hub/internal/protocol"
	"uci_hub/internal/remote"
	"uci_hub/internal/transport"
)

// peerLoop keeps the configured number of provider links open to the hub.
// A link that dies is replaced; the pool never shrinks below the desired size
// unless the desired size drops.
func (g *Server) peerLoop(ctx context.Context) {
	if !g.cfg.Upstream.Enabled() {
		return
	}
	var mu = make(chan struct{}, 1) // 1 = unlocked
	mu <- struct{}{}
	live := 0
	unlock := func() { mu <- struct{}{} }
	lock := func() { <-mu }

	adjust := func() {
		want := g.desiredSlots()
		if want <= 0 {
			return
		}
		lock()
		for live < want {
			live++
			go func() {
				defer func() {
					lock()
					live--
					unlock()
				}()
				g.runProviderLink(ctx)
			}()
		}
		unlock()
	}

	adjust()
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-g.closeCh:
			return
		case <-ticker.C:
			adjust()
		}
	}
}

// desiredSlots is how many links this Gateway keeps open to its hub. It is the
// local engine's max_sessions: one link is one engine worth of capacity. A
// router with downstream backends relays them the same way.
func (g *Server) desiredSlots() int {
	engine := g.LocalEngine()
	if engine.Enabled() {
		if engine.MaxSessions > 0 {
			return engine.MaxSessions
		}
		return 4
	}
	g.mu.Lock()
	n := len(g.backends)
	g.mu.Unlock()
	if n > 0 {
		return 4
	}
	g.log.Warn("gateway: upstream configured but exposes no compute",
		"upstream", g.cfg.Upstream.URL)
	return 0
}

// runProviderLink dials the hub, serves exactly one slot, and reconnects when
// the link ends.
func (g *Server) runProviderLink(ctx context.Context) {
	up := g.cfg.Upstream
	backoff := up.Interval
	if backoff <= 0 {
		backoff = time.Second
	}
	if backoff > 30*time.Second {
		backoff = 30 * time.Second
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-g.closeCh:
			return
		default:
		}
		conn, err := g.dialProvider(ctx, up)
		if err != nil {
			g.log.Debug("gateway: provider link failed", "upstream", up.URL, "err", err)
			select {
			case <-ctx.Done():
				return
			case <-g.closeCh:
				return
			case <-time.After(backoff):
			}
			backoff *= 2
			if backoff > 30*time.Second {
				backoff = 30 * time.Second
			}
			continue
		}
		backoff = up.Interval
		if backoff <= 0 {
			backoff = time.Second
		}
		g.log.Info("gateway: provider link established", "upstream", up.URL, "node", g.nodeID())
		g.serveProviderSlot(ctx, conn)
	}
}

// dialProvider performs the HELLO/WELCOME/AUTH handshake with Role "provider".
func (g *Server) dialProvider(ctx context.Context, up UpstreamConfig) (transport.Conn, error) {
	dctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	conn, err := transport.WS{}.Dial(dctx, up.URL)
	if err != nil {
		return nil, err
	}
	engine := g.LocalEngine()
	hello := protocol.MustJSON(protocol.TypeHello, protocol.Hello{
		Version:    protocol.Version,
		Client:     "gateway",
		Role:       protocol.RoleProvider,
		NodeID:     g.nodeID(),
		EngineType: engine.Type,
		Capacity:   g.desiredSlots(),
	})
	_ = conn.SetReadDeadline(time.Now().Add(30 * time.Second))
	if err := conn.WriteMessage(hello); err != nil {
		_ = conn.Close()
		return nil, err
	}
	first, err := readPeerHandshake(conn)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	if first.Type == protocol.TypeError {
		_ = conn.Close()
		return nil, errors.New("upstream rejected provider: " + first.Error)
	}
	var welcome protocol.Welcome
	if err := first.Decode(&welcome); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if !protocol.CompatibleVersion(welcome.Version) {
		_ = conn.Close()
		return nil, fmt.Errorf("upstream speaks %q", welcome.Version)
	}
	if welcome.AuthRequired && up.Token == "" {
		_ = conn.Close()
		return nil, errors.New("upstream requires a token")
	}
	if up.Token != "" {
		auth := protocol.MustJSON(protocol.TypeAuth, protocol.Auth{Token: up.Token})
		auth.SessionID = welcome.SessionID
		if err := conn.WriteMessage(auth); err != nil {
			_ = conn.Close()
			return nil, err
		}
		resp, err := readPeerHandshake(conn)
		if err != nil {
			_ = conn.Close()
			return nil, err
		}
		if resp.Type == protocol.TypeAuthFail {
			_ = conn.Close()
			return nil, errors.New("upstream rejected token: " + resp.Error)
		}
		if resp.Type != protocol.TypeAuthOK {
			_ = conn.Close()
			return nil, fmt.Errorf("expected AUTH_OK, got %s", resp.Type)
		}
	}
	_ = conn.SetReadDeadline(time.Time{})
	return conn, nil
}

func readPeerHandshake(conn transport.Conn) (*protocol.Message, error) {
	for {
		m, err := conn.ReadMessage()
		if err != nil {
			return nil, err
		}
		switch m.Type {
		case protocol.TypePing:
			_ = conn.WriteMessage(&protocol.Message{Type: protocol.TypePong, Payload: m.Payload})
		case protocol.TypePong:
			continue
		default:
			return m, nil
		}
	}
}

// serveProviderSlot is the compute half of one link. It stays idle until the
// hub sends its first UCI command, then binds one of this Gateway's own
// backends (local engine, Shell_g or downstream Gateway) and forwards lines
// both ways. When the engine disappears the link is dropped, so the hub sees
// the failure and replays its snapshot on another slot.
func (g *Server) serveProviderSlot(ctx context.Context, conn transport.Conn) {
	defer conn.Close()
	go g.providerKeepalive(ctx, conn)

	var bs *backendSession
	defer func() {
		if bs != nil {
			bs.Close()
		}
	}()

	for {
		_ = conn.SetReadDeadline(time.Time{})
		m, err := conn.ReadMessage()
		if err != nil {
			return
		}
		switch m.Type {
		case protocol.TypePing:
			_ = conn.WriteMessage(&protocol.Message{Type: protocol.TypePong, Payload: m.Payload})
		case protocol.TypePong:
			continue
		case protocol.TypeClose:
			return
		case protocol.TypeUCIIn:
			line, err := m.Line()
			if err != nil {
				_ = sendError(conn, err.Error())
				continue
			}
			if bs == nil {
				opened, err := g.openBackend(context.Background(), g.LocalEngine().Type, 0, nil)
				if err != nil {
					_ = sendError(conn, "compute unavailable: "+err.Error())
					return
				}
				bs = opened
				go pumpProvider(bs.client, conn)
			}
			if err := bs.client.Send(line); err != nil {
				g.log.Debug("gateway: provider slot send failed", "err", err)
				return
			}
			if isQuit(line) {
				return
			}
		default:
			// Forward-compatible: ignore unknown control messages.
		}
	}
}

// pumpProvider pushes engine output back over the link, then closes the link
// when the engine ends so the hub fails over instead of waiting forever.
func pumpProvider(client clientConn, conn transport.Conn) {
	for line := range client.Lines() {
		if err := conn.WriteMessage(protocol.LineMessage(protocol.TypeUCIOut, "", 0, line)); err != nil {
			return
		}
	}
	_ = conn.Close()
}

// providerKeepalive writes a ping every 20s so the outbound NAT mapping stays
// open while the slot is idle. The hub does not have to answer: a successful
// write is enough to refresh the mapping, and the hub's read loop replies when
// it adopts the slot.
func (g *Server) providerKeepalive(ctx context.Context, conn transport.Conn) {
	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			_ = conn.Close()
			return
		case <-g.closeCh:
			_ = conn.Close()
			return
		case <-ticker.C:
			if err := conn.WriteMessage(&protocol.Message{
				Type:    protocol.TypePing,
				Payload: []byte(`"keepalive"`),
			}); err != nil {
				_ = conn.Close()
				return
			}
		}
	}
}

// acceptProvider records one inbound provider link. It returns true when the
// connection has been handed to a backend pool and must not be closed by the
// caller.
func (g *Server) acceptProvider(conn transport.Conn, hello protocol.Hello) bool {
	if hello.NodeID == "" {
		_ = sendError(conn, "provider HELLO requires node_id")
		return false
	}
	b := g.upsertProviderBackend(hello)
	if b == nil {
		return false
	}
	ep := remote.Adopt(conn)
	if !b.AddSlot(ep) {
		_ = ep.Close()
		return false
	}
	g.log.Info("gateway: provider slot attached",
		"node", hello.NodeID, "engine_type", hello.EngineType, "slots", b.SlotCount())
	return true
}

// upsertProviderBackend finds or creates the aggregate backend for a node. The
// first link a node opens fixes its engine type and capacity.
func (g *Server) upsertProviderBackend(hello protocol.Hello) *Backend {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return nil
	}
	for _, b := range g.backends {
		if b.provider && b.nodeID == hello.NodeID {
			b.pruneDeadSlots()
			return b
		}
	}
	b := newProviderBackend(hello.NodeID, hello.EngineType, hello.Capacity)
	g.backends = append(g.backends, b)
	g.log.Info("gateway: provider node joined",
		"node", hello.NodeID, "engine_type", hello.EngineType, "capacity", hello.Capacity)
	return b
}

// nodeID is the stable identity a provider announces. The hub aggregates every
// link with the same ID into one backend, so it must not change across
// restarts or reconnects.
func (g *Server) nodeID() string {
	if g.cfg.Upstream.NodeID != "" {
		return g.cfg.Upstream.NodeID
	}
	host, err := os.Hostname()
	if err != nil || host == "" {
		host = "gateway"
	}
	listen := g.cfg.Listen
	engine := g.LocalEngine()
	base := host + "|" + listen + "|" + engine.Type
	sum := sha256.Sum256([]byte(base))
	return host + "-" + hex.EncodeToString(sum[:4])
}

// closeProviderSlots drops every parked link; called from Server.Close.
func (g *Server) closeProviderSlots() {
	g.mu.Lock()
	var eps []*remote.Endpoint
	for _, b := range g.backends {
		if b.provider {
			eps = append(eps, b.drainSlots()...)
		}
	}
	g.mu.Unlock()
	for _, ep := range eps {
		_ = ep.Close()
	}
}
