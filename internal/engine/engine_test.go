package engine_test

import (
	"testing"
	"time"

	"uci_hub/internal/engine"
	"uci_hub/internal/testutil"
	"uci_hub/internal/uci"
)

func TestEngineSpeaksUCI(t *testing.T) {
	e, err := engine.Start(engine.Config{Path: testutil.FakeEngine(t)})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer e.Close()

	if err := e.Send("uci"); err != nil {
		t.Fatalf("Send uci: %v", err)
	}
	var sawUCIOK, sawName bool
	deadline := time.After(3 * time.Second)
	for !sawUCIOK {
		select {
		case line, ok := <-e.Lines():
			if !ok {
				t.Fatal("engine exited early")
			}
			if uci.IsUCIOK(line) {
				sawUCIOK = true
			}
			if line == "id name FakeFish" {
				sawName = true
			}
		case <-deadline:
			t.Fatalf("timed out; sawName=%v", sawName)
		}
	}
	if !sawName {
		t.Fatal("did not see id name line")
	}

	if err := e.Send("isready"); err != nil {
		t.Fatalf("Send isready: %v", err)
	}
	if line, ok := testutil.WaitLine(e.Lines(), 2*time.Second, uci.IsReadyOK); !ok {
		t.Fatalf("no readyok, got %q", line)
	}

	if err := e.Send("quit"); err != nil {
		t.Fatalf("Send quit: %v", err)
	}
	select {
	case <-e.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("engine did not exit after quit")
	}
}

func TestEngineCloseStopsProcess(t *testing.T) {
	e, err := engine.Start(engine.Config{Path: testutil.FakeEngine(t)})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := e.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	select {
	case <-e.Done():
	default:
		t.Fatal("process still running after Close")
	}
}

func TestStartMissingBinary(t *testing.T) {
	if _, err := engine.Start(engine.Config{Path: "/nonexistent/engine"}); err == nil {
		t.Fatal("expected start error")
	}
}
