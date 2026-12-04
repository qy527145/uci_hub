package shell_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"uci_hub/internal/gateway"
	"uci_hub/internal/shell"
	"uci_hub/internal/testutil"
)

type shellProc struct {
	in   *io.PipeWriter
	out  <-chan string
	done chan error
}

// startShell runs a shell with piped stdin/stdout.
func startShell(t *testing.T, cfg shell.Config) *shellProc {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan error, 1)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() {
		cancel()
		_ = inW.Close()
	})
	go func() {
		err := shell.Run(ctx, cfg, inR, outW, io.Discard)
		_ = outW.Close()
		done <- err
	}()
	return &shellProc{in: inW, out: testutil.ReadLines(outR), done: done}
}

func (p *shellProc) send(t *testing.T, line string) {
	t.Helper()
	if _, err := io.WriteString(p.in, line+"\n"); err != nil {
		t.Fatalf("write %q: %v", line, err)
	}
}

func expect(t *testing.T, ch <-chan string, d time.Duration, match func(string) bool) string {
	t.Helper()
	lines, ok := testutil.CollectUntil(ch, d, match)
	if !ok || len(lines) == 0 {
		t.Fatalf("expected a matching line within %s, got %v", d, lines)
	}
	return lines[len(lines)-1]
}

func clientConfig(addr string) shell.Config {
	cfg := shell.DefaultConfig()
	cfg.Addr = addr
	cfg.PingInterval = time.Second
	cfg.IdleTimeout = 5 * time.Second
	return cfg
}

func TestClientShellAgainstLocalEngine(t *testing.T) {
	cfg := gateway.DefaultConfig()
	cfg.Engines = []gateway.EngineConfig{{Path: testutil.FakeEngine(t), MaxSessions: 2, ReadyTimeout: 5 * time.Second}}
	addr, stop := testutil.StartGateway(t, cfg)
	defer stop()

	p := startShell(t, clientConfig(addr))
	p.send(t, "uci")
	expect(t, p.out, 5*time.Second, func(s string) bool { return s == "id name FakeFish" })
	expect(t, p.out, 5*time.Second, func(s string) bool { return s == "uciok" })

	p.send(t, "position startpos moves e2e4")
	p.send(t, "go depth 2")
	expect(t, p.out, 5*time.Second, func(s string) bool { return strings.HasPrefix(s, "bestmove e2e4") })

	p.send(t, "quit")
	select {
	case err := <-p.done:
		if err != nil {
			t.Fatalf("shell: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("shell did not exit after quit")
	}
}

func TestServerShellProvidesCompute(t *testing.T) {
	addr, stop := testutil.StartGateway(t, gateway.DefaultConfig())
	defer stop()

	scfg := clientConfig(addr)
	scfg.Mode = shell.ModeServer
	scfg.MaxSessions = 1
	scfg.Engine = shell.EngineConfig{Path: testutil.FakeEngine(t)}
	server := startShell(t, scfg)
	_ = server // stays up for the whole test

	if !testutil.WaitFor(t, 5*time.Second, func() bool {
		resp, err := httpGet(addr + "/api/status")
		return err == nil && strings.Contains(resp, `"kind":"provider"`) && strings.Contains(resp, `"parked":1`)
	}) {
		t.Fatal("compute shell never parked a provider slot")
	}

	p := startShell(t, clientConfig(addr))
	p.send(t, "uci")
	expect(t, p.out, 5*time.Second, func(s string) bool { return s == "id name FakeFish" })
	p.send(t, "go depth 1")
	expect(t, p.out, 5*time.Second, func(s string) bool { return strings.HasPrefix(s, "bestmove e2e4") })
}

func TestClientShellFallsBackWhileDisconnected(t *testing.T) {
	cfg := clientConfig(testutil.FreeAddr(t))
	cfg.PingInterval = time.Second
	p := startShell(t, cfg)

	p.send(t, "uci")
	line := expect(t, p.out, 5*time.Second, func(s string) bool { return s == "uciok" })
	if line != "uciok" {
		t.Fatalf("fallback line = %q", line)
	}
	p.send(t, "isready")
	expect(t, p.out, 5*time.Second, func(s string) bool { return s == "readyok" })
	p.send(t, "quit")
	select {
	case <-p.done:
	case <-time.After(5 * time.Second):
		t.Fatal("shell did not exit")
	}
}

func TestScriptedQuitDrainsSearch(t *testing.T) {
	cfg := gateway.DefaultConfig()
	cfg.Engines = []gateway.EngineConfig{{Path: testutil.FakeEngine(t), MaxSessions: 2, ReadyTimeout: 5 * time.Second}}
	addr, stop := testutil.StartGateway(t, cfg)
	defer stop()

	p := startShell(t, clientConfig(addr))
	p.send(t, "uci")
	expect(t, p.out, 5*time.Second, func(s string) bool { return s == "uciok" })
	p.send(t, "go depth 2")
	p.send(t, "quit")

	// A piped caller expects the answer before the process exits.
	expect(t, p.out, 5*time.Second, func(s string) bool { return strings.HasPrefix(s, "bestmove") })
	select {
	case <-p.done:
	case <-time.After(10 * time.Second):
		t.Fatal("shell did not exit")
	}
}

func TestBenchStderrReachesStdout(t *testing.T) {
	cfg := gateway.DefaultConfig()
	cfg.Engines = []gateway.EngineConfig{{Path: testutil.FakeEngine(t), MaxSessions: 2, ReadyTimeout: 5 * time.Second}}
	addr, stop := testutil.StartGateway(t, cfg)
	defer stop()

	p := startShell(t, clientConfig(addr))
	p.send(t, "bench")
	expect(t, p.out, 5*time.Second, func(s string) bool { return strings.Contains(s, "Nodes searched") })
}

// httpGet fetches a small JSON document as a string.
func httpGet(url string) (string, error) {
	if !strings.Contains(url, "://") {
		url = "http://" + url
	}
	resp, err := http.Get(url)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	return string(data), err
}

func TestQueuedCommandsFlushAfterConnect(t *testing.T) {
	// The shell starts before the gateway exists: `uci` is answered locally,
	// `go` is queued, and both must reach the engine once the link comes up.
	addr := testutil.FreeAddr(t)
	p := startShell(t, clientConfig(addr))

	p.send(t, "uci")
	expect(t, p.out, 5*time.Second, func(s string) bool { return s == "uciok" })
	p.send(t, "go depth 1")

	cfg := gateway.DefaultConfig()
	cfg.Listen = addr
	cfg.Engines = []gateway.EngineConfig{{Path: testutil.FakeEngine(t), MaxSessions: 2, ReadyTimeout: 5 * time.Second}}
	srv, err := gateway.New(cfg, testutil.DiscardLog())
	if err != nil {
		t.Fatalf("new gateway: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.ListenAndServe(ctx) }()
	defer srv.Close()

	expect(t, p.out, 10*time.Second, func(s string) bool { return strings.HasPrefix(s, "bestmove e2e4") })
}
