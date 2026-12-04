package gateway

import (
	"sync"

	"uci_hub/internal/engine"
	"uci_hub/internal/link"
)

// backend is one bound engine session: something the Gateway can write UCI
// commands to and read output lines from. A local process and an adopted
// provider link look identical from here.
type backend struct {
	source  string
	send    func(string) error
	lines   <-chan string
	closeFn func() error
	release func()

	once sync.Once
}

func newBackend(source string, eng *engine.Session, release func()) *backend {
	return &backend{
		source:  source,
		send:    eng.Send,
		lines:   eng.Lines(),
		closeFn: eng.Close,
		release: release,
	}
}

func newLinkBackend(source string, l *link.Link, release func()) *backend {
	return &backend{
		source:  source,
		send:    l.Send,
		lines:   l.Outputs(),
		closeFn: l.Close,
		release: release,
	}
}

// Send writes one UCI command line to the engine side.
func (b *backend) Send(line string) error { return b.send(line) }

// Lines streams the engine's output.
func (b *backend) Lines() <-chan string { return b.lines }

// Source names where this session runs: "local" or "provider:<node>".
func (b *backend) Source() string { return b.source }

// Close tears the session down and returns its slot exactly once.
func (b *backend) Close() {
	b.once.Do(func() {
		_ = b.closeFn()
		if b.release != nil {
			b.release()
		}
	})
}
