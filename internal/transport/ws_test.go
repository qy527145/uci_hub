package transport_test

import (
	"context"
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"uci_hub/internal/protocol"
	"uci_hub/internal/transport"
)

func TestWSRoundTrip(t *testing.T) {
	tr := transport.WS{}
	ln, err := tr.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer ln.Close()

	accepted := make(chan transport.Conn, 1)
	go func() {
		c, err := ln.Accept()
		if err == nil {
			accepted <- c
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// A bare host:port is normalized to ws:// by the transport.
	client, err := tr.Dial(ctx, ln.Addr().String())
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer client.Close()

	var server transport.Conn
	select {
	case server = <-accepted:
	case <-ctx.Done():
		t.Fatal("accept timed out")
	}
	defer server.Close()

	for _, line := range []string{"uci", "position startpos moves e2e4", "go depth 1"} {
		want := protocol.LineMessage(protocol.TypeUCIIn, "s1", line)
		if err := client.WriteMessage(want); err != nil {
			t.Fatalf("client write: %v", err)
		}
		got, err := server.ReadMessage()
		if err != nil {
			t.Fatalf("server read: %v", err)
		}
		gotLine, err := got.Line()
		if err != nil {
			t.Fatalf("Line: %v", err)
		}
		if gotLine != line || got.Type != protocol.TypeUCIIn {
			t.Fatalf("got %s %q, want UCI_IN %q", got.Type, gotLine, line)
		}
	}

	if err := server.SetReadDeadline(time.Now().Add(50 * time.Millisecond)); err != nil {
		t.Fatalf("SetReadDeadline: %v", err)
	}
	if _, err := server.ReadMessage(); err == nil {
		t.Fatal("expected read deadline error")
	}
}

func TestDialFailure(t *testing.T) {
	tr := transport.WS{}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := tr.Dial(ctx, "127.0.0.1:1"); err == nil {
		t.Fatal("expected dial error")
	}
}

// TestDialLoopbackIgnoresProxy proves the proxy env cannot capture a link to a
// gateway on this machine: with a dead http_proxy set, a loopback dial must
// still reach the local WS server rather than fail through the proxy.
func TestDialLoopbackIgnoresProxy(t *testing.T) {
	t.Setenv("http_proxy", "http://127.0.0.1:1")
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	ln, err := (transport.WS{}).Listen("127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err == nil {
			defer c.Close()
			m, err := c.ReadMessage()
			if err == nil {
				_ = c.WriteMessage(m)
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, err := (transport.WS{}).Dial(ctx, ln.Addr().String())
	if err != nil {
		t.Fatalf("loopback dial went through the proxy: %v", err)
	}
	defer conn.Close()
	msg := protocol.MustJSON(protocol.TypePing, struct{}{})
	if err := conn.WriteMessage(msg); err != nil {
		t.Fatalf("write: %v", err)
	}
	got, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got.Type != protocol.TypePing {
		t.Fatalf("echo type = %q", got.Type)
	}
}

func TestWithPathKeepsProxyPrefix(t *testing.T) {
	cases := map[string]string{
		// Bare host gets the client endpoint appended.
		"127.0.0.1:11717":       "ws://127.0.0.1:11717/uci_net",
		"ws://127.0.0.1:11717":  "ws://127.0.0.1:11717/uci_net",
		"ws://127.0.0.1:11717/": "ws://127.0.0.1:11717/uci_net",
		// An explicit endpoint is rewritten to the client endpoint.
		"ws://host:11717/ws":           "ws://host:11717/uci_net",
		"ws://host:11717/ucinet":       "ws://host:11717/uci_net",
		"ws://host:11717/uci_net":      "ws://host:11717/uci_net",
		"ws://host:11717/ws?session=1": "ws://host:11717/uci_net",
		// A reverse-proxy mount prefix survives the rewrite.
		"ws://host/uci_gateway/uci_net": "ws://host/uci_gateway/uci_net",
		"ws://host/uci_gateway/":        "ws://host/uci_gateway/uci_net",
		"wss://host/uci_gateway/ws?t=1": "wss://host/uci_gateway/uci_net",
		"ws://host/a/b":                 "ws://host/a/uci_net",
	}
	for in, want := range cases {
		if got := transport.WithPath(in, transport.ClientWSPath); got != want {
			t.Errorf("WithPath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDialWSSInsecure(t *testing.T) {
	wl := transport.NewWSListener(nil)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		transport.AcceptWS(rw, r, wl)
	}))
	defer srv.Close()

	tr := transport.WS{TLS: &tls.Config{InsecureSkipVerify: true}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	addr := strings.Replace(srv.URL, "https://", "wss://", 1) + transport.ClientWSPath
	conn, err := tr.Dial(ctx, addr)
	if err != nil {
		t.Fatalf("Dial wss: %v", err)
	}
	defer conn.Close()

	// The same dial without the opt-in must fail on the self-signed cert.
	if _, err := (transport.WS{}).Dial(ctx, addr); err == nil {
		t.Fatal("Dial wss without TLS options succeeded, want certificate error")
	}
}
