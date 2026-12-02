// Package transport defines the pluggable one-hop transport and its TCP
// implementation. The wire format (length-prefixed frames carrying JSON
// messages) lives in internal/protocol; a transport only moves frames.
package transport

import (
	"context"
	"net"
	"time"

	"uci_hub/internal/protocol"
)

// Conn is one framed, message-oriented connection.
type Conn interface {
	ReadMessage() (*protocol.Message, error)
	WriteMessage(*protocol.Message) error
	Close() error
	LocalAddr() net.Addr
	RemoteAddr() net.Addr
	SetReadDeadline(t time.Time) error
}

// Listener accepts framed connections.
type Listener interface {
	Accept() (Conn, error)
	Close() error
	Addr() net.Addr
}

// Transport dials and listens. TCP is implemented today; WebSocket/QUIC can
// implement the same interface later.
type Transport interface {
	Dial(ctx context.Context, addr string) (Conn, error)
	Listen(addr string) (Listener, error)
}
