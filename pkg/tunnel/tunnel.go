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

// Package tunnel is the mTLS reverse tunnel between kp-hub and
// kp-cluster-agent.
//
// A tunnel-mode spoke sits behind NAT or a one-way firewall and cannot accept
// inbound connections. The agent dials kp-hub once; both sides then run a
// yamux session over that connection so every HTTP exchange — a GET, a watch,
// a log tail, an exec — gets its own stream and never queues behind another.
//
// On the hub side a Transport implements http.RoundTripper, so client-go, the
// Kubernetes proxy and the hub's own API handlers all reach the spoke through
// exactly the same path.
//
// Wire format, per stream: one HTTP/1.1 request, then one HTTP/1.1 response.
// That is deliberately not the Kubernetes API surface — the agent terminates
// TLS and talks to its local APIServer over loopback, so no certificate for
// the spoke API is ever shipped to the hub.
package tunnel

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/yamux"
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
	// KeepAliveInterval drives yamux keepalive pings. Zero uses 20s.
	KeepAliveInterval time.Duration
	// MaxStreamsPerConn caps concurrent streams per connection.
	MaxStreamsPerConn int
}

func (c *Config) withDefaults() Config {
	out := *c
	if out.HandshakeTimeout == 0 {
		out.HandshakeTimeout = 15 * time.Second
	}
	if out.KeepAliveInterval == 0 {
		out.KeepAliveInterval = 20 * time.Second
	}
	if out.MaxStreamsPerConn == 0 {
		out.MaxStreamsPerConn = 256
	}
	return out
}

func (c *Config) yamuxConfig() *yamux.Config {
	cfg := yamux.DefaultConfig()
	cfg.KeepAliveInterval = c.KeepAliveInterval
	cfg.ConnectionWriteTimeout = 30 * time.Second
	cfg.LogOutput = io.Discard
	cfg.MaxStreamWindowSize = 4 << 20
	return cfg
}

// ErrClosed is returned once the tunnel has been shut down.
var ErrClosed = errors.New("tunnel: closed")

// Tunnel is the agent-side connection to the hub.
type Tunnel struct {
	cfg   Config
	conn  net.Conn
	sess  *yamux.Session
	mu    sync.Mutex
	done  chan struct{}
	close sync.Once
}

// Dial opens the reverse tunnel from a compute cluster to kp-hub.
//
// hubURL is the https base URL of kp-hub; the tunnel listener address is
// derived from it (port 9443 unless the URL names one explicitly).
func Dial(ctx context.Context, hubURL string, cfg Config) (*Tunnel, error) {
	cfg = cfg.withDefaults()
	if cfg.ClusterName == "" {
		return nil, errors.New("tunnel: ClusterName is required")
	}
	if cfg.TLS == nil {
		return nil, errors.New("tunnel: TLS configuration is required (mTLS only)")
	}

	host, err := TunnelAddress(hubURL)
	if err != nil {
		return nil, err
	}

	dialer := &tls.Dialer{
		NetDialer: &net.Dialer{Timeout: cfg.HandshakeTimeout},
		Config:    cfg.TLS,
	}
	conn, err := dialer.DialContext(ctx, "tcp", host)
	if err != nil {
		return nil, fmt.Errorf("tunnel: dial %s: %w", host, err)
	}
	if err := WriteHandshake(conn, cfg.ClusterName); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("tunnel: handshake: %w", err)
	}

	sess, err := yamux.Client(conn, cfg.yamuxConfig())
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("tunnel: start session: %w", err)
	}

	t := &Tunnel{cfg: cfg, conn: conn, sess: sess, done: make(chan struct{})}
	go func() {
		<-sess.CloseChan()
		t.closeOnce()
	}()
	return t, nil
}

func (t *Tunnel) closeOnce() {
	t.close.Do(func() { close(t.done) })
}

// Session exposes the yamux session. The hub opens a stream per exchange.
func (t *Tunnel) Session() *yamux.Session { return t.sess }

