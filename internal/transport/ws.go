// WebSocket transport for uci_net. Each WebSocket message carries exactly one
// JSON-encoded protocol.Message (no length-prefix; WS is already framed).
// ws:// / wss:// addresses are accepted by Dial. Callers that embed the WS
// handler inside a larger http.Server (e.g. the Hub) should use
// NewWSConn / AcceptWS directly.
package transport

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"nhooyr.io/websocket"

	"uci_hub/internal/protocol"
)

// ClientWSPath is the ws-ucinet endpoint. The console page served on "/" prints
// a command naming it; keeping it distinct from "/" makes browser noise easy to
// tell apart from real peers in logs.
const ClientWSPath = "/uci_net"

// WS is the WebSocket Transport. Dial accepts "ws://host:port[/path]";
// Listen starts a standalone HTTP server. The Hub embeds AcceptWS in its
// own mux instead, so WS and HTTP share one port.
type WS struct {
	// Path overrides ClientWSPath for Dial and the standalone Listen server.
	Path string
	// TLS configures wss:// dials (system roots when nil). The Hub itself
	// serves plain HTTP and expects a reverse proxy to terminate TLS.
	TLS *tls.Config
}

func (w WS) wsPath() string {
	if w.Path != "" {
		return w.Path
	}
	return ClientWSPath
}

// Dial opens a WebSocket connection to addr.
func (w WS) Dial(ctx context.Context, addr string) (Conn, error) {
	u := buildWSURL(addr, w.wsPath())
	tr := proxyTransport()
	if w.TLS != nil {
		tr.TLSClientConfig = w.TLS
	}
	wc, _, err := websocket.Dial(ctx, u, &websocket.DialOptions{
		CompressionMode: websocket.CompressionDisabled,
		HTTPClient:      &http.Client{Transport: tr},
	})
	if err != nil {
		return nil, fmt.Errorf("transport ws: dial %s: %w", addr, err)
	}
	wc.SetReadLimit(int64(protocol.MaxPayload) + 1)
	return newWSConn(wc, nil, wsAddr{s: addr}), nil
}

// Listen starts a standalone HTTP/WS server on addr.
func (w WS) Listen(addr string) (Listener, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	wl := newWSListener(ln.Addr())
	path := w.wsPath()
	mux := http.NewServeMux()
	mux.HandleFunc(path, func(rw http.ResponseWriter, r *http.Request) {
		AcceptWS(rw, r, wl)
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	return wl, nil
}

// AcceptWS upgrades an HTTP request to a WebSocket connection and delivers it
// to the listener. Used by the Hub's HTTP mux.
func AcceptWS(rw http.ResponseWriter, r *http.Request, wl *WSListener) {
	wc, err := websocket.Accept(rw, r, &websocket.AcceptOptions{
		InsecureSkipVerify: false,
	})
	if err != nil {
		return
	}
	wc.SetReadLimit(int64(protocol.MaxPayload) + 1)
	conn := newWSConn(wc, nil, wsAddr{s: r.RemoteAddr})
	wl.Deliver(conn)
}

// --- wsConn -----------------------------------------------------------------

type wsConn struct {
	wc         *websocket.Conn
	local      net.Addr
	remote     net.Addr
	wmu        sync.Mutex
	deadlineNS atomic.Int64 // unix nanos; 0 = no deadline
}

func newWSConn(wc *websocket.Conn, local, remote net.Addr) *wsConn {
	if local == nil {
		local = wsAddr{}
	}
	if remote == nil {
		remote = wsAddr{}
	}
	return &wsConn{wc: wc, local: local, remote: remote}
}

func (c *wsConn) ReadMessage() (*protocol.Message, error) {
	ctx := context.Background()
	if ns := c.deadlineNS.Load(); ns > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, time.Unix(0, ns))
		defer cancel()
	}
	_, payload, err := c.wc.Read(ctx)
	if err != nil {
		return nil, err
	}
	if len(payload) > protocol.MaxPayload {
		return nil, protocol.ErrFrameTooLarge
	}
	var m protocol.Message
	if err := json.Unmarshal(payload, &m); err != nil {
		return nil, fmt.Errorf("transport ws: decode: %w", err)
	}
	if m.Type == "" {
		return nil, errors.New("transport ws: frame has no message type")
	}
	return &m, nil
}

func (c *wsConn) WriteMessage(m *protocol.Message) error {
	payload, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("transport ws: encode: %w", err)
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return c.wc.Write(ctx, websocket.MessageBinary, payload)
}

