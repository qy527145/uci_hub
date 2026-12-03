package gateway

import (
	"fmt"
	"math/rand"
	"sync"
	"sync/atomic"
	"time"

	"uci_hub/internal/remote"
)

// BackendConfig is one downstream compute server (or downstream Gateway, for
// cascading).
type BackendConfig struct {
	// Name is the operator-visible label shown in the console. It carries no
	// scheduling meaning; Addr remains the identity.
	Name       string `toml:"name" json:"name,omitempty"`
	Addr       string `toml:"addr" json:"addr"`
	EngineType string `toml:"engine_type" json:"engine_type,omitempty"`
	Token      string `toml:"token" json:"token,omitempty"`
	// Weight is relative: under the weighted scheduler a backend is picked with
	// probability proportional to its weight among those not yet full. Values
	// below 1 are treated as 1, so every backend keeps a chance to be chosen.
	Weight      int `toml:"weight" json:"weight,omitempty"`
	MaxSessions int `toml:"max_sessions" json:"max_sessions,omitempty"`
}

// PolicyConfig selects mechanism implementations. Every knob is a string so
// the core stays policy-free; see internal/gateway's scheduler/lifecycle
// implementations.
type PolicyConfig struct {
	Lifecycle    string `json:"lifecycle"`
	PoolSize     int    `json:"pool_size,omitempty"`
	Allocation   string `json:"allocation"`
	Scheduler    string `json:"scheduler"`
	ResumeWindow int64  `json:"resume_window"` // seconds, resolved at load time
	QueueTimeout int64  `json:"queue_timeout"` // seconds
	// MaxHops bounds how many Gateways a session may traverse. Registration
	// makes loops a configuration accident rather than a typo, so the limit
	// is enforced on HELLO rather than trusted to the operator.
	MaxHops int `json:"max_hops,omitempty"`
	// HealthInterval is how often idle remote backends are probed, in
	// seconds. Probes are handshakes only: they never spawn an engine and
	// never consume a session slot.
	HealthInterval int64 `json:"health_interval,omitempty"`
	// ShellPath, when set, makes the Gateway realize the documented
	// "backend = a group of Shell_g" shape literally: instead of dialing
	// uci_net directly, it spawns this binary as `shell --addr <backend>`
	// and treats its stdio as an ordinary UCI engine.
	ShellPath string `json:"shell_path,omitempty"`
}

// BillingConfig controls Gateway-side metering.
type BillingConfig struct {
	Enabled  bool
	Metering string // "duration" | "count"
	File     string
}

// UpstreamConfig points this Gateway at its hub. The Gateway dials out and
// declares Role "provider": it supplies compute, the hub schedules it. This is
// the only direction that works when both sides sit behind NAT, so it is the
// default rather than an option.
type UpstreamConfig struct {
	URL   string `json:"url" toml:"url"`
	Token string `json:"token,omitempty" toml:"token"`
	// Mode is "provider" (default when URL is set) or "off".
	Mode string `json:"mode,omitempty" toml:"mode"`
	// NodeID identifies this machine across reconnects. Empty derives it from
	// hostname, listen port and engine type.
	NodeID string `json:"node_id,omitempty" toml:"node_id"`
	// Interval is the initial reconnect backoff; it doubles up to 30s.
	Interval time.Duration `json:"interval,omitempty" toml:"-"`
	// Env holds KEY=VALUE overrides in effect while the provider links are
	// made, so the dial to the hub honours a proxy the gateway was started
	// with (see shell.Config.Env for the same idea on the shell side).
	Env []string `json:"env,omitempty" toml:"-"`
}

// Enabled reports whether this Gateway should dial its hub.
func (u UpstreamConfig) Enabled() bool {
	return u.URL != "" && u.Mode != "off"
}

// Backend is the Gateway's view of one compute source: a local engine process
// (Addr "local"), a statically configured downstream Gateway, or one that
// registered itself at runtime.
type Backend struct {
	cfg BackendConfig

	// local marks the synthetic backend backed by an engine process spawned
	// by this Gateway. It is never persisted.
	local bool
	// disabled marks a local backend the operator switched off from the
	// console: it keeps its config and address but never takes sessions.
	disabled bool
	// provider marks a backend made of inbound connections a compute Gateway
	// dialed in with. It holds a pool of pre-negotiated links, is dropped when
	// the last one closes, and is never persisted.
	provider bool
	nodeID   string
	slots    chan *remote.Endpoint

	mu       sync.Mutex
	sessions int

	// Health: a lease proves a peer still announces itself, not that it can
	// actually serve. Probes fill that gap. Unknown counts as healthy until
	// three consecutive probes fail.
	healthy            bool
	failures           int
	lastProbe          time.Time
	lastError          string
	reportedCapacity   int
	reportedEngineType string
}

