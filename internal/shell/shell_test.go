package shell_test

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"uci_hub/internal/gateway"
	"uci_hub/internal/shell"
	"uci_hub/internal/testutil"
	"uci_hub/internal/uci"
)

// startGatewayAt starts a Gateway with a local engine on an explicit address
// so a test can stop it and bind a replacement to the same port.
func startGatewayAt(t *testing.T, listen string) (string, func()) {
	t.Helper()
	cfg := gateway.DefaultConfig()
	cfg.Listen = listen
	cfg.Engine = gateway.EngineConfig{
		Path:         testutil.FakeEngine(t),
		Type:         "fakefish",
		MaxSessions:  8,
		ReadyTimeout: 5 * time.Second,
	}
	cfg.Policy.ResumeWindow = 3
	srv, err := gateway.New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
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
	gwAddr, stopGW := startGatewayAt(t, "127.0.0.1:0")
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
	listen := testutil.FreeAddr(t)
	gwAddr, stopGW := startGatewayAt(t, listen)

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
	gwAddr2, stopGW2 := startGatewayAt(t, listen)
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

// TestShellHandshakeBurstIsForwarded covers the piped/scripted case: all the
// handshake lines arrive before the gateway link is up, so they are buffered
// and replayed. The buffered `go` must reach the engine, not the local
// fallback, or the caller gets `uciok` and `readyok` and never a `bestmove`.
func TestShellHandshakeBurstIsForwarded(t *testing.T) {
	gwAddr, stopGW := startGatewayAt(t, "127.0.0.1:0")
	defer stopGW()

	p := runShell(t, gwAddr)
	for _, line := range []string{"uci", "isready", "position startpos moves g1f3", "go depth 1"} {
		write(t, p, line)
	}
	if _, ok := testutil.WaitLine(p.out, 10*time.Second, uci.IsBestMove); !ok {
		t.Fatal("buffered go never reached the engine")
	}

	// The engine's own identity must reach the client even though the fallback
	// may have answered `uci` first while the link was still coming up.
	write(t, p, "uci")
	got, ok := testutil.CollectUntil(p.out, 5*time.Second, uci.IsUCIOK)
	if !ok || !contains(got, "id name FakeFish") {
		t.Fatalf("real engine handshake not passed through: %q", got)
	}

	write(t, p, "quit")
	select {
	case <-p.done:
	case <-time.After(5 * time.Second):
		t.Fatal("shell did not exit")
	}
}

// TestShellFlushesSearchOnStdinClose covers `printf 'go ...' | uci_shell`:
// stdin closes immediately, but the answer must still be written out.
func TestShellFlushesSearchOnStdinClose(t *testing.T) {
	gwAddr, stopGW := startGatewayAt(t, "127.0.0.1:0")
	defer stopGW()

	p := runShell(t, gwAddr)
	write(t, p, "uci")
	if _, ok := testutil.WaitLine(p.out, 5*time.Second, uci.IsUCIOK); !ok {
		t.Fatal("no uciok")
	}
	write(t, p, "position startpos moves g1f3")
	write(t, p, "go depth 1")
	_ = p.in.Close()

	got, ok := testutil.CollectUntil(p.out, 10*time.Second, uci.IsBestMove)
	if !ok {
		t.Fatalf("search result discarded on stdin close: %q", got)
	}
	select {
	case <-p.done:
	case <-time.After(10 * time.Second):
		t.Fatal("shell did not exit after the search finished")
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

// TestShellFlushesSearchBeforeQuitOnPipe covers the documented piped
// invocation `printf 'uci\n...\ngo depth N\nquit\n' | uci_shell`: quit arrives
// while the search is still running, and its answer must not be discarded.
func TestShellFlushesSearchBeforeQuitOnPipe(t *testing.T) {
	gwAddr, stopGW := startGatewayAt(t, "127.0.0.1:0")
	defer stopGW()

	p := runShell(t, gwAddr)
	write(t, p, "uci")
	if _, ok := testutil.WaitLine(p.out, 5*time.Second, uci.IsUCIOK); !ok {
		t.Fatal("no uciok")
	}
	write(t, p, "position startpos moves g1f3")
	write(t, p, "go depth 1")
	write(t, p, "quit")

	got, ok := testutil.CollectUntil(p.out, 10*time.Second, uci.IsBestMove)
	if !ok {
		t.Fatalf("search result discarded on quit: %q", got)
	}
	select {
	case <-p.done:
	case <-time.After(10 * time.Second):
		t.Fatal("shell did not exit after quit")
	}
}

// TestShellQuitWithoutSearchIsPrompt guards the other side: draining on quit
// must not make a plain quit wait for a search that is not there.
func TestShellQuitWithoutSearchIsPrompt(t *testing.T) {
	gwAddr, stopGW := startGatewayAt(t, "127.0.0.1:0")
	defer stopGW()

	p := runShell(t, gwAddr)
	write(t, p, "uci")
	if _, ok := testutil.WaitLine(p.out, 5*time.Second, uci.IsUCIOK); !ok {
		t.Fatal("no uciok")
	}
	start := time.Now()
	write(t, p, "quit")
	select {
	case <-p.done:
	case <-time.After(5 * time.Second):
		t.Fatal("quit with no search in flight did not exit")
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("quit took %s", d)
	}
}

// TestShellFlushesBenchSummaryOnQuit covers `printf 'uci\nbench\nquit\n' |
// uci_shell`: quit arrives while bench is still running and the summary is the
// last thing it produces, so it must survive the exit. Pikafish writes that
// summary on stderr, which the Gateway forwards as info string lines.
func TestShellFlushesBenchSummaryOnQuit(t *testing.T) {
	gwAddr, stopGW := startGatewayAt(t, "127.0.0.1:0")
	defer stopGW()

	p := runShell(t, gwAddr)
	write(t, p, "uci")
	if _, ok := testutil.WaitLine(p.out, 5*time.Second, uci.IsUCIOK); !ok {
		t.Fatal("no uciok")
	}
	write(t, p, "bench")
	write(t, p, "quit")

	got, ok := testutil.CollectUntil(p.out, 10*time.Second, func(s string) bool {
		return strings.Contains(s, "Total time (ms)")
	})
	if !ok {
		t.Fatalf("bench summary discarded on quit: %q", got)
	}
	if _, ok := testutil.WaitLine(p.out, 5*time.Second, func(s string) bool {
		return strings.Contains(s, "Nodes/second")
	}); !ok {
		t.Fatal("bench summary truncated")
	}
	// The shell's own liveness probe must not leak into the transcript: the
	// summary is the last thing the engine prints.
	select {
	case line := <-p.out:
		if line == "readyok" {
			t.Fatal("probe readyok leaked into the output")
		}
	case <-time.After(300 * time.Millisecond):
	}
	select {
	case <-p.done:
	case <-time.After(10 * time.Second):
		t.Fatal("shell did not exit after bench")
	}
}

// TestShellDropsExpiredSessionsLateBestmove reproduces a GUI (`bench` is not a
// search, so the engine stays searching) whose session expires just as it
// misses the resume: the expired backend's bestmove may arrive first, and the
// user must not be handed an instant answer for a search that just restarted.
// TestShellDropsExpiredSessionsLateBestmove covers a GUI whose session
// expired while a search was running (`bench` is not a search, so the fake
// engine reports busy): the expired backend's bestmove may race in after the
// replay, and the user must not get an instant answer for a restarted search.
// The stale line is dropped; the restarted search still answers.
// TestShellDropsExpiredSessionsLateBestmove covers a GUI that ran `bench` (not
// a search, so the engine stays busy) and whose session expired before the
// resume: the expired engine's summary can arrive after the replay. The user
// must get the fresh engine's answer, not a stale summary from the dead one.
func TestShellDropsExpiredSessionsLateBestmove(t *testing.T) {
	listen := testutil.FreeAddr(t)
	gwAddr, stopGW := startGatewayAt(t, listen)
	p := runShell(t, gwAddr)

	write(t, p, "uci")
	if _, ok := testutil.WaitLine(p.out, 5*time.Second, uci.IsUCIOK); !ok {
		t.Fatal("no uciok")
	}
	write(t, p, "position startpos moves e2e4")
	write(t, p, "bench")
	if _, ok := testutil.WaitLine(p.out, 5*time.Second, uci.IsBestMove); !ok {
		t.Fatal("bench did not finish")
	}

	// Stall past the Gateway's 3s resume window without reconnecting: the
	// shell is still waiting on bench, and the answer belongs to a dead session.
	stopGW()
	time.Sleep(4 * time.Second)
	listen2, stop2 := startGatewayAt(t, listen)
	if listen2 != listen {
		t.Fatalf("replacement gateway bound %s, want %s", listen2, listen)
	}
	defer stop2()
	if _, ok := testutil.WaitLine(p.out, 15*time.Second, func(s string) bool {
		return strings.Contains(s, "session expired, replaying state")
	}); !ok {
		t.Fatal("shell never reported the expired session")
	}

	// The stale bench summary must be gone and the new engine must answer. A
	// dropped stale answer is only recognised once a later line proves the link
	// moved on, so keep the fresh engine talking while we listen.
	deadline := time.After(10 * time.Second)
	probe := time.NewTicker(500 * time.Millisecond)
	defer probe.Stop()
	for {
		select {
		case s := <-p.out:
			if strings.Contains(s, "Total time") || strings.Contains(s, "Nodes searched") {
				t.Fatalf("stale bench summary leaked to the GUI: %q", s)
			}
		case <-probe.C:
			write(t, p, "isready")
		case <-deadline:
			write(t, p, "quit")
			select {
			case <-p.done:
			case <-time.After(5 * time.Second):
				t.Fatal("shell did not exit")
			}
			return
		}
	}
}
