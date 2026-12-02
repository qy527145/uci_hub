package transport

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"sync"
	"time"

	"uci_hub/internal/protocol"
)

// TCP is the default Transport: raw TCP with length-prefixed JSON frames.
type TCP struct{}

// Dial opens a TCP connection to addr.
func (TCP) Dial(ctx context.Context, addr string) (Conn, error) {
	var d net.Dialer
	c, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	return newConn(c), nil
}

// Listen starts a TCP listener on addr.
func (TCP) Listen(addr string) (Listener, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	return &tcpListener{ln: ln}, nil
}

type tcpListener struct{ ln net.Listener }

func (l *tcpListener) Accept() (Conn, error) {
	c, err := l.ln.Accept()
	if err != nil {
		return nil, err
	}
	return newConn(c), nil
}

func (l *tcpListener) Close() error   { return l.ln.Close() }
func (l *tcpListener) Addr() net.Addr { return l.ln.Addr() }

type conn struct {
	c  net.Conn
	r  *bufio.Reader
	w  *bufio.Writer
	mu sync.Mutex
}

func newConn(c net.Conn) *conn {
	return &conn{
		c: c,
		r: bufio.NewReaderSize(c, 64<<10),
		w: bufio.NewWriterSize(c, 64<<10),
	}
}

// NewRawConn wraps a net.Conn that already has a buffered reader (e.g. after
// peeking at the first byte for connection sniffing). The buffered reader is
// used for reading; writes go directly to c.
func NewRawConn(br *bufio.Reader, c net.Conn) Conn {
	return &conn{
		c: c,
		r: br,
		w: bufio.NewWriterSize(c, 64<<10),
	}
}

func (c *conn) ReadMessage() (*protocol.Message, error) {
	payload, err := protocol.ReadFrame(c.r)
	if err != nil {
		return nil, err
	}
	var m protocol.Message
	if err := json.Unmarshal(payload, &m); err != nil {
		return nil, fmt.Errorf("transport: decode frame: %w", err)
	}
	if m.Type == "" {
		return nil, fmt.Errorf("transport: frame has no message type")
	}
	return &m, nil
}

func (c *conn) WriteMessage(m *protocol.Message) error {
	payload, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("transport: encode message: %w", err)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := protocol.WriteFrame(c.w, payload); err != nil {
		return err
	}
	return c.w.Flush()
}

func (c *conn) Close() error         { return c.c.Close() }
func (c *conn) LocalAddr() net.Addr  { return c.c.LocalAddr() }
func (c *conn) RemoteAddr() net.Addr { return c.c.RemoteAddr() }

func (c *conn) SetReadDeadline(t time.Time) error { return c.c.SetReadDeadline(t) }
