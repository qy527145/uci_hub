package transport_test

import (
	"context"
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
		want := protocol.LineMessage(protocol.TypeUCIIn, "s1", 0, line)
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
