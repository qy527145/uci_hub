package hub_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"uci_hub/internal/hub"
	"uci_hub/internal/link"
	"uci_hub/internal/protocol"
	"uci_hub/internal/testutil"
	"uci_hub/internal/transport"
)

// dialConsumer plugs a consumer port into the hub.
func dialConsumer(t *testing.T, addr string) *link.Link {
	t.Helper()
	l, err := link.Dial(context.Background(), transport.WS{},
		transport.WithPath(addr, transport.ClientWSPath), link.DialConfig{
			Role:         protocol.RoleConsumer,
			PingInterval: time.Second,
			IdleTimeout:  5 * time.Second,
		})
	if err != nil {
		t.Fatalf("dial consumer: %v", err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l
}

// dialProvider plugs a provider port in and serves commands with handle until
// ctx ends.
func dialProvider(t *testing.T, addr, node string, maxSessions int, handle func(line string) []string) *link.Link {
	t.Helper()
	l, err := link.Dial(context.Background(), transport.WS{},
		transport.WithPath(addr, transport.ClientWSPath), link.DialConfig{
			Role:         protocol.RoleProvider,
			NodeID:       node,
			MaxSessions:  maxSessions,
			PingInterval: time.Second,
			IdleTimeout:  5 * time.Second,
		})
	if err != nil {
		t.Fatalf("dial provider: %v", err)
	}
	t.Cleanup(func() { _ = l.Close() })
	if handle != nil {
		go func() {
			for {
				select {
				case <-l.Done():
					return
				case line, ok := <-l.Commands():
					if !ok {
						return
					}
					for _, out := range handle(line) {
						if err := l.SendOutput(out); err != nil {
							return
						}
					}
				}
			}
		}()
	}
	return l
}

func expectLine(t *testing.T, ch <-chan string, d time.Duration, match func(string) bool) string {
	t.Helper()
	line, ok := testutil.CollectUntil(ch, d, match)
	if !ok || len(line) == 0 {
		t.Fatalf("expected matching line within %s, got %v", d, line)
	}
	return line[len(line)-1]
}

// startEngineHub starts a Hub that spawns the fake engine locally.
func startEngineHub(t *testing.T, enginePath string, max int) (string, func()) {
	t.Helper()
	cfg := hub.DefaultConfig()
	cfg.Engines = []hub.EngineConfig{{
		Path:         enginePath,
		MaxSessions:  max,
		ReadyTimeout: 5 * time.Second,
	}}
	return testutil.StartHub(t, cfg)
}

func TestLocalEnginePassesThrough(t *testing.T) {
	addr, stop := startEngineHub(t, testutil.FakeEngine(t), 4)
	defer stop()

	l := dialConsumer(t, addr)
	out := l.Outputs()

	if err := l.Send("uci"); err != nil {
		t.Fatalf("send uci: %v", err)
	}
	expectLine(t, out, 5*time.Second, func(s string) bool { return s == "uciok" })

	if err := l.Send("isready"); err != nil {
		t.Fatalf("send isready: %v", err)
	}
	expectLine(t, out, 5*time.Second, func(s string) bool { return s == "readyok" })

	if err := l.Send("position startpos moves e2e4"); err != nil {
		t.Fatalf("send position: %v", err)
	}
	if err := l.Send("go depth 2"); err != nil {
		t.Fatalf("send go: %v", err)
	}
	expectLine(t, out, 5*time.Second, func(s string) bool { return strings.HasPrefix(s, "bestmove e2e4") })
}

func TestEngineStderrReachesClient(t *testing.T) {
	addr, stop := startEngineHub(t, testutil.FakeEngine(t), 4)
	defer stop()

	l := dialConsumer(t, addr)
	if err := l.Send("bench"); err != nil {
		t.Fatalf("send bench: %v", err)
	}
	line := expectLine(t, l.Outputs(), 5*time.Second, func(s string) bool {
		return strings.Contains(s, "Nodes searched")
	})
	if !strings.Contains(line, "100") {
		t.Fatalf("stderr line = %q", line)
	}
}

func TestNoComputeIsReported(t *testing.T) {
	addr, stop := testutil.StartHub(t, hub.DefaultConfig())
	defer stop()

	l := dialConsumer(t, addr)
	if err := l.Send("go depth 1"); err != nil {
		t.Fatalf("send: %v", err)
	}
	line := expectLine(t, l.Outputs(), 5*time.Second, func(s string) bool {
		return strings.Contains(s, "no compute available")
	})
	if !strings.HasPrefix(line, "info string") {
		t.Fatalf("notice = %q", line)
	}
}

func TestProviderSlotServesSession(t *testing.T) {
	addr, stop := testutil.StartHub(t, hub.DefaultConfig())
	defer stop()

	node := "compute-1"
	dialProvider(t, addr, node, 2, func(line string) []string {
		switch {
		case line == "uci":
			return []string{"id name RemoteFish", "uciok"}
		case line == "isready":
			return []string{"readyok"}
		case strings.HasPrefix(line, "go"):
			return []string{"info depth 1", "bestmove e2e4 from-provider"}
		}
		return nil
	})

	// Wait until the slot is parked and visible in the status feed.
	if !testutil.WaitFor(t, 5*time.Second, func() bool {
		return len(statusOf(t, addr).Sources) == 1 && statusOf(t, addr).Sources[0].Parked == 1
	}) {
		t.Fatalf("provider slot never parked: %+v", statusOf(t, addr).Sources)
	}

	l := dialConsumer(t, addr)
	out := l.Outputs()
	if err := l.Send("uci"); err != nil {
		t.Fatalf("send uci: %v", err)
	}
	expectLine(t, out, 5*time.Second, func(s string) bool { return s == "id name RemoteFish" })
	if err := l.Send("go depth 1"); err != nil {
		t.Fatalf("send go: %v", err)
	}
	expectLine(t, out, 5*time.Second, func(s string) bool { return s == "bestmove e2e4 from-provider" })

	if !testutil.WaitFor(t, 5*time.Second, func() bool {
		s := statusOf(t, addr)
		return len(s.Sources) == 1 && s.Sources[0].Load == 1
	}) {
		t.Fatalf("provider load not recorded: %+v", statusOf(t, addr).Sources)
	}
}

func TestProviderDisconnectEndsSession(t *testing.T) {
	addr, stop := testutil.StartHub(t, hub.DefaultConfig())
	defer stop()

	prov := dialProvider(t, addr, "doomed", 1, func(line string) []string {
		if line == "isready" {
			return []string{"readyok"}
		}
		return nil
	})
	if !testutil.WaitFor(t, 5*time.Second, func() bool {
		s := statusOf(t, addr)
		return len(s.Sources) == 1 && s.Sources[0].Parked == 1
	}) {
		t.Fatalf("provider slot never parked")
	}

	l := dialConsumer(t, addr)
	if err := l.Send("isready"); err != nil {
		t.Fatalf("send: %v", err)
	}
	expectLine(t, l.Outputs(), 5*time.Second, func(s string) bool { return s == "readyok" })

	_ = prov.Close()
	line := expectLine(t, l.Outputs(), 5*time.Second, func(s string) bool {
		return strings.Contains(s, "compute lost")
	})
	if !strings.HasPrefix(line, "info string") {
		t.Fatalf("notice = %q", line)
	}
	select {
	case <-l.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("consumer link should close when compute is lost")
	}
}

func TestAdminEngineAndProviderState(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "hub-state.json")
	enginePath := testutil.FakeEngine(t)

	server, addr, stop := testutil.StartHubServer(t, hub.DefaultConfig(), statePath)
	var persisted hub.Config
	server.SetPersist(func(c hub.Config) { persisted = c })
	if statusOf(t, addr).Addr == "" {
		t.Fatal("status has no address")
	}

	// Enable the local engine through the API.
	body := `[{"path":"` + enginePath + `","max_sessions":2}]`
	req, _ := http.NewRequest(http.MethodPut, "http://"+addr+"/api/engines", strings.NewReader(body))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("PUT engine: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT engine status = %d", resp.StatusCode)
	}
	if got := statusOf(t, addr); len(got.Sources) != 1 || got.Sources[0].Kind != "engine" || !got.Sources[0].Available {
		t.Fatalf("engine source = %+v", got.Sources)
	}
	// The console edit is written back through the persist callback, which is
	// what main wires to config.WriteHubConfig.
	if len(persisted.Engines) != 1 || persisted.Engines[0].Path != enginePath || persisted.Engines[0].MaxSessions != 2 {
		t.Fatalf("persisted engines = %+v", persisted.Engines)
	}
	if got := server.Engines(); len(got) != 1 || got[0].Path != enginePath {
		t.Fatalf("in-memory engines = %+v", got)
	}
	stop()
}

