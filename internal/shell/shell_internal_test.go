package shell

import (
	"context"
	"testing"
)

// A terminal's EOF must exit at once: on Windows Ctrl+C aborts the pending
// console read, which the scanner reports as EOF, so draining there is what
// made the shell linger for drainTimeout.
func TestDrainOnEOF(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	script := &clientRunner{scripted: true}
	if !script.drainOnEOF(ctx) {
		t.Fatal("a running script should flush its queue")
	}

	interactive := &clientRunner{scripted: false}
	if interactive.drainOnEOF(ctx) {
		t.Fatal("a terminal EOF should exit without draining")
	}

	cancel()
	if script.drainOnEOF(ctx) {
		t.Fatal("an interrupt should exit without draining")
	}
}
