package link_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"uci_hub/internal/link"
	"uci_hub/internal/protocol"
	"uci_hub/internal/transport"
)

// pair starts a WS listener and one accepted link plus one dialed link.
func pair(t *testing.T, dial link.DialConfig, server link.ServerConfig) (client, peer *link.Link) {
	t.Helper()
	tr := transport.WS{}
	ln, err := tr.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	type accepted struct {
		l   *link.Link
		err error
	}
	ch := make(chan accepted, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			ch <- accepted{err: err}
			return
		}
		l, err := link.Accept(conn, server)
		ch <- accepted{l: l, err: err}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client, err = link.Dial(ctx, tr, ln.Addr().String(), dial)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	select {
	case a := <-ch:
		if a.err != nil {
			t.Fatalf("accept: %v", a.err)
		}
		peer = a.l
		t.Cleanup(func() { _ = peer.Close() })
	case <-ctx.Done():
		t.Fatal("accept timed out")
	}
	return client, peer
}

func TestHandshakeAndLines(t *testing.T) {
	client, peer := pair(t,
		link.DialConfig{Role: protocol.RoleConsumer, PingInterval: time.Second, IdleTimeout: 5 * time.Second},
		link.ServerConfig{})

	if client.Role() != protocol.RoleConsumer || peer.Role() != protocol.RoleConsumer {
		t.Fatalf("roles = %q %q", client.Role(), peer.Role())
	}
	if client.SessionID() == "" || client.SessionID() != peer.SessionID() {
		t.Fatalf("session ids = %q %q", client.SessionID(), peer.SessionID())
	}

	if err := client.Send("position startpos"); err != nil {
		t.Fatalf("send: %v", err)
	}
	select {
	case line := <-peer.Commands():
		if line != "position startpos" {
			t.Fatalf("command = %q", line)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("command never arrived")
	}

	if err := peer.SendOutput("bestmove e2e4"); err != nil {
		t.Fatalf("send output: %v", err)
	}
	select {
	case line := <-client.Outputs():
		if line != "bestmove e2e4" {
			t.Fatalf("output = %q", line)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("output never arrived")
	}
}

func TestProviderRoleIsEchoed(t *testing.T) {
	client, peer := pair(t,
		link.DialConfig{Role: protocol.RoleProvider, NodeID: "node-1", MaxSessions: 3,
			PingInterval: time.Second, IdleTimeout: 5 * time.Second},
		link.ServerConfig{})

	if peer.Role() != protocol.RoleProvider || peer.NodeID() != "node-1" || peer.MaxSessions() != 3 {
		t.Fatalf("peer hello = role %q node %q cap %d", peer.Role(), peer.NodeID(), peer.MaxSessions())
	}
	if client.Role() != protocol.RoleProvider {
		t.Fatalf("client role = %q", client.Role())
	}
}

func TestAuth(t *testing.T) {
	ln, err := transport.WS{}.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	go func() {
		if conn, err := ln.Accept(); err == nil {
			_, _ = link.Accept(conn, link.ServerConfig{Token: "sesame"})
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err = link.Dial(ctx, transport.WS{}, ln.Addr().String(), link.DialConfig{Token: "wrong"})
	if !errors.Is(err, link.ErrAuth) {
		t.Fatalf("dial with a wrong token = %v, want ErrAuth", err)
	}
}

func TestProviderRequiresNodeID(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, err := link.Dial(ctx, transport.WS{}, "127.0.0.1:1", link.DialConfig{Role: protocol.RoleProvider})
	if err == nil {
		t.Fatal("provider dial without a node id should fail")
	}
}

func TestKeepaliveKeepsLinkAlive(t *testing.T) {
	client, peer := pair(t,
		link.DialConfig{PingInterval: 50 * time.Millisecond, IdleTimeout: 500 * time.Millisecond},
		link.ServerConfig{IdleTimeout: 500 * time.Millisecond})

	// The client pings, the server answers, both sides stay open well past the
	// idle timeout.
	time.Sleep(1200 * time.Millisecond)
	if !client.Alive() || !peer.Alive() {
		t.Fatalf("link died: client=%v peer=%v", client.Alive(), peer.Alive())
	}
}
