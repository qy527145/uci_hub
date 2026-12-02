package uci

import (
	"reflect"
	"testing"
)

func TestClassify(t *testing.T) {
	cases := []struct {
		line string
		want Kind
	}{
		{"uci", UCI},
		{"  uci  ", UCI},
		{"isready", IsReady},
		{"setoption name Threads value 8", SetOption},
		{"ucinewgame", UciNewGame},
		{"position startpos moves e2e4", Position},
		{"go depth 20", Go},
		{"go", Go},
		{"stop", Stop},
		{"ponderhit", PonderHit},
		{"quit", Quit},
		{"register later", Register},
		{"debug on", Debug},
		{"", Unknown},
		{"info depth 1", Unknown},
	}
	for _, c := range cases {
		if got := Classify(c.line); got != c.want {
			t.Errorf("Classify(%q) = %v, want %v", c.line, got, c.want)
		}
	}
}

func TestParseSetOption(t *testing.T) {
	cases := []struct {
		line  string
		name  string
		value string
		ok    bool
	}{
		{"setoption name Threads value 8", "Threads", "8", true},
		{"setoption name Hash value 1024", "Hash", "1024", true},
		{"setoption name Clear Hash", "Clear Hash", "", true},
		{"setoption name EvalFile value /opt/nnue/net.nnue", "EvalFile", "/opt/nnue/net.nnue", true},
		{"setoption name Style value Human like play", "Style", "Human like play", true},
		{"setoption", "", "", false},
		{"setoption value 8", "", "", false},
		{"uci", "", "", false},
	}
	for _, c := range cases {
		name, value, ok := ParseSetOption(c.line)
		if name != c.name || value != c.value || ok != c.ok {
			t.Errorf("ParseSetOption(%q) = (%q,%q,%v), want (%q,%q,%v)",
				c.line, name, value, ok, c.name, c.value, c.ok)
		}
	}
}

func TestSetOptionLinesDeterministic(t *testing.T) {
	opts := map[string]string{"Threads": "8", "Hash": "64", "Clear Hash": ""}
	want := []string{
		"setoption name Clear Hash",
		"setoption name Hash value 64",
		"setoption name Threads value 8",
	}
	if got := SetOptionLines(opts); !reflect.DeepEqual(got, want) {
		t.Fatalf("SetOptionLines = %q, want %q", got, want)
	}
}

func TestOutputPredicates(t *testing.T) {
	if !IsBestMove("bestmove e2e4 ponder e7e5") || IsBestMove("info string bestmove") {
		t.Fatal("IsBestMove mismatch")
	}
	if !IsInfo("info depth 1") || IsInfo("bestmove e2e4") {
		t.Fatal("IsInfo mismatch")
	}
	if !IsReadyOK("readyok") || IsReadyOK("readyokay") {
		t.Fatal("IsReadyOK mismatch")
	}
	if !IsUCIOK("uciok") || IsUCIOK("uciokay") {
		t.Fatal("IsUCIOK mismatch")
	}
}
