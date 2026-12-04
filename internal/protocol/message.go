// Package protocol is the single source of truth for the ws-ucinet wire
// protocol: the envelope, the message types, and the handshake payloads.
//
// ws-ucinet is the network sibling of stdio-uci. UCI itself is a line protocol
// spoken over stdio; ws-ucinet carries the same lines over a WebSocket, with an
// explicit identity for each end.
//
// Every connection has two ends with relative roles:
//
//   - provider (供电器) — the end that supplies engine output. It owns the
//     socket (母口): UCI commands go in, engine lines come out.
//   - consumer (用电器) — the end that plugs in (公口): it sends UCI_IN and
//     reads UCI_OUT.
//
// The role is a property of the end, not of the transport. Either end may open
// the TCP/WebSocket connection; HELLO declares the role of the dialer, and the
// acceptor takes the complementary one.
package protocol

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
)

const (
	// Version is the wire protocol version advertised in HELLO/WELCOME.
	Version = "ws-ucinet/1"
	// Agent identifies this implementation.
	Agent = "uci_hub/0.3.0"

	// RoleConsumer is the 用电器 end (公口): sends UCI_IN, reads UCI_OUT.
	RoleConsumer = "consumer"
	// RoleProvider is the 供电器 end (母口): reads UCI_IN, writes UCI_OUT.
	RoleProvider = "provider"

	// MaxPayload bounds a single WebSocket message. UCI info lines are long
	// but never this long; the cap keeps a hostile peer from allocating
	// unbounded memory.
	MaxPayload = 16 << 20
)

// ErrFrameTooLarge is returned when a peer sends an oversized message.
var ErrFrameTooLarge = errors.New("protocol: frame exceeds MaxPayload")

// Type enumerates ws-ucinet message types.
type Type string

const (
	TypeHello    Type = "HELLO"
	TypeWelcome  Type = "WELCOME"
	TypeAuth     Type = "AUTH"
	TypeAuthOK   Type = "AUTH_OK"
	TypeAuthFail Type = "AUTH_FAIL"
	TypeUCIIn    Type = "UCI_IN"
	TypeUCIOut   Type = "UCI_OUT"
	TypePing     Type = "PING"
	TypePong     Type = "PONG"
	TypeClose    Type = "CLOSE"
	TypeError    Type = "ERROR"
)

// Message is the JSON envelope carried by every frame.
//
// UCI payloads are carried as a JSON string so the original line text is
// preserved byte-for-byte (minus the trailing newline). Control messages
// carry a JSON object.
type Message struct {
	SessionID string          `json:"session_id,omitempty"`
	Type      Type            `json:"type"`
	Payload   json.RawMessage `json:"payload,omitempty"`
	Error     string          `json:"error,omitempty"`
}

// LineMessage builds a message carrying one raw UCI line.
func LineMessage(t Type, sessionID, line string) *Message {
	p, err := json.Marshal(line)
	if err != nil {
		p = json.RawMessage(`""`)
	}
	return &Message{SessionID: sessionID, Type: t, Payload: p}
}

// Line decodes the payload of a UCI_IN/UCI_OUT message.
func (m *Message) Line() (string, error) {
	if len(m.Payload) == 0 {
		return "", nil
	}
	var line string
	if err := json.Unmarshal(m.Payload, &line); err != nil {
		return "", fmt.Errorf("protocol: decode %s line payload: %w", m.Type, err)
	}
	return line, nil
}

// JSON builds a message whose payload is the JSON encoding of v.
func JSON(t Type, v any) (*Message, error) {
	p, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("protocol: encode %s payload: %w", t, err)
	}
	return &Message{Type: t, Payload: p}, nil
}

// MustJSON is JSON for payloads that cannot fail to encode.
func MustJSON(t Type, v any) *Message {
	m, err := JSON(t, v)
	if err != nil {
		panic(err)
	}
	return m
}

// Decode unmarshals the message payload into v.
func (m *Message) Decode(v any) error {
	if len(m.Payload) == 0 {
		return fmt.Errorf("protocol: %s message has no payload", m.Type)
	}
	if err := json.Unmarshal(m.Payload, v); err != nil {
		return fmt.Errorf("protocol: decode %s payload: %w", m.Type, err)
	}
	return nil
}

// Hello is sent by whichever end opened the connection, immediately after
// connecting. Role says which port that end has: "provider" means it supplies
// compute, "consumer" (the default) means it consumes it.
type Hello struct {
	Version string `json:"version"`
	Agent   string `json:"agent"`
	Role    string `json:"role,omitempty"`
	// NodeID is stable across reconnects and identifies the machine, not the
	// connection: a provider that opens N links is aggregated into one compute
	// node. Required when Role is "provider".
	NodeID string `json:"node_id,omitempty"`
	// MaxSessions is a provider's total concurrent-session limit, announced
	// once per link.
	MaxSessions int `json:"max_sessions,omitempty"`
}

// Welcome is the acceptor's answer to HELLO.
type Welcome struct {
	Version      string `json:"version"`
	Agent        string `json:"agent"`
	SessionID    string `json:"session_id,omitempty"`
	AuthRequired bool   `json:"auth_required,omitempty"`
	// Role echoes the role the acceptor will serve on this link.
	Role string `json:"role,omitempty"`
}

// Auth carries a bearer token. It is sent after WELCOME when the server
// requires authentication.
type Auth struct {
	Token string `json:"token"`
}

// ValidRole reports whether role is a ws-ucinet role, treating "" as consumer.
func ValidRole(role string) (string, bool) {
	switch role {
	case "":
		return RoleConsumer, true
	case RoleConsumer, RoleProvider:
		return role, true
	default:
		return "", false
	}
}

// Opposite returns the complementary role.
func Opposite(role string) string {
	if role == RoleProvider {
		return RoleConsumer
	}
	return RoleProvider
}

// CompatibleVersion reports whether the peer speaks a compatible protocol.
func CompatibleVersion(v string) bool {
	return len(v) >= len(Version) && v[:len(Version)] == Version
}

// NewID returns a random UUIDv4-shaped session identifier.
func NewID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("session-%p", &b)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