// newBackend wraps a config with optimistic health: a backend that has never
// been probed is assumed usable, since a transient probe failure must not take
// the whole pool out.
func newBackend(cfg BackendConfig) *Backend {
	return &Backend{cfg: cfg, healthy: true}
}

// Local reports whether this backend spawns engines in-process.
func (b *Backend) Local() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.local || b.disabled
}

// Disabled reports whether this is a local engine switched off from the
// console. It stays listed so it can be switched back on.
func (b *Backend) Disabled() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.disabled
}

// Provider reports whether this backend is fed by inbound provider links.
func (b *Backend) Provider() bool { return b.provider }

// SlotCount returns how many unused provider links are parked.
func (b *Backend) SlotCount() int { return len(b.slots) }

// Addr returns the peer address.
func (b *Backend) Addr() string { return b.cfg.Addr }

// MaxSessions returns the seat limit (0 = unlimited).
func (b *Backend) MaxSessions() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cfg.MaxSessions
}

// Name returns the operator-visible label, empty when none was set.
func (b *Backend) Name() string { return b.cfg.Name }

// EngineType returns the peer's advertised engine type.
func (b *Backend) EngineType() string { return b.cfg.EngineType }

// Weight returns the scheduling weight (minimum 1).
func (b *Backend) Weight() int {
	if b.cfg.Weight <= 0 {
		return 1
	}
	return b.cfg.Weight
}

// Load returns the number of live sessions bound to this backend.
func (b *Backend) Load() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.sessions
}

// Available reports whether a new session may bind to this backend.
func (b *Backend) Available() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.availableLocked()
}

func (b *Backend) availableLocked() bool {
	if b.disabled {
		return false
	}
	if b.cfg.MaxSessions > 0 && b.sessions >= b.cfg.MaxSessions {
		return false
	}
	if b.provider {
		// A provider can only serve what it has dialed in; an empty pool is
		// "no capacity right now", not "unhealthy".
		return len(b.slots) > 0
	}
	return b.local || b.healthy
}

// Healthy reports the last probe result (local backends are always healthy).
func (b *Backend) Healthy() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.local || b.disabled || b.healthy
}

// HealthState returns a snapshot for the admin API.
func (b *Backend) HealthState() (healthy bool, lastProbe time.Time, lastError string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.local || b.disabled || b.healthy, b.lastProbe, b.lastError
}

// NeedsProbe reports whether the backend is due for another probe.
func (b *Backend) NeedsProbe(interval time.Duration) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	// Provider backends are inbound links; liveness is the link itself, not a
	// handshake the hub performs.
	if b.local || b.disabled || b.provider {
		return false
	}
	return b.lastProbe.IsZero() || time.Since(b.lastProbe) >= interval
}

// MarkProbe records one probe result. Three consecutive failures mark the
// backend unhealthy; one success restores it immediately.
func (b *Backend) MarkProbe(ok bool, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.lastProbe = time.Now()
	if ok {
		b.healthy = true
		b.failures = 0
		b.lastError = ""
		return
	}
	b.failures++
	b.lastError = ""
	if err != nil {
		b.lastError = err.Error()
	}
	if b.failures >= 3 {
		b.healthy = false
	}
}

// SetAdvertised records what the peer claims in WELCOME. It never overrides
// the operator's max_sessions; it is informational.
func (b *Backend) SetAdvertised(capacity int, engineType string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.reportedCapacity = capacity
	if engineType != "" {
		b.reportedEngineType = engineType
	}
}

// Advertised returns the peer-reported capacity and engine type.
func (b *Backend) Advertised() (capacity int, engineType string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.reportedCapacity, b.reportedEngineType
}

// TryAcquire reserves a session slot.
func (b *Backend) TryAcquire() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.cfg.MaxSessions > 0 && b.sessions >= b.cfg.MaxSessions {
		return false
	}
	b.sessions++
	return true
}

// Release returns a session slot.
func (b *Backend) Release() {
	b.mu.Lock()
	if b.sessions > 0 {
		b.sessions--
	}
	b.mu.Unlock()
}

// Scheduler chooses a backend for a new session. Only backends with capacity
// are considered; nil means "no capacity right now".
type Scheduler interface {
	Pick(backends []*Backend, engineType string) *Backend
}

// NewScheduler resolves a scheduler name to an implementation.
func NewScheduler(name string) (Scheduler, error) {
	switch name {
	case "", "least_load":
		return leastLoadScheduler{}, nil
	case "round_robin":
		return &roundRobinScheduler{}, nil
	case "weighted":
		return newWeightedScheduler(), nil
	case "affinity":
		return &affinityScheduler{fallback: &roundRobinScheduler{}}, nil
	default:
		return nil, fmt.Errorf("gateway: unknown scheduler %q", name)
	}
}