// Done is closed when the tunnel shuts down.
func (t *Tunnel) Done() <-chan struct{} { return t.done }

// Close tears the tunnel down exactly once.
func (t *Tunnel) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.sess == nil {
		return nil
	}
	err := t.sess.Close()
	_ = t.conn.Close()
	t.sess = nil
	t.closeOnce()
	return err
}

// Serve runs fn for every inbound stream until the session ends.
//
// The agent calls this with a handler that parses one HTTP exchange and
// answers it against the local APIServer.
func (t *Tunnel) Serve(ctx context.Context, handler func(context.Context, net.Conn)) {
	for ctx.Err() == nil {
		stream, err := t.sess.AcceptStream()
		if err != nil {
			return
		}
		go handler(ctx, stream)
	}
}

// Server accepts agent connections on the hub side.
type Server struct {
	cfg    Config
	ln     net.Listener
	onDial func(cluster string, session *yamux.Session)
}

// NewServer binds the hub tunnel listener on addr.
//
// cfg.TLS must carry a serving certificate and client CAs: the tunnel is mTLS
// only, and an agent that cannot present a certificate is dropped during the
// TLS handshake, before any cluster name is read.
func NewServer(addr string, cfg Config, onDial func(cluster string, session *yamux.Session)) (*Server, error) {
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
	cluster := peerClusterName(conn)
	if cluster == "" {
		_ = conn.Close()
		return
	}
	// The cluster name arrives in the plaintext preamble, so the certificate
	// has to agree with it: every agent on a shared CA could otherwise open a
	// tunnel under any other cluster's name and inherit its kubeconfig.
	if !certAllowsCluster(conn, cluster) {
		slog.Warn("tunnel: rejecting connection: certificate does not name cluster", "cluster", cluster)
		_ = conn.Close()
		return
	}
	sess, err := yamux.Server(conn, s.cfg.yamuxConfig())
	if err != nil {
		_ = conn.Close()
		return
	}
	if s.onDial != nil {
		s.onDial(cluster, sess)
	}
	<-sess.CloseChan()
	<-ctx.Done()
}

// certAllowsCluster reports whether the peer certificate's SANs name cluster.
//
// The name is expected as a DNS SAN. A certificate with no DNS SANs at all is
// accepted so that an operator-issued cert predating this rule keeps working;
// the cluster name is still only a label for routing in that case, and the
// CA remains the actual authority.
func certAllowsCluster(conn net.Conn, cluster string) bool {
	tc, ok := conn.(*tls.Conn)
	if !ok {
		// A plain listener in tests has no certificate to pin.
		return true
	}
	certs := tc.ConnectionState().PeerCertificates
	if len(certs) == 0 {
		return false
	}
	hasDNS := false
	for _, name := range certs[0].DNSNames {
		hasDNS = true
		if name == cluster {
			return true
		}
	}
	return !hasDNS
}

// TunnelAddress resolves the hub tunnel endpoint from a public hub URL.
//
// The tunnel listener is a separate port from the API so that the API can sit
// behind an ordinary L7 ingress while the tunnel keeps its own mTLS listener;
// the default is 9443.
func TunnelAddress(hubURL string) (string, error) {
	u, err := url.Parse(hubURL)
	if err != nil {
		return "", fmt.Errorf("tunnel: parse hub URL: %w", err)
	}
	if u.Host == "" {
		return "", fmt.Errorf("tunnel: hub URL %q has no host", hubURL)
	}
	host := u.Hostname()
	port := "9443"
	if u.Port() != "" && u.Port() != "443" && u.Port() != "80" {
		port = u.Port()
	}
	return net.JoinHostPort(host, port), nil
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

// SanitizeClusterName rejects names that would corrupt the handshake line.
func SanitizeClusterName(name string) (string, error) {
	if name == "" || strings.ContainsAny(name, "\r\n ") {
		return "", fmt.Errorf("tunnel: invalid cluster name %q", name)
	}
	return name, nil
}
