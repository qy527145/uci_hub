// Package transport defines the one-hop uci_net transport. WebSocket is the
// only transport: every WebSocket binary frame carries exactly one JSON
// protocol.Message, so there is no length prefix to encode.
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
	// Ping probes the peer at the transport level and waits for its reply.
	// It returns the context error when no reply arrives in time, which is the
	// only reliable way to tell a half-open socket from a quiet one.
	Ping(ctx context.Context) error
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

// Transport dials uci_net peers.
type Transport interface {
	Dial(ctx context.Context, addr string) (Conn, error)
}
