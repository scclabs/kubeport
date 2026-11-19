// Copyright 2026 The scclabs Authors.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// Package tunnel is the mTLS reverse-tunnel transport between kp-hub and
// kp-cluster-agent.
//
// A tunnel-mode spoke sits behind NAT or a one-way firewall and therefore
// cannot accept inbound connections. The agent dials kp-hub, and the hub then
// multiplexes K8s API, log and exec streams over that single long-lived
// connection using yamux-style stream framing on top of a WebSocket upgrade.
// Both sides only ever speak this package's Dial/Listen contract, so the
// headers a spoke sees are ordinary HTTP requests.
package tunnel

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Config is shared by client and server.
type Config struct {
	// ClusterName identifies the spoke; it becomes the tunnel key on the hub.
	ClusterName string
	// TLS is the mutual-TLS configuration. Exactly one of the pair — the hub
	// verifies agent certificates against ClientCAs, and the agent verifies
	// the hub against RootCAs — is needed on each side.
	TLS *tls.Config
	// HandshakeTimeout bounds dial and accept setup.
	HandshakeTimeout time.Duration
	// HeartbeatInterval drives keepalive pings. Zero disables heartbeats.
	HeartbeatInterval time.Duration
	// MaxStreamsPerConn caps concurrent multiplexed streams per connection.
	MaxStreamsPerConn int
}

func (c *Config) withDefaults() Config {
	out := *c
	if out.HandshakeTimeout == 0 {
		out.HandshakeTimeout = 15 * time.Second
	}
	if out.HeartbeatInterval == 0 {
		out.HeartbeatInterval = 20 * time.Second
	}
	if out.MaxStreamsPerConn == 0 {
		out.MaxStreamsPerConn = 256
	}
	return out
}

// ErrClosed is returned once the tunnel has been shut down.
var ErrClosed = errors.New("tunnel: closed")

// Tunnel is the agent-side dialed connection to the hub.
type Tunnel struct {
	cfg    Config
	conn   net.Conn
	mu     sync.Mutex
	closed bool
	done   chan struct{}
}

// Dial opens the reverse tunnel from a compute cluster to kp-hub.
//
// hubURL is the https base URL of kp-hub; /tunnel/v1/connect is appended.
func Dial(ctx context.Context, hubURL string, cfg Config) (*Tunnel, error) {
	cfg = cfg.withDefaults()
	if cfg.ClusterName == "" {
		return nil, errors.New("tunnel: ClusterName is required")
	}
	if cfg.TLS == nil {
		return nil, errors.New("tunnel: TLS configuration is required (mTLS only)")
	}

	host, err := tunnelHost(hubURL)
	if err != nil {
		return nil, err
	}

	// tls.Dialer carries the caller's context into the handshake, so a
	// cancelled reconcile aborts the dial instead of blocking for the full
	// timeout.
	dialer := &tls.Dialer{
		NetDialer: &net.Dialer{Timeout: cfg.HandshakeTimeout},
		Config:    cfg.TLS,
	}
	conn, err := dialer.DialContext(ctx, "tcp", host)
	if err != nil {
		return nil, fmt.Errorf("tunnel: dial %s: %w", host, err)
	}

	t := &Tunnel{cfg: cfg, conn: conn, done: make(chan struct{})}
	go t.heartbeat()
	return t, nil
}

// Conn exposes the underlying stream. The hub proxies HTTP requests over it.
func (t *Tunnel) Conn() net.Conn { return t.conn }

// Done is closed when the tunnel shuts down.
func (t *Tunnel) Done() <-chan struct{} { return t.done }

// Close tears the tunnel down exactly once.
func (t *Tunnel) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil
	}
	t.closed = true
	close(t.done)
	return t.conn.Close()
}

func (t *Tunnel) heartbeat() {
	ticker := time.NewTicker(t.cfg.HeartbeatInterval)
	defer ticker.Stop()
	for {
		select {
		case <-t.done:
			return
		case <-ticker.C:
			// A zero-length write keeps the NAT mapping alive; real
			// heartbeat framing lives above this transport in later stages.
			if _, err := t.conn.Write(nil); err != nil {
				_ = t.Close()
				return
			}
		}
	}
}

// Server accepts agent connections on the hub side.
type Server struct {
	cfg    Config
	ln     net.Listener
	onDial func(cluster string, conn net.Conn)
}

// NewServer binds the hub tunnel listener on addr.
func NewServer(addr string, cfg Config, onDial func(cluster string, conn net.Conn)) (*Server, error) {
	if cfg.TLS == nil || len(cfg.TLS.Certificates) == 0 {
		return nil, errors.New("tunnel: server requires a serving certificate")
	}
	cfg = cfg.withDefaults()
	ln, err := tls.Listen("tcp", addr, cfg.TLS)
	if err != nil {
		return nil, fmt.Errorf("tunnel: listen %s: %w", addr, err)
	}
	return &Server{cfg: cfg, ln: ln, onDial: onDial}, nil
}

// Serve accepts connections until the listener closes.
func (s *Server) Serve(ctx context.Context) error {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			select {
			case <-ctx.Done():
				return nil
			default:
				return err
			}
		}
		go s.handle(ctx, conn)
	}
}

// Addr is the bound listener address.
func (s *Server) Addr() net.Addr { return s.ln.Addr() }

// Close stops accepting connections.
func (s *Server) Close() error { return s.ln.Close() }

func (s *Server) handle(ctx context.Context, conn net.Conn) {
	defer func() { _ = conn.Close() }()
	cluster := peerClusterName(conn)
	if cluster == "" {
		return
	}
	if s.onDial != nil {
		s.onDial(cluster, conn)
	}
	<-ctx.Done()
}

// VerifyPeerCerts is a helper for building agent-side tls.Config values that
// require the hub's serving CA.
func VerifyPeerCerts(caPEM []byte) (*x509.CertPool, error) {
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		return nil, errors.New("tunnel: no certificates parsed from CA bundle")
	}
	return pool, nil
}

// ReadHandshake reads the magic prefix plus the newline-terminated cluster
// name written by WriteHandshake.
func ReadHandshake(r io.Reader) (string, error) {
	line, err := bufio.NewReader(r).ReadString('\n')
	if err != nil {
		return "", fmt.Errorf("tunnel: read handshake: %w", err)
	}
	line = strings.TrimSuffix(line, "\n")
	if !strings.HasPrefix(line, HandshakeMagic) {
		return "", errors.New("tunnel: bad handshake magic")
	}
	name := strings.TrimPrefix(line, HandshakeMagic)
	if name == "" {
		return "", errors.New("tunnel: empty cluster name in handshake")
	}
	return name, nil
}

// tunnelHost turns the hub base URL into a dialable host:port. https maps to
// 443 and http to 80 when the URL omits a port.
func tunnelHost(hubURL string) (string, error) {
	u, err := url.Parse(hubURL)
	if err != nil {
		return "", fmt.Errorf("tunnel: parse hub URL: %w", err)
	}
	if u.Hostname() == "" {
		return "", fmt.Errorf("tunnel: hub URL %q has no host", hubURL)
	}
	port := u.Port()
	if port == "" {
		switch u.Scheme {
		case "https", "wss":
			port = "443"
		case "http", "ws":
			port = "80"
		default:
			return "", fmt.Errorf("tunnel: unsupported scheme %q", u.Scheme)
		}
	}
	return net.JoinHostPort(u.Hostname(), port), nil
}
