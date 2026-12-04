package hub

import (
	"sync"

	"uci_hub/internal/link"
)

// provider is the hub's view of one compute machine that dialed in. A provider
// announces its session limit once; each connection is one session, so the
// machine keeps `maxSessions` links parked and the hub takes them one at a time.
//
// A parked link is the registration, its liveness is the health check, and
// closing it removes those sessions. Nothing is dialed back.
type provider struct {
	nodeID   string
	disabled bool // operator switch; guarded by Server.mu

	mu          sync.Mutex
	maxSessions int
	load        int
	parked      []*link.Link
}

func newProvider(nodeID string, maxSessions int) *provider {
	if maxSessions <= 0 {
		maxSessions = 1
	}
	if maxSessions > 256 {
		maxSessions = 256
	}
	return &provider{nodeID: nodeID, maxSessions: maxSessions}
}

// take pops one live parked link and counts it as in use. Dead links found on
// the way are closed.
func (p *provider) take() *link.Link {
	p.mu.Lock()
	defer p.mu.Unlock()
	for len(p.parked) > 0 {
		l := p.parked[0]
		p.parked = p.parked[1:]
		if l.Alive() {
			p.load++
			return l
		}
		_ = l.Close()
	}
	return nil
}

// release returns a slot after a session ends.
func (p *provider) release() {
	p.mu.Lock()
	if p.load > 0 {
		p.load--
	}
	p.mu.Unlock()
}

// add parks one negotiated link. It reports false when the pool is full.
func (p *provider) add(l *link.Link) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.parked) >= p.maxSessions {
		return false
	}
	p.parked = append(p.parked, l)
	return true
}

// remove drops a parked link the moment its connection ends. Without it a dead
// link stayed in the pool and the console kept offering a machine that had
// already gone.
func (p *provider) remove(l *link.Link) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for i, x := range p.parked {
		if x == l {
			p.parked = append(p.parked[:i], p.parked[i+1:]...)
			return
		}
	}
}

// parkedCount returns how many unused links wait.
func (p *provider) parkedCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.parked)
}

// loadCount returns how many links are serving sessions.
func (p *provider) loadCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.load
}

// limit returns the announced session limit, which can grow when a machine
// reconnects with a larger one.
func (p *provider) limit() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.maxSessions
}

// grow raises the session limit; the pool slice has no fixed size, so this
// takes effect for the links that follow.
func (p *provider) grow(n int) {
	p.mu.Lock()
	if n > p.maxSessions {
		p.maxSessions = n
	}
	p.mu.Unlock()
}

// idle reports whether nothing is parked or running, i.e. the machine is gone.
func (p *provider) idle() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.parked) == 0 && p.load == 0
}

// drain removes every parked link, for shutdown.
func (p *provider) drain() []*link.Link {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := p.parked
	p.parked = nil
	return out
}

// serveProvider records one inbound provider link and keeps it alive until the
// peer goes away. The link's lifetime is the slot's lifetime: when it ends,
// whether by CLOSE, a read error or a missed heartbeat, the slot leaves the
// pool in the same breath, so status never advertises a machine that is gone.
func (g *Server) serveProvider(l *link.Link) {
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		_ = l.Close()
		return
	}
	p := g.providers[l.NodeID()]
	if p == nil {
		p = newProvider(l.NodeID(), l.MaxSessions())
		p.disabled = g.nodesOff[l.NodeID()]
		g.providers[l.NodeID()] = p
		g.log.Info("hub: provider joined", "node", p.nodeID, "max_sessions", p.limit())
	} else {
		p.grow(l.MaxSessions())
	}
	g.mu.Unlock()

	if !p.add(l) {
		_ = l.Close()
		return
	}
	select {
	case <-g.closeCh:
		_ = l.Close()
	case <-l.Done():
	}
	p.remove(l)
	g.retireProvider(p)
}

// retireProvider forgets a provider once it has neither parked links nor a
// session in flight, so a machine that went away disappears from the console
// instead of lingering as an empty row.
func (g *Server) retireProvider(p *provider) {
	if !p.idle() {
		return
	}
	g.mu.Lock()
	if g.providers[p.nodeID] == p {
		delete(g.providers, p.nodeID)
		g.log.Info("hub: provider left", "node", p.nodeID)
	}
	g.mu.Unlock()
}

// setProviderDisabled flips the operator's on/off choice for one node. Parked
// links are kept, so switching it back on restores the node with no reconnect.
func (g *Server) setProviderDisabled(nodeID string, disabled bool) error {
	g.mu.Lock()
	p := g.providers[nodeID]
	if p == nil {
		g.mu.Unlock()
		return errProviderNotFound
	}
	p.disabled = disabled
	g.nodesOff[nodeID] = disabled
	g.mu.Unlock()
	g.saveState()
	return nil
}
