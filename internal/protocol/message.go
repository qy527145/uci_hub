// Package protocol is the single source of truth for the uci_net wire
// protocol: frame layout, message envelope, and typed payloads.
//
// uci_net separates the transport direction from the session role. Either end
// may open the connection (a leaf behind NAT always has to), and HELLO declares
// which side consumes engine output: "consumer" sends UCI_IN and reads
// UCI_OUT, "provider" does the opposite. Shells are always consumers; a
// compute Gateway dialing its hub is a provider. The default is consumer, so
// a peer that does not send Role behaves exactly as before.
package protocol

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
)

const (
	// Version is the wire protocol version advertised in HELLO/WELCOME.
	Version = "uci_net/1"
	// Agent identifies this implementation.
	Agent = "uci_hub/0.1.0"
	// Roles negotiated in HELLO/WELCOME. RoleConsumer sends UCI_IN and reads
	// UCI_OUT; RoleProvider receives UCI_IN and answers with UCI_OUT.
	RoleConsumer = "consumer"
	RoleProvider = "provider"

	// MaxPayload bounds a single WebSocket message. UCI info lines are long
	// but never this long; the cap keeps a hostile peer from allocating
	// unbounded memory.
	MaxPayload = 16 << 20
)

// ErrFrameTooLarge is returned when a peer sends an oversized message.
var ErrFrameTooLarge = errors.New("protocol: frame exceeds MaxPayload")

// Type enumerates uci_net message types.
type Type string

const (
	TypeHello      Type = "HELLO"
	TypeWelcome    Type = "WELCOME"
	TypeAuth       Type = "AUTH"
	TypeAuthOK     Type = "AUTH_OK"
	TypeAuthFail   Type = "AUTH_FAIL"
	TypeUCIIn      Type = "UCI_IN"
	TypeUCIOut     Type = "UCI_OUT"
	TypePing       Type = "PING"
	TypePong       Type = "PONG"
	TypeClose      Type = "CLOSE"
	TypeError      Type = "ERROR"
	TypeResume     Type = "RESUME"
	TypeResumeOK   Type = "RESUME_OK"
	TypeResumeMiss Type = "RESUME_MISS"
	TypeReplay     Type = "REPLAY"
	TypeUsage      Type = "USAGE"
)

// Message is the JSON envelope carried by every frame.
//
// UCI payloads are carried as a JSON string so the original line text is
// preserved byte-for-byte (minus the trailing newline). Control messages
// carry a JSON object.
type Message struct {
	SessionID string          `json:"session_id,omitempty"`
	Seq       uint64          `json:"seq,omitempty"`
	Type      Type            `json:"type"`
	Payload   json.RawMessage `json:"payload,omitempty"`
	Error     string          `json:"error,omitempty"`
}

// LineMessage builds a message carrying one raw UCI output line.
func LineMessage(t Type, sessionID string, seq uint64, line string) *Message {
	p, err := json.Marshal(line)
	if err != nil {
		p = json.RawMessage(`""`)
	}
	return &Message{SessionID: sessionID, Seq: seq, Type: t, Payload: p}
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
// connecting.
type Hello struct {
	Version    string `json:"version"`
	Client     string `json:"client"`                // "shell" / "gateway" / "probe"
	Role       string `json:"role,omitempty"`        // "consumer" (default) / "provider"
	EngineType string `json:"engine_type,omitempty"` // affinity hint
	// NodeID is stable across reconnects and identifies the machine, not the
	// connection: a provider that opens N links is aggregated into one backend.
	// Required when Role is "provider".
	NodeID string `json:"node_id,omitempty"`
	// Capacity is a provider's total concurrent-session capacity, announced
	// once per link. The hub uses it as the aggregated backend's max_sessions.
	Capacity int `json:"capacity,omitempty"`
	// Hops counts gateways already traversed. A Shell sends 0; each Gateway
	// that forwards increments it so dialing loops cannot spin forever.
	Hops int `json:"hops,omitempty"`
}

// Welcome is the server's acceptance of a HELLO and allocation of a session.
type Welcome struct {
	Version      string `json:"version"`
	Server       string `json:"server"` // "gateway"
	EngineType   string `json:"engine_type,omitempty"`
	SessionID    string `json:"session_id"`
	AuthRequired bool   `json:"auth_required,omitempty"`
	// Full is how many of Capacity are occupied (bound or still queueing). A
	// Gateway reports its own engine here, so a waiting consumer can say why it
	// is waiting instead of looking like an engine that answers nothing.
	Full int `json:"full,omitempty"`
	// Capacity is the server's advertised concurrent-session capacity for
	// this engine type (0 = unlimited/unknown).
	Capacity int `json:"capacity,omitempty"`
	// Role echoes the role the server accepted.
	Role string `json:"role,omitempty"`
	// Slots tells a provider how many links the hub currently wants from it
	// (0 = keep as many as you announced). The hub schedules, so it decides.
	Slots int `json:"slots,omitempty"`
}

// Auth carries a bearer token. It is sent after WELCOME when the server
// requires authentication.
type Auth struct {
	Token string `json:"token"`
}

// AuthResult is the AUTH_OK / AUTH_FAIL payload.
type AuthResult struct {
	OK     bool   `json:"ok"`
	Reason string `json:"reason,omitempty"`
}

// Resume asks the server to re-attach a client to an existing session.
type Resume struct {
	LastSeq uint64 `json:"last_seq"`
}

// ResumeOK acknowledges a RESUME or REPLAY.
type ResumeOK struct {
	LastSeq uint64 `json:"last_seq"`
}

// ResumeMiss tells the client the backend is gone and state must be replayed.
type ResumeMiss struct {
	Reason string `json:"reason,omitempty"`
}

// State is the minimal snapshot needed to restore a UCI session on a fresh
// engine. A UCI engine keeps no history of its own; the current position and
// accumulated options are enough.
type State struct {
	Options  map[string]string `json:"options,omitempty"`
	NewGame  bool              `json:"newgame,omitempty"`
	Position string            `json:"position,omitempty"`
}

// Empty reports whether the state carries nothing worth replaying.
func (s State) Empty() bool {
	return len(s.Options) == 0 && !s.NewGame && s.Position == ""
}

// Replay carries a state snapshot to a fresh backend.
type Replay struct {
	State State `json:"state"`
}

// Usage is the metering shape accumulated on the Gateway side.
type Usage struct {
	Meter      string `json:"meter"` // "duration" | "count"
	GoCount    int    `json:"go_count"`
	BestMoves  int    `json:"best_moves"`
	SearchMS   int64  `json:"search_ms"`
	SessionMS  int64  `json:"session_ms"`
	SessionID  string `json:"session_id,omitempty"`
	Tenant     string `json:"tenant,omitempty"`
	EngineType string `json:"engine_type,omitempty"`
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
