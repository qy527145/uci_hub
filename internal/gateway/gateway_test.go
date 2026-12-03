package gateway_test

import (
	"context"
	"encoding/json"
	"net/http"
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

// fullOf dials a consumer and returns the full count WELCOME reported.
func fullOf(t *testing.T, addr string) int {
	t.Helper()
	c := dial(t, addr)
	n := c.Full()
	c.Close()
	return n
}

func TestWelcomeReportsWaitingConsumers(t *testing.T) {
	cfg := gateway.DefaultConfig()
	cfg.Listen = "127.0.0.1:0"
	cfg.Engine = gateway.EngineConfig{Path: testutil.FakeEngine(t), Type: "fakefish", MaxSessions: 2, ReadyTimeout: 5 * time.Second}
	// Queue instead of failing, so the extra consumers sit waiting.
	cfg.Policy.Allocation = "queue"
	cfg.Policy.QueueTimeout = 5
	addr, stop := testutil.StartGateway(t, cfg)
	defer stop()

	// Take the engine's two seats and keep them: a session holds its backend
	// until it closes.
	busy := []*remote.Client{dial(t, addr), dial(t, addr)}
	for _, c := range busy {
		c.Send("go depth 1")
		if _, ok := testutil.WaitLine(c.Lines(), 3*time.Second, uci.IsBestMove); !ok {
			t.Fatal("first search did not finish")
		}
	}
	if n := fullOf(t, addr); n != 2 {
		t.Fatalf("full = %d with both seats held, want 2", n)
	}
	for _, c := range busy {
		c.Close()
	}
	time.Sleep(200 * time.Millisecond)
	if n := fullOf(t, addr); n != 0 {
		t.Fatalf("full = %d after the seats were released, want 0", n)
	}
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

// startGatewayServer starts a Gateway at a chosen address and returns the
// server handle so tests can call ProbeAll / ProbeBackendNow directly.
func startGatewayServer(t *testing.T, cfg gateway.Config) (*gateway.Server, string, func()) {
	t.Helper()
	srv, err := gateway.New(cfg, testutil.DiscardLog())
	if err != nil {
		t.Fatalf("new gateway: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		_ = srv.ListenAndServe(ctx)
		close(done)
	}()
	addr := testutil.WaitAddr(t, srv.Addr)
	return srv, addr, func() {
		cancel()
		_ = srv.Close()
		<-done
	}
}

func backendList(t *testing.T, base string) []gateway.BackendStatus {
	t.Helper()
	res, err := http.Get(base + "/api/backends")
	if err != nil {
		t.Fatalf("get backends: %v", err)
	}
	defer res.Body.Close()
	var list []gateway.BackendStatus
	if err := json.NewDecoder(res.Body).Decode(&list); err != nil {
		t.Fatalf("decode backends: %v", err)
	}
	return list
}

func findBackend(list []gateway.BackendStatus, addr string) (gateway.BackendStatus, bool) {
	for _, b := range list {
		if b.Addr == addr {
			return b, true
		}
	}
	return gateway.BackendStatus{}, false
}

func TestGatewayProbesBackends(t *testing.T) {
	listen := testutil.FreeAddr(t)
	enginePath := testutil.FakeEngine(t)

	cfgA := gateway.DefaultConfig()
	cfgA.Listen = listen
	cfgA.Engine = gateway.EngineConfig{Path: enginePath, Type: "fakefish", MaxSessions: 8, ReadyTimeout: 5 * time.Second}
	_, gwA, stopA := startGatewayServer(t, cfgA)

	cfgB := gatewayCfg(gateway.BackendConfig{Addr: gwA, EngineType: "fakefish"})
	cfgB.Listen = "127.0.0.1:0"
	cfgB.Policy.HealthInterval = 1
	srvB, gwB, stopB := startGatewayServer(t, cfgB)
	defer stopB()
	defer stopA()

	base := "http://" + gwB
	if !testutil.WaitFor(t, 5*time.Second, func() bool {
		b, ok := findBackend(backendList(t, base), gwA)
		return ok && b.Healthy && b.LastProbe != ""
	}) {
		t.Fatalf("backend was not probed: %+v", backendList(t, base))
	}

	// Three consecutive failures mark the backend down.
	stopA()
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		_ = srvB.ProbeBackendNow(ctx, gwA)
	}
	b, ok := findBackend(backendList(t, base), gwA)
	if !ok || b.Healthy {
		t.Fatalf("backend should be unhealthy after 3 failed probes: %+v", b)
	}

	// A fresh gateway on the same address brings it back with one probe.
	cfgA2 := gateway.DefaultConfig()
	cfgA2.Listen = listen
	cfgA2.Engine = cfgA.Engine
	_, gwA2, stopA2 := startGatewayServer(t, cfgA2)
	defer stopA2()
	if gwA2 != gwA {
		t.Fatalf("replacement bound %s, want %s", gwA2, gwA)
	}
	if err := srvB.ProbeBackendNow(ctx, gwA); err != nil {
		t.Fatalf("probe after recovery: %v", err)
	}
	b, _ = findBackend(backendList(t, base), gwA)
	if !b.Healthy || b.LastError != "" {
		t.Fatalf("backend should be healthy again: %+v", b)
	}
}

func TestGatewayProviderServesCompute(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pids")

	cfgA := gateway.DefaultConfig()
	cfgA.Listen = "127.0.0.1:0"
	cfgA.Policy.HealthInterval = 1
	srvA, gwA, stopA := startGatewayServer(t, cfgA)
	defer stopA()
	_ = srvA

	cfgB := gateway.DefaultConfig()
	cfgB.Listen = "127.0.0.1:0"
	cfgB.Engine = gateway.EngineConfig{
		Path:         testutil.FakeEngine(t),
		Type:         "fakefish",
		MaxSessions:  4,
		Env:          []string{"FAKE_ENGINE_PIDFILE=" + pidFile},
		ReadyTimeout: 5 * time.Second,
	}
	cfgB.Upstream = gateway.UpstreamConfig{URL: "ws://" + gwA, Mode: "provider", Interval: 200 * time.Millisecond}
	_, _, stopB := startGatewayServer(t, cfgB)
	defer stopB()

	base := "http://" + gwA
	if !testutil.WaitFor(t, 10*time.Second, func() bool {
		list := backendList(t, base)
		for _, b := range list {
			if b.Provider && b.Slots > 0 {
				return true
			}
		}
		return false
	}) {
		t.Fatalf("provider compute did not appear: %+v", backendList(t, base))
	}

	// A session routed through the upstream must reach the registrant's engine.
	c := dial(t, gwA)
	c.Send("position startpos moves e2e4")
	c.Send("go depth 1")
	if _, ok := testutil.WaitLine(c.Lines(), 5*time.Second, func(s string) bool {
		return strings.Contains(s, "info string state position startpos moves e2e4")
	}); !ok {
		t.Fatal("session did not reach the registered engine")
	}
	if _, ok := testutil.WaitLine(c.Lines(), 5*time.Second, uci.IsBestMove); !ok {
		t.Fatal("no bestmove from registered compute")
	}
	if n := testutil.CountLines(pidFile); n != 1 {
		t.Fatalf("registered engine count = %d, want 1", n)
	}
}

// startProviderCompute starts a compute Gateway that dials hub as a provider
// and returns a stop function.
func startProviderCompute(t *testing.T, hub, listen string, maxSessions int, pidFile string) func() {
	t.Helper()
	cfg := gateway.DefaultConfig()
	cfg.Listen = listen
	cfg.Engine = gateway.EngineConfig{
		Path:         testutil.FakeEngine(t),
		Type:         "fakefish",
		MaxSessions:  maxSessions,
		Env:          []string{"FAKE_ENGINE_PIDFILE=" + pidFile},
		ReadyTimeout: 5 * time.Second,
	}
	cfg.Upstream = gateway.UpstreamConfig{
		URL:      "ws://" + hub,
		Mode:     "provider",
		Interval: 100 * time.Millisecond,
	}
	_, _, stop := startGatewayServer(t, cfg)
	return stop
}

func waitProviderSlots(t *testing.T, hub string, want int) {
	t.Helper()
	if !testutil.WaitFor(t, 10*time.Second, func() bool {
		for _, b := range backendList(t, "http://"+hub) {
			if b.Provider && b.Slots >= want {
				return true
			}
		}
		return false
	}) {
		t.Fatalf("provider slots did not reach %d: %+v", want, backendList(t, "http://"+hub))
	}
}

// A provider link is one session slot. With allocation=queue the second
// session waits for the compute node to dial a fresh link rather than failing.
func TestGatewayProviderSlotsQueue(t *testing.T) {
	cfgA := gateway.DefaultConfig()
	cfgA.Listen = "127.0.0.1:0"
	cfgA.Policy.Allocation = "queue"
	cfgA.Policy.QueueTimeout = 15
	_, gwA, stopA := startGatewayServer(t, cfgA)
	defer stopA()

	pidFile := filepath.Join(t.TempDir(), "pids")
	stopB := startProviderCompute(t, gwA, "127.0.0.1:0", 1, pidFile)
	defer stopB()
	waitProviderSlots(t, gwA, 1)

	a := dial(t, gwA)
	a.Send("position startpos moves e2e4")
	a.Send("go depth 1")
	if _, ok := testutil.WaitLine(a.Lines(), 5*time.Second, uci.IsBestMove); !ok {
		t.Fatal("first session did not reach the provider")
	}

	// The only slot is consumed; a second session queues until the provider
	// replaces the link after the first one ends.
	b := dial(t, gwA)
	b.Send("go depth 1")
	time.Sleep(400 * time.Millisecond)
	_ = a.Close()

	if _, ok := testutil.WaitLine(b.Lines(), 15*time.Second, uci.IsBestMove); !ok {
		t.Fatal("queued session did not run once a slot came back")
	}
	if n := testutil.CountLines(pidFile); n < 2 {
		t.Fatalf("provider served %d engines, want at least 2 (one per slot)", n)
	}
}

// When the provider disappears mid-session the hub reports the loss and, once
// the same node reconnects, the next command replays the snapshot on a fresh
// link.
func TestGatewayProviderLinkLossRecovers(t *testing.T) {
	hubListen := testutil.FreeAddr(t)
	cfgA := gateway.DefaultConfig()
	cfgA.Listen = hubListen
	_, gwA, stopA := startGatewayServer(t, cfgA)
	defer stopA()

	computeListen := testutil.FreeAddr(t)
	pidFile := filepath.Join(t.TempDir(), "pids")
	stopB := startProviderCompute(t, gwA, computeListen, 1, pidFile)
	waitProviderSlots(t, gwA, 1)

	c := dial(t, gwA)
	c.Send("position startpos moves d2d4")
	c.Send("go depth 1")
	if _, ok := testutil.WaitLine(c.Lines(), 5*time.Second, uci.IsBestMove); !ok {
		t.Fatal("session did not reach the provider")
	}

	stopB()
	if _, ok := testutil.WaitLine(c.Lines(), 8*time.Second, func(s string) bool {
		return strings.Contains(s, "backend unavailable")
	}); !ok {
		t.Fatal("hub did not report the provider loss")
	}

	// The same node comes back on the same address and node id.
	stopB2 := startProviderCompute(t, gwA, computeListen, 1, pidFile)
	defer stopB2()
	waitProviderSlots(t, gwA, 1)

	c.Send("go depth 1")
	line, ok := testutil.WaitLine(c.Lines(), 8*time.Second, func(s string) bool {
		return strings.Contains(s, "info string state position startpos moves d2d4")
	})
	if !ok {
		t.Fatalf("snapshot was not replayed on the new link, got %q", line)
	}
	if _, ok := testutil.WaitLine(c.Lines(), 5*time.Second, uci.IsBestMove); !ok {
		t.Fatal("recovered session did not search")
	}
}

// TestGatewayForwardsEngineStderr covers engines that report results on stderr:
// Pikafish's bench summary goes there, and before forwarding it the Gateway kept
// it in its own debug log, so a remote client never saw it.
func TestGatewayForwardsEngineStderr(t *testing.T) {
	gwAddr, stopGW := startEngineGateway(t, testutil.FakeEngine(t))
	defer stopGW()

	c := dial(t, gwAddr)
	c.Send("bench")
	line, ok := testutil.WaitLine(c.Lines(), 5*time.Second, func(s string) bool {
		return strings.Contains(s, "Total time (ms)")
	})
	if !ok {
		t.Fatal("engine stderr never reached the client")
	}
	// The client sees exactly what the engine printed: no info string wrapper
	// and no reformatting, so a remote shell matches a local run.
	if line != "Total time (ms) : 10" {
		t.Fatalf("stderr line was rewritten: %q", line)
	}
	if _, ok := testutil.WaitLine(c.Lines(), 5*time.Second, func(s string) bool {
		return strings.Contains(s, "Nodes searched")
	}); !ok {
		t.Fatal("only the first stderr line arrived")
	}
}

// TestGatewaySpawnsEngineBeforeFirstCommand pins the eager spawn: a client that
// only connects should already have an engine, so the first search does not pay
// for NNUE loading, Hash allocation and thread setup after the user waited.
func TestGatewaySpawnsEngineBeforeFirstCommand(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pids")
	gwAddr, stopGW := startEngineGateway(t, testutil.FakeEngine(t), "FAKE_ENGINE_PIDFILE="+pidFile)
	defer stopGW()

	dial(t, gwAddr) // connect only, no command
	if !testutil.WaitFor(t, 5*time.Second, func() bool { return testutil.CountLines(pidFile) == 1 }) {
		t.Fatalf("engine not started on connect: %d", testutil.CountLines(pidFile))
	}
}
