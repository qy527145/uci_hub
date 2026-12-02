// Package session tracks the stateful parts of a UCI stream so an engine can
// be restored on a new process or a different machine.
package session

import (
	"sort"
	"strings"
	"sync"

	"uci_hub/internal/protocol"
	"uci_hub/internal/uci"
)

// Tracker observes UCI input lines and accumulates the minimal state needed
// to replay the session: setoption values, the ucinewgame flag, and the last
// position.
type Tracker struct {
	mu    sync.Mutex
	state protocol.State
}

// NewTracker returns an empty tracker.
func NewTracker() *Tracker {
	return &Tracker{state: protocol.State{Options: map[string]string{}}}
}

// Observe applies one UCI input line to the tracked state.
func (t *Tracker) Observe(line string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.state.Options == nil {
		t.state.Options = map[string]string{}
	}
	switch uci.Classify(line) {
	case uci.SetOption:
		if name, value, ok := uci.ParseSetOption(line); ok {
			t.state.Options[name] = value
		}
	case uci.UciNewGame:
		t.state.NewGame = true
		// A new game invalidates the old position until the next position line.
		t.state.Position = ""
	case uci.Position:
		t.state.Position = strings.TrimSpace(line)
	}
}

// Snapshot returns a deep copy of the tracked state.
func (t *Tracker) Snapshot() protocol.State {
	t.mu.Lock()
	defer t.mu.Unlock()
	return cloneState(t.state)
}

// Restore replaces the tracked state with s.
func (t *Tracker) Restore(s protocol.State) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.state = cloneState(s)
}

// Lines renders the tracked state as the UCI commands that reproduce it.
func (t *Tracker) Lines() []string {
	return StateLines(t.Snapshot())
}

func cloneState(s protocol.State) protocol.State {
	out := protocol.State{NewGame: s.NewGame, Position: s.Position}
	if len(s.Options) > 0 {
		out.Options = make(map[string]string, len(s.Options))
		for k, v := range s.Options {
			out.Options[k] = v
		}
	}
	return out
}

// StateLines renders a state snapshot as UCI commands, in an order engines
// expect: options, then ucinewgame, then position.
func StateLines(s protocol.State) []string {
	lines := make([]string, 0, len(s.Options)+2)
	if len(s.Options) > 0 {
		names := make([]string, 0, len(s.Options))
		for name := range s.Options {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			lines = append(lines, uci.SetOptionLine(name, s.Options[name]))
		}
	}
	if s.NewGame {
		lines = append(lines, "ucinewgame")
	}
	if s.Position != "" {
		lines = append(lines, s.Position)
	}
	return lines
}