// Ping sends a WebSocket control-frame ping and waits for the pong. Control
// frames travel below the JSON envelope, so a peer answers them from its read
// loop even while it is idle on the protocol level. When the socket is
// half-open (peer slept, cable pulled, NAT dropped the mapping) the pong never
// comes and ctx's deadline is what reports the link dead.
func (c *wsConn) Ping(ctx context.Context) error {
	return c.wc.Ping(ctx)
}

// Close tears the connection down without waiting for the peer's close frame.
// Orderly shutdown is the protocol's own CLOSE message; blocking on the
// WebSocket close handshake just stalls every caller when a peer has already
// gone away.
func (c *wsConn) Close() error {
	return c.wc.CloseNow()
}

func (c *wsConn) LocalAddr() net.Addr  { return c.local }
func (c *wsConn) RemoteAddr() net.Addr { return c.remote }

func (c *wsConn) SetReadDeadline(t time.Time) error {
	if t.IsZero() {
		c.deadlineNS.Store(0)
	} else {
		c.deadlineNS.Store(t.UnixNano())
	}
	return nil
}

// --- WSListener -------------------------------------------------------------

// WSListener is a channel-based Listener fed by an HTTP handler upgrading WS
// connections. It is exported so the Hub can use it from its HTTP mux.
type WSListener struct {
	ch   chan Conn
	once sync.Once
	done chan struct{}
	addr net.Addr
}

func newWSListener(addr net.Addr) *WSListener {
	return &WSListener{
		ch:   make(chan Conn, 64),
		done: make(chan struct{}),
		addr: addr,
	}
}

// NewWSListener creates a WSListener for the given addr.
func NewWSListener(addr net.Addr) *WSListener { return newWSListener(addr) }

// Deliver is called by the HTTP handler when a new WS conn is upgraded.
func (l *WSListener) Deliver(c Conn) {
	select {
	case l.ch <- c:
	case <-l.done:
		_ = c.Close()
	}
}

func (l *WSListener) Accept() (Conn, error) {
	select {
	case c, ok := <-l.ch:
		if !ok {
			return nil, net.ErrClosed
		}
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *WSListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *WSListener) Addr() net.Addr { return l.addr }

// --- helpers ----------------------------------------------------------------

type wsAddr struct{ s string }

func (a wsAddr) Network() string { return "ws" }
func (a wsAddr) String() string  { return a.s }

// proxyTransport follows the standard HTTP(S)_PROXY / NO_PROXY variables, but
// only for addresses Go's ProxyFromEnvironment does not special-case. Loopback
// names (localhost, 127.0.0.1, ::1) never go through a proxy: a provider link
// to a hub on the same machine, or a shell aimed at a local hub, means
// "this machine", and no "add it to NO_PROXY" advice helps a chess GUI that
// passes no arguments. LAN names and IPs keep the standard behaviour, so an
// https_proxy exported for the whole host still reaches a remote hub.
func proxyTransport() *http.Transport {
	return &http.Transport{
		Proxy: func(req *http.Request) (*url.URL, error) {
			if isLoopbackHost(req.URL.Hostname()) {
				return nil, nil
			}
			return http.ProxyFromEnvironment(req)
		},
	}
}

// isLoopbackHost reports whether host names this machine.
func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// WithPath returns addr with the given ws-ucinet path, replacing a bare host
// or an explicitly dialed endpoint. A directory part in front of the endpoint
// is kept, because the hub may sit behind a reverse proxy that mounts it
// under a prefix such as /uci_hub.
func WithPath(addr, path string) string {
	if !strings.Contains(addr, "://") {
		addr = "ws://" + addr
	}
	scheme, rest, _ := strings.Cut(addr, "://")
	// Query and fragment belong to the old endpoint, not to the dialed one.
	if i := strings.IndexAny(rest, "?#"); i >= 0 {
		rest = rest[:i]
	}
	host, p, _ := strings.Cut(rest, "/")
	// An explicit path is rewritten to the client endpoint so the shell never
	// shares a URL that others may fetch; only the mount prefix survives.
	dir := ""
	if i := strings.LastIndex(p, "/"); i >= 0 {
		dir = p[:i+1]
	}
	return scheme + "://" + host + "/" + dir + strings.TrimPrefix(path, "/")
}

func buildWSURL(addr, defaultPath string) string {
	if !strings.Contains(addr, "://") {
		addr = "ws://" + addr
	}
	// Append default path when no path is present.
	after := strings.SplitN(addr, "://", 2)
	if len(after) == 2 && !strings.Contains(after[1], "/") {
		addr += defaultPath
	}
	return addr
}
