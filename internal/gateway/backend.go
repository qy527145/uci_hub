package gateway

import (
	"fmt"
	"math/rand"
	"sync"
	"sync/atomic"
	"time"
)

// BackendConfig is one downstream compute server (or downstream Gateway, for
// cascading).
type BackendConfig struct {
	Addr        string `toml:"addr" json:"addr"`
	EngineType  string `toml:"engine_type" json:"engine_type,omitempty"`
	Token       string `toml:"token" json:"token,omitempty"`
	Weight      int    `toml:"weight" json:"weight,omitempty"`
	MaxSessions int    `toml:"max_sessions" json:"max_sessions,omitempty"`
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

// UpstreamConfig makes this Gateway register itself as a compute backend of
// another Gateway. Registration is a background lease: failing to reach the
// upstream never affects local serving.
type UpstreamConfig struct {
	URL           string        `json:"url" toml:"url"`
	Token         string        `json:"token,omitempty" toml:"token"`
	AdvertiseAddr string        `json:"advertise_addr,omitempty" toml:"advertise_addr"`
	Interval      time.Duration `json:"interval,omitempty" toml:"-"`
}

// Registration is the JSON body a compute Gateway POSTs to an upstream's
// /api/register endpoint.
type Registration struct {
	Addr       string `json:"addr"`
	EngineType string `json:"engine_type,omitempty"`
	Capacity   int    `json:"capacity,omitempty"`
	Version    string `json:"version,omitempty"`
	TTLSeconds int    `json:"ttl_seconds,omitempty"`
}

// Backend is the Gateway's view of one compute source: a local engine process
// (Addr "local"), a statically configured downstream Gateway, or one that
// registered itself at runtime.
type Backend struct {
	cfg BackendConfig

	// local marks the synthetic backend backed by an engine process spawned
	// by this Gateway. It is never persisted.
	local bool
	// dynamic marks a backend learned through registration. It is dropped
	// when its lease expires and is never persisted.
	dynamic  bool
	lastSeen time.Time
	expires  time.Time

	mu       sync.Mutex
	sessions int
}

// Local reports whether this backend spawns engines in-process.
func (b *Backend) Local() bool { return b.local }

// Dynamic reports whether this backend arrived through registration.
func (b *Backend) Dynamic() bool { return b.dynamic }

// Addr returns the peer address.
func (b *Backend) Addr() string { return b.cfg.Addr }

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
	return b.cfg.MaxSessions <= 0 || b.sessions < b.cfg.MaxSessions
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