func TestProviderTogglePersists(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "state.json")
	addr, stop := testutil.StartHubWithState(t, hub.DefaultConfig(), statePath)
	defer stop()

	dialProvider(t, addr, "node-a", 1, nil)
	if !testutil.WaitFor(t, 5*time.Second, func() bool {
		s := statusOf(t, addr)
		return len(s.Sources) == 1 && s.Sources[0].Enabled
	}) {
		t.Fatalf("provider never joined: %+v", statusOf(t, addr).Sources)
	}

	req, _ := http.NewRequest(http.MethodPatch,
		"http://"+addr+"/api/providers?node=node-a", strings.NewReader(`{"disabled":true}`))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("PATCH provider: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH status = %d", resp.StatusCode)
	}
	if !testutil.WaitFor(t, 5*time.Second, func() bool {
		s := statusOf(t, addr)
		return len(s.Sources) == 1 && !s.Sources[0].Enabled
	}) {
		t.Fatalf("provider stayed enabled")
	}

	data, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("state file: %v", err)
	}
	if !strings.Contains(string(data), "node-a") {
		t.Fatalf("state file does not remember the choice: %s", data)
	}
}

func statusOf(t *testing.T, addr string) hub.StatusSnapshot {
	t.Helper()
	resp, err := http.Get("http://" + addr + "/api/status")
	if err != nil {
		t.Fatalf("GET status: %v", err)
	}
	defer resp.Body.Close()
	var snap hub.StatusSnapshot
	if err := json.NewDecoder(resp.Body).Decode(&snap); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	return snap
}