// round_robin
type roundRobinScheduler struct{ next atomic.Uint64 }

func (r *roundRobinScheduler) Pick(backends []*Backend, _ string) *Backend {
	n := len(backends)
	if n == 0 {
		return nil
	}
	start := int((r.next.Add(1) - 1) % uint64(n))
	for i := 0; i < n; i++ {
		b := backends[(start+i)%n]
		if b.Available() {
			return b
		}
	}
	return nil
}

// least_load
type leastLoadScheduler struct{}

func (leastLoadScheduler) Pick(backends []*Backend, _ string) *Backend {
	var best *Backend
	bestLoad := 0
	for _, b := range backends {
		if !b.Available() {
			continue
		}
		load := b.Load()
		if best == nil || load*best.Weight() < bestLoad*b.Weight() {
			best = b
			bestLoad = load
		}
	}
	return best
}

// weighted
type weightedScheduler struct {
	mu  sync.Mutex
	rnd *rand.Rand
}

func newWeightedScheduler() *weightedScheduler {
	return &weightedScheduler{rnd: rand.New(rand.NewSource(rand.Int63()))}
}

func (w *weightedScheduler) Pick(backends []*Backend, _ string) *Backend {
	available := make([]*Backend, 0, len(backends))
	total := 0
	for _, b := range backends {
		if b.Available() {
			available = append(available, b)
			total += b.Weight()
		}
	}
	if len(available) == 0 {
		return nil
	}
	w.mu.Lock()
	roll := w.rnd.Intn(total)
	w.mu.Unlock()
	for _, b := range available {
		roll -= b.Weight()
		if roll < 0 {
			return b
		}
	}
	return available[len(available)-1]
}

// affinity prefers a backend whose engine type matches the client's request.
type affinityScheduler struct {
	fallback Scheduler
}

func (a *affinityScheduler) Pick(backends []*Backend, engineType string) *Backend {
	if engineType != "" {
		matches := make([]*Backend, 0, len(backends))
		for _, b := range backends {
			if b.EngineType() == engineType && b.Available() {
				matches = append(matches, b)
			}
		}
		if len(matches) > 0 {
			return a.fallback.Pick(matches, engineType)
		}
	}
	return a.fallback.Pick(backends, engineType)
}

// --- provider slot pool ------------------------------------------------------

// newProviderBackend builds the synthetic backend that aggregates every link a
// compute node dialed in with. capacity is the node's total session capacity;
// slots bounds how many idle links we are willing to park.
func newProviderBackend(nodeID, engineType string, capacity int) *Backend {
	if capacity <= 0 {
		capacity = 16
	}
	if capacity > 256 {
		capacity = 256
	}
	b := newBackend(BackendConfig{
		// The node ID doubles as the display label; an operator who wants
		// another one adds the same provider statically with a Name.
		Name:        nodeID,
		Addr:        nodeID,
		EngineType:  engineType,
		MaxSessions: capacity,
	})
	b.provider = true
	b.nodeID = nodeID
	b.slots = make(chan *remote.Endpoint, capacity)
	return b
}

// AddSlot parks one negotiated provider link. It reports false when the pool
// is full or the backend is no longer accepting links.
func (b *Backend) AddSlot(ep *remote.Endpoint) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.slots == nil {
		return false
	}
	select {
	case b.slots <- ep:
		return true
	default:
		return false
	}
}

// takeSlot removes one live link, discarding links that died while idle.
func (b *Backend) takeSlot() *remote.Endpoint {
	for {
		select {
		case ep := <-b.slots:
			if ep.Alive() {
				return ep
			}
			_ = ep.Close()
		default:
			return nil
		}
	}
}

// pruneDeadSlots drops links that closed while parked. Called when a new link
// arrives, so a reconnecting node does not accumulate tombstones.
func (b *Backend) pruneDeadSlots() {
	n := len(b.slots)
	if n == 0 {
		return
	}
	alive := make([]*remote.Endpoint, 0, n)
	for i := 0; i < n; i++ {
		select {
		case ep := <-b.slots:
			if ep.Alive() {
				alive = append(alive, ep)
			} else {
				_ = ep.Close()
			}
		default:
		}
	}
	for _, ep := range alive {
		select {
		case b.slots <- ep:
		default:
			_ = ep.Close()
		}
	}
}

// drainSlots removes every parked link, for shutdown.
func (b *Backend) drainSlots() []*remote.Endpoint {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.slots == nil {
		return nil
	}
	var out []*remote.Endpoint
	for {
		select {
		case ep := <-b.slots:
			out = append(out, ep)
		default:
			return out
		}
	}
}
