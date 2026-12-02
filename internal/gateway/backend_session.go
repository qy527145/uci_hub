package gateway

import (
	"sync"
	"time"
)

// backendSession is one live uci_net client connection to a downstream peer,
// with its session slot on the Backend already reserved.
type backendSession struct {
	backend *Backend
	client  clientConn
	once    sync.Once
}

// clientConn is the narrow surface of remote.Client the Gateway needs. It is
// an interface so tests can substitute a fake.
type clientConn interface {
	Send(line string) error
	Lines() <-chan string
	SessionID() string
	Close() error
}

func (bs *backendSession) Close() {
	bs.once.Do(func() {
		_ = bs.client.Close()
		if bs.backend != nil {
			bs.backend.Release()
		}
	})
}

// pool pre-warms downstream sessions for the "pool" lifecycle policy. It is
// best-effort: if a dial fails it retries with backoff, and a session that
// arrives when the pool is empty falls back to on-demand dialing.
type pool struct {
	size int
	ch   chan *backendSession
	open func() (*backendSession, error)
	stop chan struct{}
	once sync.Once
	wg   sync.WaitGroup
}

func newPool(size int, open func() (*backendSession, error)) *pool {
	return &pool{
		size: size,
		ch:   make(chan *backendSession, size),
		open: open,
		stop: make(chan struct{}),
	}
}

// start launches the refill loop. It must be called after the owning Server
// has published itself (the open callback reads Server fields).
func (p *pool) start() {
	p.wg.Add(1)
	go p.loop()
}

func (p *pool) loop() {
	defer p.wg.Done()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		for len(p.ch) < p.size {
			bs, err := p.open()
			if err != nil {
				break
			}
			select {
			case p.ch <- bs:
			case <-p.stop:
				bs.Close()
				return
			}
		}
		select {
		case <-p.stop:
			return
		case <-ticker.C:
		}
	}
}

// take removes a pre-warmed session, if any.
func (p *pool) take() *backendSession {
	select {
	case bs := <-p.ch:
		return bs
	default:
		return nil
	}
}

func (p *pool) close() {
	p.once.Do(func() {
		close(p.stop)
		p.wg.Wait()
		for {
			select {
			case bs := <-p.ch:
				bs.Close()
			default:
				return
			}
		}
	})
}