func TestMultipleEnginesAndToggles(t *testing.T) {
	engineA := testutil.FakeEngine(t)
	engineB := testutil.FakeEngine(t)
	cfg := hub.DefaultConfig()
	cfg.Engines = []hub.EngineConfig{
		{ID: "alpha", Path: engineA, MaxSessions: 1, ReadyTimeout: 5 * time.Second},
		{ID: "beta", Path: engineB, MaxSessions: 1, ReadyTimeout: 5 * time.Second},
	}
	addr, stop := testutil.StartHub(t, cfg)
	defer stop()

	// Two consumers fill the two engines, one each.
	c1 := dialConsumer(t, addr)
	c2 := dialConsumer(t, addr)
	if !testutil.WaitFor(t, 5*time.Second, func() bool {
		s := statusOf(t, addr)
		if len(s.Sources) != 2 || s.Sources[0].Load != 1 || s.Sources[1].Load != 1 || len(s.Sessions) != 2 {
			return false
		}
		for _, x := range s.Sessions {
			if x.Backend == "" {
				return false
			}
		}
		return true
	}) {
		t.Fatalf("engines not both bound: %+v / %+v", statusOf(t, addr).Sources, statusOf(t, addr).Sessions)
	}
	bound := map[string]bool{}
	for _, x := range statusOf(t, addr).Sessions {
		bound[x.Backend] = true
	}
	if !bound["engine:alpha"] || !bound["engine:beta"] {
		t.Fatalf("sessions bound to %v", bound)
	}
	_ = c1

	// Disable beta; a third consumer must not get its seat.
	putEngines(t, addr, `[
	  {"id":"alpha","path":"`+engineA+`","max_sessions":1},
	  {"id":"beta","path":"`+engineB+`","max_sessions":1,"disabled":true}
	]`)
	c3 := dialConsumer(t, addr)
	if err := c3.Send("go depth 1"); err != nil {
		t.Fatalf("send: %v", err)
	}
	expectLine(t, c3.Outputs(), 5*time.Second, func(s string) bool {
		return strings.Contains(s, "no compute available")
	})

	// Free beta's only seat, then re-enable it: an existing session keeps the
	// engine it was bound to, so the seat only comes back when c2 leaves.
	_ = c2.Close()
	if !testutil.WaitFor(t, 5*time.Second, func() bool {
		for _, x := range statusOf(t, addr).Sources {
			if x.Kind == "engine" && x.ID == "beta" {
				return x.Load == 0
			}
		}
		return false
	}) {
		t.Fatalf("beta seat never released: %+v", statusOf(t, addr).Sources)
	}
	putEngines(t, addr, `[
	  {"id":"alpha","path":"`+engineA+`","max_sessions":1},
	  {"id":"beta","path":"`+engineB+`","max_sessions":1}
	]`)
	if err := c3.Send("isready"); err != nil {
		t.Fatalf("send: %v", err)
	}
	expectLine(t, c3.Outputs(), 5*time.Second, func(s string) bool { return s == "readyok" })
}

