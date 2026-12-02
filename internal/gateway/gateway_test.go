package gateway_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"uci_hub/internal/gateway"
	"uci_hub/internal/protocol"
	"uci_hub/internal/remote"
	"uci_hub/internal/testutil"
	"uci_hub/internal/transport"
	"uci_hub/internal/uci"
)

func dial(t *testing.T, addr string) *remote.Client {
	t.Helper()
	c, err := remote.Dial(context.Background(), transport.WS{}, addr, remote.Config{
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

// startEngineGateway starts a Gateway that spawns the fake engine locally. A
// Gateway with engine.path set is exactly what the retired node profile was.
func startEngineGateway(t *testing.T, enginePath string, extraEnv ...string) (string, func()) {
	t.Helper()
	cfg := gateway.DefaultConfig()
	cfg.Engine = gateway.EngineConfig{
		Path:         enginePath,
		Type:         "fakefish",
		MaxSessions:  8,
		Env:          extraEnv,
		ReadyTimeout: 5 * time.Second,
	}
	cfg.Policy.ResumeWindow = 2
	return testutil.StartGateway(t, cfg)
}

func gatewayCfg(backends ...gateway.BackendConfig) gateway.Config {
	cfg := gateway.DefaultConfig()
	cfg.Backends = backends
	cfg.Policy.ResumeWindow = 2
	return cfg
}

func TestGatewayPassthroughAndResume(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pids")
	gwAddr, stopGW := startEngineGateway(t, testutil.FakeEngine(t), "FAKE_ENGINE_PIDFILE="+pidFile)
	defer stopGW()

	a := dial(t, gwAddr)
	a.Send("uci")
	got, ok := testutil.CollectUntil(a.Lines(), 3*time.Second, uci.IsUCIOK)
	if !ok || !contains(got, "id name FakeFish") {
		t.Fatalf("gateway did not pass the handshake through: %q", got)
	}
	a.Send("position startpos moves e2e4")
	a.Send("go depth 2")
	if _, ok := testutil.WaitLine(a.Lines(), 3*time.Second, uci.IsBestMove); !ok {
		t.Fatal("no bestmove through gateway")
	}
	lastSeq := a.LastSeq()
	if lastSeq == 0 {
		t.Fatal("gateway did not assign sequence numbers")
	}
	if n := testutil.CountLines(pidFile); n != 1 {
		t.Fatalf("engines started = %d, want 1", n)
	}

	// Simulate a network drop, then resume within the window. The engine must
	// be retained.
	sessionID := a.SessionID()
	a.Kill()
	b := dial(t, gwAddr)
	resumed, err := b.Resume(sessionID, lastSeq)
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	if !resumed {
		t.Fatal("expected RESUME_OK within the window")
	}
	b.Send("go depth 1")
	line, ok := testutil.WaitLine(b.Lines(), 3*time.Second, func(s string) bool {
		return strings.Contains(s, "info string state position startpos moves e2e4")
	})
	if !ok {
		t.Fatalf("state lost on resume, got %q", line)
	}
	if n := testutil.CountLines(pidFile); n != 1 {
		t.Fatalf("resume started a new engine (pids=%d), want retention", n)
	}

	// After the window expires the session is collected, and a replay must
	// rebuild the position on a fresh engine.
	lastSeq = b.LastSeq()
	sessionID = b.SessionID()
	b.Kill()
	time.Sleep(2500 * time.Millisecond)

	c := dial(t, gwAddr)
	resumed, err = c.Resume(sessionID, lastSeq)
	if err != nil {
		t.Fatalf("resume after expiry: %v", err)
	}
	if resumed {
		t.Fatal("expected RESUME_MISS after the window")
	}
	state := protocol.State{Position: "position startpos moves d2d4 d7d5"}
	if err := c.Replay(state); err != nil {
		t.Fatalf("replay: %v", err)
	}
	c.Send("go depth 1")
	line, ok = testutil.WaitLine(c.Lines(), 3*time.Second, func(s string) bool {
		return strings.Contains(s, "info string state position startpos moves d2d4 d7d5")
	})
	if !ok {
		t.Fatalf("replayed state missing, got %q", line)
	}
}

func TestGatewayFailsOverBetweenBackends(t *testing.T) {
	pid1 := filepath.Join(t.TempDir(), "pids1")
	pid2 := filepath.Join(t.TempDir(), "pids2")
	n1, stop1 := startEngineGateway(t, testutil.FakeEngine(t), "FAKE_ENGINE_PIDFILE="+pid1)
	n2, stop2 := startEngineGateway(t, testutil.FakeEngine(t), "FAKE_ENGINE_PIDFILE="+pid2)
	defer stop2()

	gwAddr, stopGW := testutil.StartGateway(t, gatewayCfg(
		gateway.BackendConfig{Addr: n1, EngineType: "fakefish"},
		gateway.BackendConfig{Addr: n2, EngineType: "fakefish"},
	))
	defer stopGW()

	c := dial(t, gwAddr)
	c.Send("position startpos moves c2c4")
	c.Send("go depth 1")
	if _, ok := testutil.WaitLine(c.Lines(), 3*time.Second, uci.IsBestMove); !ok {
		t.Fatal("no first bestmove")
	}

	stop1()

	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		c.Send("go depth 1")
		line, ok := testutil.WaitLine(c.Lines(), 800*time.Millisecond, func(s string) bool {
			return strings.Contains(s, "info string state position startpos moves c2c4")
		})
		if ok {
			if _, ok := testutil.WaitLine(c.Lines(), 2*time.Second, uci.IsBestMove); !ok {
				t.Fatalf("restored backend did not search: %q", line)
			}
			if testutil.CountLines(pid2) == 0 {
				t.Fatal("failover did not use the second backend")
			}
			return
		}
	}
	t.Fatal("session was not restored on the surviving backend")
}

func TestGatewayBillingRecordsUsage(t *testing.T) {
	usageFile := filepath.Join(t.TempDir(), "usage.jsonl")
	cfg := gateway.DefaultConfig()
	cfg.Engine = gateway.EngineConfig{Path: testutil.FakeEngine(t), Type: "fakefish", MaxSessions: 8}
	cfg.Billing = gateway.BillingConfig{Enabled: true, Metering: "duration", File: usageFile}
	addr, stop := testutil.StartGateway(t, cfg)
	defer stop()

	c := dial(t, addr)
	c.Send("position startpos")
	c.Send("go depth 1")
	if _, ok := testutil.WaitLine(c.Lines(), 3*time.Second, uci.IsBestMove); !ok {
		t.Fatal("no bestmove")
	}
	_ = c.Close()

	if !testutil.WaitFor(t, 3*time.Second, func() bool {
		data, err := os.ReadFile(usageFile)
		return err == nil && strings.Contains(string(data), `"go_count":1`) && strings.Contains(string(data), `"best_moves":1`)
	}) {
		data, _ := os.ReadFile(usageFile)
		t.Fatalf("usage not recorded: %q", data)
	}
}

func contains(lines []string, want string) bool {
	for _, line := range lines {
		if line == want {
			return true
		}
	}
	return false
}

func TestGatewayCascade(t *testing.T) {
	gwB, stopB := startEngineGateway(t, testutil.FakeEngine(t))
	defer stopB()

	// Gateway A's backend is Gateway B: the Shell-style cascade path.
	gwA, stopA := testutil.StartGateway(t, gatewayCfg(gateway.BackendConfig{Addr: gwB, EngineType: "fakefish"}))
	defer stopA()

	c := dial(t, gwA)
	c.Send("uci")
	got, ok := testutil.CollectUntil(c.Lines(), 5*time.Second, uci.IsUCIOK)
	if !ok || !contains(got, "id name FakeFish") {
		t.Fatalf("cascade handshake failed: %q", got)
	}
	c.Send("position startpos moves a2a4")
	c.Send("go depth 1")
	if _, ok := testutil.WaitLine(c.Lines(), 5*time.Second, func(s string) bool {
		return strings.Contains(s, "info string state position startpos moves a2a4")
	}); !ok {
		t.Fatal("cascade did not reach the engine")
	}
	if _, ok := testutil.WaitLine(c.Lines(), 5*time.Second, uci.IsBestMove); !ok {
		t.Fatal("no bestmove through cascade")
	}
}

func TestGatewayPoolPrewarmsBackends(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pids")
	cfg := gateway.DefaultConfig()
	cfg.Engine = gateway.EngineConfig{
		Path:         testutil.FakeEngine(t),
		Type:         "fakefish",
		MaxSessions:  8,
		Env:          []string{"FAKE_ENGINE_PIDFILE=" + pidFile},
		ReadyTimeout: 5 * time.Second,
	}
	cfg.Policy.Lifecycle = "pool"
	cfg.Policy.PoolSize = 1
	gwAddr, stopGW := testutil.StartGateway(t, cfg)
	defer stopGW()

	if !testutil.WaitFor(t, 5*time.Second, func() bool { return testutil.CountLines(pidFile) == 1 }) {
		t.Fatalf("pool did not prewarm an engine (pids=%d)", testutil.CountLines(pidFile))
	}

	c := dial(t, gwAddr)
	c.Send("position startpos moves h2h4")
	c.Send("go depth 1")
	if _, ok := testutil.WaitLine(c.Lines(), 5*time.Second, uci.IsBestMove); !ok {
		t.Fatal("pooled session did not search")
	}
	if n := testutil.CountLines(pidFile); n != 1 {
		t.Fatalf("pooled session started another engine (pids=%d)", n)
	}
}

func TestGatewayShellBackendSlot(t *testing.T) {
	cfg := gatewayCfg(gateway.BackendConfig{Addr: "unused:1", EngineType: "fakefish"})
	// Use the fake engine as a stand-in for Shell_g: the Gateway only sees a
	// UCI stdio process and cannot tell what is behind it.
	cfg.Policy.ShellPath = testutil.FakeEngine(t)
	gwAddr, stopGW := testutil.StartGateway(t, cfg)
	defer stopGW()

	c := dial(t, gwAddr)
	c.Send("uci")
	got, ok := testutil.CollectUntil(c.Lines(), 5*time.Second, uci.IsUCIOK)
	if !ok || !contains(got, "id name FakeFish") {
		t.Fatalf("stdio backend handshake failed: %q", got)
	}
	c.Send("position startpos moves b1c3")
	c.Send("go depth 1")
	if _, ok := testutil.WaitLine(c.Lines(), 5*time.Second, func(s string) bool {
		return strings.Contains(s, "info string state position startpos moves b1c3")
	}); !ok {
		t.Fatal("stdio backend did not receive the position")
	}
	if _, ok := testutil.WaitLine(c.Lines(), 5*time.Second, uci.IsBestMove); !ok {
		t.Fatal("no bestmove from stdio backend")
	}
}

func TestGatewayRejectsHopLimit(t *testing.T) {
	gwAddr, stopGW := testutil.StartGateway(t, gatewayCfg())
	defer stopGW()

	_, err := remote.Dial(context.Background(), transport.WS{}, gwAddr, remote.Config{
		Client:       "gateway",
		Hops:         2, // default max_hops is 1
		PingInterval: time.Second,
		IdleTimeout:  5 * time.Second,
	})
	if err == nil || !strings.Contains(err.Error(), "hop limit") {
		t.Fatalf("err = %v, want hop limit rejection", err)
	}
}
