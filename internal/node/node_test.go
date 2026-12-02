package node_test

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"uci_hub/internal/node"
	"uci_hub/internal/protocol"
	"uci_hub/internal/remote"
	"uci_hub/internal/testutil"
	"uci_hub/internal/transport"
	"uci_hub/internal/uci"
)

func dial(t *testing.T, addr string) *remote.Client {
	t.Helper()
	c, err := remote.Dial(context.Background(), transport.TCP{}, addr, remote.Config{
		Client:       "shell",
		PingInterval: time.Second,
		IdleTimeout:  5 * time.Second,
	})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(c.Kill)
	return c
}

func TestNodeEndToEnd(t *testing.T) {
	cfg := node.DefaultConfig()
	cfg.EnginePath = testutil.FakeEngine(t)
	cfg.EngineType = "fakefish"
	cfg.MaxSessions = 2
	cfg.Options = map[string]string{"Threads": "2"}
	addr, stop := testutil.StartNode(t, cfg)
	defer stop()

	c := dial(t, addr)
	lines := c.Lines()

	if err := c.Send("uci"); err != nil {
		t.Fatalf("send uci: %v", err)
	}
	got, ok := testutil.CollectUntil(lines, 3*time.Second, uci.IsUCIOK)
	if !ok {
		t.Fatalf("no uciok, got %q", got)
	}
	if !contains(got, "id name FakeFish") {
		t.Fatalf("handshake did not pass through engine id: %q", got)
	}

	c.Send("isready")
	if _, ok := testutil.WaitLine(lines, 2*time.Second, uci.IsReadyOK); !ok {
		t.Fatal("no readyok")
	}

	c.Send("setoption name Threads value 8")
	c.Send("position startpos moves e2e4 e7e5")
	c.Send("go depth 2")
	stateLine, ok := testutil.WaitLine(lines, 3*time.Second, func(s string) bool {
		return strings.Contains(s, "info string state position startpos moves e2e4 e7e5")
	})
	if !ok {
		t.Fatalf("no state line, last=%q", stateLine)
	}
	if _, ok := testutil.WaitLine(lines, 3*time.Second, uci.IsBestMove); !ok {
		t.Fatal("no bestmove")
	}
	if c.LastSeq() == 0 {
		t.Fatal("sequence numbers not assigned")
	}
}

func TestNodeReplayRestoresState(t *testing.T) {
	cfg := node.DefaultConfig()
	cfg.EnginePath = testutil.FakeEngine(t)
	addr, stop := testutil.StartNode(t, cfg)
	defer stop()

	c := dial(t, addr)
	state := protocol.State{
		Options:  map[string]string{"Threads": "6"},
		NewGame:  true,
		Position: "position startpos moves d2d4 d7d5",
	}
	if err := c.Replay(state); err != nil {
		t.Fatalf("Replay: %v", err)
	}
	c.Send("go depth 1")
	line, ok := testutil.WaitLine(c.Lines(), 3*time.Second, func(s string) bool {
		return strings.Contains(s, "info string state position startpos moves d2d4 d7d5")
	})
	if !ok {
		t.Fatalf("replayed state missing, got %q", line)
	}
}

func TestNodeResumeAlwaysMisses(t *testing.T) {
	cfg := node.DefaultConfig()
	cfg.EnginePath = testutil.FakeEngine(t)
	addr, stop := testutil.StartNode(t, cfg)
	defer stop()

	c := dial(t, addr)
	resumed, err := c.Resume("", 0)
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if resumed {
		t.Fatal("node should never retain sessions")
	}
}

func TestNodeCapacity(t *testing.T) {
	cfg := node.DefaultConfig()
	cfg.EnginePath = testutil.FakeEngine(t)
	cfg.MaxSessions = 1
	cfg.Queueing = false
	addr, stop := testutil.StartNode(t, cfg)
	defer stop()

	first := dial(t, addr)
	if err := first.Send("isready"); err != nil {
		t.Fatalf("first send: %v", err)
	}

	_, err := remote.Dial(context.Background(), transport.TCP{}, addr, remote.Config{
		Client: "shell", PingInterval: time.Second, IdleTimeout: 5 * time.Second,
	})
	if err == nil {
		t.Fatal("expected capacity rejection for second session")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "capacity") {
		t.Fatalf("err = %v, want capacity error", err)
	}
}

func TestNodeRestartsCrashedEngine(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pids")
	cfg := node.DefaultConfig()
	cfg.EnginePath = testutil.FakeEngine(t)
	cfg.EngineEnv = []string{"FAKE_ENGINE_PIDFILE=" + pidFile}
	cfg.MaxSessions = 1
	addr, stop := testutil.StartNode(t, cfg)
	defer stop()

	c := dial(t, addr)
	c.Send("position startpos moves g1f3")
	c.Send("go depth 1")
	if _, ok := testutil.WaitLine(c.Lines(), 3*time.Second, uci.IsBestMove); !ok {
		t.Fatal("first search failed")
	}

	if !testutil.WaitFor(t, 2*time.Second, func() bool { return testutil.CountLines(pidFile) == 1 }) {
		t.Fatalf("expected one engine pid, got %d", testutil.CountLines(pidFile))
	}
	pid := readPID(t, pidFile)
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatalf("kill engine: %v", err)
	}

	// Wait for the node to restart and re-answer isready.
	if _, ok := testutil.WaitLine(c.Lines(), 5*time.Second, func(s string) bool {
		return strings.Contains(s, "engine restarted")
	}); !ok {
		t.Fatal("no restart notice")
	}
	if !testutil.WaitFor(t, 5*time.Second, func() bool { return testutil.CountLines(pidFile) == 2 }) {
		t.Fatalf("expected two engine starts, got %d", testutil.CountLines(pidFile))
	}

	c.Send("go depth 1")
	line, ok := testutil.WaitLine(c.Lines(), 5*time.Second, func(s string) bool {
		return strings.Contains(s, "info string state position startpos moves g1f3")
	})
	if !ok {
		t.Fatalf("state not replayed to restarted engine, got %q", line)
	}
}

func readPID(t *testing.T, path string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read pid file: %v", err)
	}
	fields := strings.Fields(string(data))
	if len(fields) == 0 {
		t.Fatal("empty pid file")
	}
	pid, err := strconv.Atoi(fields[len(fields)-1])
	if err != nil {
		t.Fatalf("parse pid: %v", err)
	}
	return pid
}

func contains(lines []string, want string) bool {
	for _, line := range lines {
		if line == want {
			return true
		}
	}
	return false
}

func TestNodeAuth(t *testing.T) {
	cfg := node.DefaultConfig()
	cfg.EnginePath = testutil.FakeEngine(t)
	cfg.Token = "s3cret"
	addr, stop := testutil.StartNode(t, cfg)
	defer stop()

	good, err := remote.Dial(context.Background(), transport.TCP{}, addr, remote.Config{
		Client: "shell", Token: "s3cret", PingInterval: time.Second, IdleTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("auth dial: %v", err)
	}
	defer good.Kill()

	if _, err := remote.Dial(context.Background(), transport.TCP{}, addr, remote.Config{
		Client: "shell", Token: "wrong", PingInterval: time.Second, IdleTimeout: 5 * time.Second,
	}); err == nil {
		t.Fatal("expected wrong-token rejection")
	}
	if _, err := remote.Dial(context.Background(), transport.TCP{}, addr, remote.Config{
		Client: "shell", PingInterval: time.Second, IdleTimeout: 5 * time.Second,
	}); err == nil {
		t.Fatal("expected missing-token rejection")
	}
}
