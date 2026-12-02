package protocol

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"strings"
	"testing"
)

func TestFrameRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	payload := []byte(`{"type":"PING"}`)
	if err := WriteFrame(&buf, payload); err != nil {
		t.Fatalf("WriteFrame: %v", err)
	}
	if got := binary.BigEndian.Uint32(buf.Bytes()[:4]); int(got) != len(payload) {
		t.Fatalf("length prefix = %d, want %d", got, len(payload))
	}
	got, err := ReadFrame(&buf)
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("payload = %q, want %q", got, payload)
	}
}

func TestReadFrameRejectsOversize(t *testing.T) {
	var buf bytes.Buffer
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], MaxPayload+1)
	buf.Write(hdr[:])
	if _, err := ReadFrame(&buf); err == nil {
		t.Fatal("expected oversize error")
	}
}

func TestReadFrameRejectsEmpty(t *testing.T) {
	var buf bytes.Buffer
	var hdr [4]byte
	buf.Write(hdr[:])
	if _, err := ReadFrame(&buf); err == nil {
		t.Fatal("expected empty-frame error")
	}
}

func TestMessageRoundTrip(t *testing.T) {
	m := LineMessage(TypeUCIOut, "sess-1", 7, "info depth 3 score cp 25")
	var buf bytes.Buffer
	if err := WriteMessage(&buf, m); err != nil {
		t.Fatalf("WriteMessage: %v", err)
	}
	got, err := ReadMessage(&buf)
	if err != nil {
		t.Fatalf("ReadMessage: %v", err)
	}
	if got.Type != TypeUCIOut || got.SessionID != "sess-1" || got.Seq != 7 {
		t.Fatalf("envelope = %+v", got)
	}
	line, err := got.Line()
	if err != nil {
		t.Fatalf("Line: %v", err)
	}
	if line != "info depth 3 score cp 25" {
		t.Fatalf("line = %q", line)
	}
}

func TestLinePreservesBytes(t *testing.T) {
	orig := `info string weird "quotes" \ tab	and unicode 你好`
	m := LineMessage(TypeUCIOut, "", 0, orig)
	line, err := m.Line()
	if err != nil {
		t.Fatalf("Line: %v", err)
	}
	if line != orig {
		t.Fatalf("line = %q, want %q", line, orig)
	}
}

func TestJSONPayload(t *testing.T) {
	m, err := JSON(TypeResume, Resume{LastSeq: 42})
	if err != nil {
		t.Fatalf("JSON: %v", err)
	}
	if m.Type != TypeResume {
		t.Fatalf("type = %s", m.Type)
	}
	var r Resume
	if err := m.Decode(&r); err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if r.LastSeq != 42 {
		t.Fatalf("last_seq = %d", r.LastSeq)
	}
}

func TestReadMessageRejectsUnknownEnvelope(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteFrame(&buf, []byte(`{"session_id":"x"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadMessage(&buf); err == nil || !strings.Contains(err.Error(), "no type") {
		t.Fatalf("err = %v, want missing type error", err)
	}
}

func TestCompatibleVersion(t *testing.T) {
	if !CompatibleVersion(Version) {
		t.Fatal("same version should be compatible")
	}
	if CompatibleVersion("uci_net/999") {
		t.Fatal("different version should not be compatible")
	}
	if CompatibleVersion("") {
		t.Fatal("empty version should not be compatible")
	}
}

func TestStateEmpty(t *testing.T) {
	var s State
	if !s.Empty() {
		t.Fatal("zero state should be empty")
	}
	s.Position = "position startpos"
	if s.Empty() {
		t.Fatal("position state should not be empty")
	}
}

func TestNewIDUnique(t *testing.T) {
	a, b := NewID(), NewID()
	if a == b || len(a) != 36 {
		t.Fatalf("ids = %q %q", a, b)
	}
	if a[14] != '4' {
		t.Fatalf("id %q is not UUIDv4-shaped", a)
	}
	if _, err := json.Marshal(State{Options: map[string]string{"Hash": "64"}}); err != nil {
		t.Fatal(err)
	}
}
