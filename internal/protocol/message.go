// Package protocol is the single source of truth for the uci_net wire
// protocol: frame layout, message envelope, and typed payloads.
//
// uci_net is deliberately a strict client/server protocol. The only client
// implementation is the Shell; the only servers are Node and Gateway.
package protocol

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
)

const (
	// Version is the wire protocol version advertised in HELLO/WELCOME.
	Version = "uci_net/1"
	// Agent identifies this implementation.
	Agent = "uci_hub/0.1.0"
)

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

// Hello is sent by a Shell (or by a Gateway dialing a downstream peer)
// immediately after connecting.
type Hello struct {
	Version    string `json:"version"`
	Client     string `json:"client"`                // "shell" / "gateway"
	EngineType string `json:"engine_type,omitempty"` // affinity hint
}

// Welcome is the server's acceptance of a HELLO and allocation of a session.
type Welcome struct {
	Version      string `json:"version"`
	Server       string `json:"server"` // "node" / "gateway"
	EngineType   string `json:"engine_type,omitempty"`
	SessionID    string `json:"session_id"`
	AuthRequired bool   `json:"auth_required,omitempty"`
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
