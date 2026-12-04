// Package testutil provides shared fixtures for uci_hub tests: a fake UCI
// engine and helpers to start a Gateway and await lines.
package testutil

import (
	"bufio"
	"context"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"uci_hub/internal/gateway"
)

// fakeEngineSrc is a minimal UCI engine: handshake, options, a search that
// reports depth lines and a bestmove, and a Pikafish-style bench whose summary
// goes to stderr so tests can prove stderr reaches the client.
const fakeEngineSrc = `#!/bin/sh
if [ -n "${FAKE_ENGINE_PIDFILE:-}" ]; then echo $$ >> "$FAKE_ENGINE_PIDFILE"; fi
pos="position startpos"
while IFS= read -r line; do
  case "$line" in
    uci)
      printf 'id name FakeFish\n'
      printf 'id author uci_hub tests\n'
      printf 'option name Threads type spin default 1 min 1 max 128\n'
      printf 'option name Hash type spin default 16 min 1 max 4096\n'
      printf 'uciok\n'
      ;;
    isready) printf 'readyok\n' ;;
    setoption*) : ;;
    ucinewgame) pos="position startpos" ;;
    position*) pos="$line" ;;
    go*)
      printf 'info depth 1 score cp 12 nodes 100\n'
      printf 'info depth 2 score cp 24 nodes 400\n'
      printf 'info string state %s\n' "$pos"
      case "$line" in *bench*) tag=1 ;; *) tag= ;; esac
      printf 'bestmove e2e4%s ponder e7e5\n' "$tag"
      ;;
    stop) printf 'bestmove e2e4\n' ;;
    bench)
      sleep 0.2
      printf 'info depth 1 score cp 12 nodes 100\n'
      printf 'bestmove e2e4 ponder e7e5\n'
      {
        printf '===========================\n'
        printf 'Total time (ms) : 10\n'
        printf 'Nodes searched  : 100\n'
        printf 'Nodes/second    : 10000\n'
      } >&2
      ;;
    quit) exit 0 ;;
    *) : ;;
  esac
done
`

// FakeEngine writes the fake engine script and returns its path.
func FakeEngine(t testing.TB) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fakefish.sh")
	if err := os.WriteFile(path, []byte(fakeEngineSrc), 0o755); err != nil {
		t.Fatalf("testutil: write fake engine: %v", err)
	}
	return path
}

// DiscardLog returns a logger that drops everything unless UCI_HUB_TEST_LOG is
// set, in which case logs go to stderr (handy when a test hangs).
func DiscardLog() *slog.Logger {
	if os.Getenv("UCI_HUB_TEST_LOG") != "" {
		return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// StartGateway starts a Gateway on 127.0.0.1:0 and returns its address and a
// stop function.
func StartGateway(t testing.TB, cfg gateway.Config) (string, func()) {
	t.Helper()
	return StartGatewayWithState(t, cfg, "")
}

// StartGatewayWithState is StartGateway plus an admin state file.
func StartGatewayWithState(t testing.TB, cfg gateway.Config, statePath string) (string, func()) {
	t.Helper()
	_, addr, stop := StartGatewayServer(t, cfg, statePath)
	return addr, stop
}

// StartGatewayServer is StartGatewayWithState, returning the server too so a
// test can install callbacks or inspect it.
func StartGatewayServer(t testing.TB, cfg gateway.Config, statePath string) (*gateway.Server, string, func()) {
	t.Helper()
	cfg.Listen = "127.0.0.1:0"
	srv, err := gateway.NewWithState(cfg, DiscardLog(), statePath)
	if err != nil {
		t.Fatalf("testutil: new gateway: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		_ = srv.ListenAndServe(ctx)
		close(done)
	}()
	addr := WaitAddr(t, srv.Addr)
	stop := func() {
		cancel()
		_ = srv.Close()
		<-done
	}
	return srv, addr, stop
}

// WaitAddr waits for fn to report a bound address and returns it.
func WaitAddr(t testing.TB, fn func() string) string {
	t.Helper()
	var addr string
	if !WaitFor(t, 5*time.Second, func() bool {
		addr = fn()
		return addr != "" && !strings.HasSuffix(addr, ":0")
	}) {
		t.Fatalf("testutil: server did not bind, addr=%q", addr)
	}
	return addr
}

// ReadLines streams lines from r into a channel.
func ReadLines(r io.Reader) <-chan string {
	ch := make(chan string, 512)
	go func() {
		defer close(ch)
		scanner := bufio.NewScanner(r)
		scanner.Buffer(make([]byte, 64<<10), 4<<20)
		for scanner.Scan() {
			ch <- scanner.Text()
		}
	}()
	return ch
}

// WaitLine waits for a line matching match and returns it.
func WaitLine(ch <-chan string, d time.Duration, match func(string) bool) (string, bool) {
	timer := time.NewTimer(d)
	defer timer.Stop()
	for {
		select {
		case line, ok := <-ch:
			if !ok {
				return "", false
			}
			if match(line) {
				return line, true
			}
		case <-timer.C:
			return "", false
		}
	}
}

// CollectUntil reads lines until match returns true or the timeout expires,
// returning everything read (including the matching line).
func CollectUntil(ch <-chan string, d time.Duration, match func(string) bool) (lines []string, ok bool) {
	timer := time.NewTimer(d)
	defer timer.Stop()
	for {
		select {
		case line, more := <-ch:
			if !more {
				return lines, false
			}
			lines = append(lines, line)
			if match(line) {
				return lines, true
			}
		case <-timer.C:
			return lines, false
		}
	}
}

// WaitFor polls cond until it returns true or the timeout expires.
func WaitFor(t testing.TB, d time.Duration, cond func() bool) bool {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return cond()
}

// CountLines returns the number of non-empty lines in path (0 if missing).
func CountLines(path string) int {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	n := 0
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) != "" {
			n++
		}
	}
	return n
}

// FreeAddr reserves a free loopback address and releases it.
func FreeAddr(t testing.TB) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("testutil: free addr: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}
