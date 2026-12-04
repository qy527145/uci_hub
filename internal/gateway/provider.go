package gateway

import (
	"time"

	"uci_hub/internal/link"
)

// provider is the hub's view of one compute machine that dialed in. A provider
// announces a capacity once; each connection is one slot, so the machine keeps
// `capacity` links parked and the hub takes them one at a time.
//
// A parked link is the registration, its liveness is the health check, and
// closing it removes that capacity. Nothing is dialed back.
type provider struct {
	nodeID   string
	capacity int
	disabled bool
	load     int
	slots    chan *link.Link
}

func newProvider(nodeID string, capacity int) *provider {
	if capacity <= 0 {
		capacity = 1
	}
	if capacity > 256 {
		capacity = 256
	}
	return &provider{nodeID: nodeID, capacity: capacity, slots: make(chan *link.Link, capacity)}
}

// take pops one live parked link and counts it as in use. Dead links found on
// the way are closed.
func (p *provider) take() *link.Link {
	for {
		select {
		case l := <-p.slots:
			if l.Alive() {
				p.load++
				return l
			}
			_ = l.Close()
		default:
			return nil
		}
	}
}

// release returns a slot after a session ends.
func (p *provider) release() {
	if p.load > 0 {
		p.load--
	}
}

// add parks one negotiated link. It reports false when the pool is full.
func (p *provider) add(l *link.Link) bool {
	select {
	case p.slots <- l:
		return true
	default:
		return false
	}
}

// parked returns how many unused links wait.
func (p *provider) parked() int { return len(p.slots) }

// drain removes every parked link, for shutdown.
func (p *provider) drain() []*link.Link {
	var out []*link.Link
	for {
		select {
		case l := <-p.slots:
			out = append(out, l)
		default:
			return out
		}
	}
}

// serveProvider records one inbound provider link and keeps it alive until the
// peer goes away. The link's lifetime is the slot's lifetime.
func (g *Server) serveProvider(l *link.Link) {
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		_ = l.Close()
		return
	}
	p := g.providers[l.NodeID()]
	if p == nil {
		p = newProvider(l.NodeID(), l.Capacity())
		p.disabled = g.nodesOff[l.NodeID()]
		g.providers[l.NodeID()] = p
		g.log.Info("gateway: provider joined", "node", p.nodeID, "capacity", p.capacity)
	} else if l.Capacity() > p.capacity {
		// A machine that grew keeps the larger limit; the parked channel is
		// sized once, so this is advisory for status only.
		p.capacity = l.Capacity()
	}
	ok := p.add(l)
	g.mu.Unlock()
	if !ok {
		_ = l.Close()
		return
	}

	// The hub pings parked links so an idle NAT mapping stays open and the
	// provider's idle timeout stays satisfied.
	ticker := time.NewTicker(link.DefaultPingInterval)
	defer ticker.Stop()
	for {
		select {
		case <-g.closeCh:
			_ = l.Close()
			return
		case <-l.Done():
			return
		case <-ticker.C:
			if err := l.Ping(); err != nil {
				_ = l.Close()
				return
			}
		}
	}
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
