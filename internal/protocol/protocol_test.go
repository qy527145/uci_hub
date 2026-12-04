package protocol

import (
	"encoding/json"
	"testing"
)

func TestLinePreservesBytes(t *testing.T) {
	orig := `info string weird "quotes" \ tab	and unicode 你好`
	m := LineMessage(TypeUCIOut, "", orig)
	line, err := m.Line()
	if err != nil {
		t.Fatalf("Line: %v", err)
	}
	if line != orig {
		t.Fatalf("line = %q, want %q", line, orig)
	}
}

func TestJSONPayload(t *testing.T) {
	m, err := JSON(TypeHello, Hello{Version: Version, Role: RoleProvider, NodeID: "n1", MaxSessions: 4})
	if err != nil {
		t.Fatalf("JSON: %v", err)
	}
	if m.Type != TypeHello {
		t.Fatalf("type = %s", m.Type)
	}
	var h Hello
	if err := m.Decode(&h); err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if h.NodeID != "n1" || h.MaxSessions != 4 {
		t.Fatalf("hello = %+v", h)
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

func TestRoleNormalization(t *testing.T) {
	if role, ok := ValidRole(""); !ok || role != RoleConsumer {
		t.Fatalf("empty role = %q %v, want consumer", role, ok)
	}
	if role, ok := ValidRole(RoleProvider); !ok || role != RoleProvider {
		t.Fatalf("provider role = %q %v", role, ok)
	}
	if _, ok := ValidRole("boss"); ok {
		t.Fatal("unknown role should be rejected")
	}
	if Opposite(RoleProvider) != RoleConsumer || Opposite(RoleConsumer) != RoleProvider {
		t.Fatal("roles should be complementary")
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
	if _, err := json.Marshal(Hello{Version: Version}); err != nil {
		t.Fatal(err)
	}
}
