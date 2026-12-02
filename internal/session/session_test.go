package session

import (
	"reflect"
	"testing"

	"uci_hub/internal/protocol"
)

func TestTrackerState(t *testing.T) {
	tr := NewTracker()
	tr.Observe("setoption name Threads value 8")
	tr.Observe("setoption name EvalFile value /tmp/net.nnue")
	tr.Observe("ucinewgame")
	tr.Observe("position startpos moves e2e4 e7e5")
	tr.Observe("go depth 10") // stateless, must not affect the snapshot

	got := tr.Snapshot()
	want := protocol.State{
		Options:  map[string]string{"Threads": "8", "EvalFile": "/tmp/net.nnue"},
		NewGame:  true,
		Position: "position startpos moves e2e4 e7e5",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("state = %+v, want %+v", got, want)
	}
}

func TestTrackerNewGameClearsPosition(t *testing.T) {
	tr := NewTracker()
	tr.Observe("position startpos moves e2e4")
	tr.Observe("ucinewgame")
	got := tr.Snapshot()
	if got.Position != "" {
		t.Fatalf("position after ucinewgame = %q, want empty", got.Position)
	}
	if !got.NewGame {
		t.Fatal("newgame flag not set")
	}
}

func TestTrackerSnapshotIsCopy(t *testing.T) {
	tr := NewTracker()
	tr.Observe("setoption name Hash value 64")
	snap := tr.Snapshot()
	snap.Options["Hash"] = "mutated"
	if got := tr.Snapshot().Options["Hash"]; got != "64" {
		t.Fatalf("tracker state mutated through snapshot: %q", got)
	}
}

func TestTrackerRestore(t *testing.T) {
	tr := NewTracker()
	tr.Observe("position startpos moves a2a3")
	state := protocol.State{Options: map[string]string{"Threads": "2"}, Position: "position startpos moves b2b3"}
	tr.Restore(state)
	got := tr.Snapshot()
	if !reflect.DeepEqual(got, state) {
		t.Fatalf("restored = %+v, want %+v", got, state)
	}
	got.Options["Threads"] = "999"
	if tr.Snapshot().Options["Threads"] != "2" {
		t.Fatal("Restore did not copy options")
	}
}

func TestStateLinesOrder(t *testing.T) {
	state := protocol.State{
		Options:  map[string]string{"Threads": "4", "Clear Hash": ""},
		NewGame:  true,
		Position: "position fen 8/8/8/8/8/8/8/K6k w - - 0 1",
	}
	want := []string{
		"setoption name Clear Hash",
		"setoption name Threads value 4",
		"ucinewgame",
		"position fen 8/8/8/8/8/8/8/K6k w - - 0 1",
	}
	if got := StateLines(state); !reflect.DeepEqual(got, want) {
		t.Fatalf("StateLines = %q, want %q", got, want)
	}
	if got := StateLines(protocol.State{}); len(got) != 0 {
		t.Fatalf("empty state lines = %q", got)
	}
}