func TestEngineListRejectsMissingBinary(t *testing.T) {
	addr, stop := testutil.StartHub(t, hub.DefaultConfig())
	defer stop()

	req, _ := http.NewRequest(http.MethodPut, "http://"+addr+"/api/engines",
		strings.NewReader(`[{"path":"/nonexistent/engine"}]`))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("PUT engines: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}
}

func putEngines(t *testing.T, addr, body string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPut, "http://"+addr+"/api/engines", strings.NewReader(body))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("PUT engines: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		data, _ := io.ReadAll(resp.Body)
		t.Fatalf("PUT engines = %d: %s", resp.StatusCode, data)
	}
}

func TestAdminTokenGuardsAdminSurface(t *testing.T) {
	cfg := hub.DefaultConfig()
	cfg.AdminToken = "s3cret"
	addr, stop := testutil.StartHub(t, cfg)
	defer stop()

	// Public views stay open.
	if code := getStatus(t, "http://"+addr+"/api/status", ""); code != http.StatusOK {
		t.Fatalf("status without token = %d, want 200", code)
	}
	if code := getStatus(t, "http://"+addr+"/api/guide", ""); code != http.StatusOK {
		t.Fatalf("guide without token = %d, want 200", code)
	}

	// The admin surface does not.
	if code := getStatus(t, "http://"+addr+"/api/engines", ""); code != http.StatusUnauthorized {
		t.Fatalf("engines without token = %d, want 401", code)
	}
	if code := getStatus(t, "http://"+addr+"/api/engines", "wrong"); code != http.StatusUnauthorized {
		t.Fatalf("engines with wrong token = %d, want 401", code)
	}
	if code := getStatus(t, "http://"+addr+"/api/engines", "s3cret"); code != http.StatusOK {
		t.Fatalf("engines with token = %d, want 200", code)
	}

	// The console learns it must ask for a token.
	resp, err := http.Get("http://" + addr + "/api/guide")
	if err != nil {
		t.Fatalf("GET guide: %v", err)
	}
	defer resp.Body.Close()
	var guide map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&guide); err != nil {
		t.Fatalf("decode guide: %v", err)
	}
	if guide["admin"] != true {
		t.Fatalf("guide admin = %v, want true", guide["admin"])
	}
}

func getStatus(t *testing.T, url, token string) int {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if token != "" {
		req.Header.Set("X-Admin-Token", token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	return resp.StatusCode
}

// TestProviderSlotLeavesPoolWhenLinkCloses guards the console's liveness: a
// compute machine that hung up must stop being advertised at once, not on the
// next session's take.
func TestProviderSlotLeavesPoolWhenLinkCloses(t *testing.T) {
	addr, stop := testutil.StartHub(t, hub.DefaultConfig())
	defer stop()

	l := dialProvider(t, addr, "node-gone", 1, nil)
	if !testutil.WaitFor(t, 5*time.Second, func() bool {
		s := statusOf(t, addr)
		return len(s.Sources) == 1 && s.Sources[0].Available && s.Sources[0].Parked == 1
	}) {
		t.Fatalf("provider never parked: %+v", statusOf(t, addr).Sources)
	}

	if err := l.Close(); err != nil {
		t.Fatalf("close provider: %v", err)
	}
	if !testutil.WaitFor(t, 2*time.Second, func() bool {
		return len(statusOf(t, addr).Sources) == 0
	}) {
		t.Fatalf("provider still listed after its link closed: %+v", statusOf(t, addr).Sources)
	}
}

// A relative engine path is resolved against the directory holding hub.toml,
// so the config keeps working when the hub is launched from elsewhere (a
// supervisor unit, a systemd unit, a different shell).
func TestRelativeEnginePathResolvesAgainstBaseDir(t *testing.T) {
	dir := t.TempDir()
	data, err := os.ReadFile(testutil.FakeEngine(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "fakefish"), data, 0o755); err != nil {
		t.Fatal(err)
	}

	cfg := hub.DefaultConfig()
	cfg.BaseDir = dir
	cfg.Engines = []hub.EngineConfig{{
		Path:         "fakefish",
		MaxSessions:  1,
		ReadyTimeout: 5 * time.Second,
	}}
	addr, stop := testutil.StartHub(t, cfg)
	defer stop()

	l := dialConsumer(t, addr)
	if err := l.Send("uci"); err != nil {
		t.Fatalf("send uci: %v", err)
	}
	expectLine(t, l.Outputs(), 5*time.Second, func(s string) bool { return s == "uciok" })
}
