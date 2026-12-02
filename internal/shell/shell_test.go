package shell_test

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"uci_hub/internal/gateway"
	"uci_hub/internal/node"
	"uci_hub/internal/shell"
	"uci_hub/internal/testutil"
	"uci_hub/internal/transport"
	"uci_hub/internal/uci"
)

func startNode(t *testing.T) (addr string, stop func()) {
	t.Helper()
	cfg := node.DefaultConfig()
	cfg.EnginePath = testutil.FakeEngine(t)
	cfg.EngineType = "fakefish"
	cfg.MaxSessions = 8
	return testutil.StartNode(t, cfg)
}

// startGatewayAt starts a Gateway on an explicit address so a test can stop
// it and bind a replacement to the same port.
func startGatewayAt(t *testing.T, nodeAddr, listen string) (string, func()) {
	t.Helper()
	cfg := gateway.DefaultConfig()
	cfg.Listen = listen
	cfg.Backends = []gateway.BackendConfig{{Addr: nodeAddr, EngineType: "fakefish"}}
	cfg.Policy.ResumeWindow = 3
	srv, err := gateway.New(cfg, transport.TCP{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("new gateway: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		_ = srv.ListenAndServe(ctx)
		close(done)
	}()
	if !testutil.WaitFor(t, 5*time.Second, func() bool { return !strings.HasSuffix(srv.Addr(), ":0") }) {
		t.Fatalf("gateway did not bind %s", listen)
	}
	return srv.Addr(), func() {
		cancel()
		_ = srv.Close()
		<-done
	}
}

type shellProc struct {
	in   *io.PipeWriter
	out  <-chan string
	done <-chan error
}

func runShell(t *testing.T, addr string) *shellProc {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan error, 1)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() {
		done <- shell.Run(ctx, shell.Config{
			Addr:            addr,
			ReconnectWindow: 2 * time.Second,
			PingInterval:    500 * time.Millisecond,
			IdleTimeout:     5 * time.Second,
		}, inR, outW, io.Discard)
	}()
	return &shellProc{in: inW, out: testutil.ReadLines(outR), done: done}
}

func TestShellEndToEnd(t *testing.T) {
	nodeAddr, stopNode := startNode(t)
	defer stopNode()
	gwAddr, stopGW := startGatewayAt(t, nodeAddr, "127.0.0.1:0")
	defer stopGW()

	p := runShell(t, gwAddr)
	write(t, p, "uci")
	got, ok := testutil.CollectUntil(p.out, 5*time.Second, uci.IsUCIOK)
	if !ok || !contains(got, "id name FakeFish") {
		t.Fatalf("handshake not passed through: %q", got)
	}

	write(t, p, "isready")
	if _, ok := testutil.WaitLine(p.out, 3*time.Second, uci.IsReadyOK); !ok {
		t.Fatal("no readyok")
	}

	write(t, p, "position startpos moves g1f3 b8c6")
	write(t, p, "go depth 1")
	if _, ok := testutil.WaitLine(p.out, 5*time.Second, func(s string) bool {
		return strings.Contains(s, "info string state position startpos moves g1f3 b8c6")
	}); !ok {
		t.Fatal("engine did not see the position")
	}
	if _, ok := testutil.WaitLine(p.out, 5*time.Second, uci.IsBestMove); !ok {
		t.Fatal("no bestmove")
	}

	write(t, p, "quit")
	select {
	case err := <-p.done:
		if err != nil {
			t.Fatalf("shell exited with %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("shell did not exit on quit")
	}
}

func TestShellReplaysAfterGatewayRestart(t *testing.T) {
	nodeAddr, stopNode := startNode(t)
	defer stopNode()

	listen := testutil.FreeAddr(t)
	gwAddr, stopGW := startGatewayAt(t, nodeAddr, listen)

	p := runShell(t, gwAddr)
	write(t, p, "uci")
	if _, ok := testutil.WaitLine(p.out, 5*time.Second, uci.IsUCIOK); !ok {
		t.Fatal("no uciok")
	}
	write(t, p, "position startpos moves d2d4")
	write(t, p, "go depth 1")
	if _, ok := testutil.WaitLine(p.out, 5*time.Second, uci.IsBestMove); !ok {
		t.Fatal("first search failed")
	}

	// Restart the Gateway on the same address; its in-memory session table is
	// gone, so the shell must replay its snapshot onto a fresh backend.
	stopGW()
	gwAddr2, stopGW2 := startGatewayAt(t, nodeAddr, listen)
	defer stopGW2()
	if gwAddr2 != listen {
		t.Fatalf("replacement gateway bound %s, want %s", gwAddr2, listen)
	}

	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		write(t, p, "go depth 1")
		if _, ok := testutil.WaitLine(p.out, time.Second, func(s string) bool {
			return strings.Contains(s, "info string state position startpos moves d2d4")
		}); ok {
			write(t, p, "quit")
			select {
			case <-p.done:
			case <-time.After(5 * time.Second):
				t.Fatal("shell did not exit")
			}
			return
		}
	}
	t.Fatal("shell did not recover the position after gateway restart")
}

func TestShellLocalFallbackWhenDisconnected(t *testing.T) {
	p := runShell(t, testutil.FreeAddr(t)) // nothing listens here
	write(t, p, "uci")
	got, ok := testutil.CollectUntil(p.out, 3*time.Second, uci.IsUCIOK)
	if !ok || !contains(got, "id name uci_hub shell") {
		t.Fatalf("local fallback handshake missing: %q", got)
	}
	write(t, p, "isready")
	if _, ok := testutil.WaitLine(p.out, 3*time.Second, uci.IsReadyOK); !ok {
		t.Fatal("no local readyok")
	}
	write(t, p, "quit")
	select {
	case <-p.done:
	case <-time.After(5 * time.Second):
		t.Fatal("shell did not exit")
	}
}

func write(t *testing.T, p *shellProc, line string) {
	t.Helper()
	if _, err := io.WriteString(p.in, line+"\n"); err != nil {
		t.Fatalf("write %q: %v", line, err)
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
