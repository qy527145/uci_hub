package protocol

import (
	"encoding/json"
	"testing"
)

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
