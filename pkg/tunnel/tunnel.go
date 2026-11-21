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
// inbound connections. The agent dials kp-hub once; both sides then carry
// every HTTP exchange — a GET, a watch, a log tail, an exec — on its own
// stream so nothing queues behind anything else. That one-exchange-per-stream
// contract is what the hub's per-request impersonation and the per-exchange
// stream lifecycle depend on, and it is the same for both framings below.
//
// Two framings exist, chosen by ALPN on the shared listener:
//
//   - HTTP/2 (h2.go): the default. Real HTTP/2 over the mTLS connection, one
//     *stream* per exchange; the hub talks to the agent with net/http and the
//     agent answers with an http.Server.
//   - yamux (transport.go): the original. hashicorp/yamux, one *stream* per
//     exchange, framed onto a stream with hand-written request/response
//     serialisation. Kept so an agent built before ALPN still connects.
//
// On the hub side every Transport implements http.RoundTripper, so client-go,
// the Kubernetes proxy and the hub's own API handlers all reach the spoke
// through exactly the same path regardless of which framing was negotiated.
//
// Wire format, per exchange: one HTTP/1.1-shaped request, then one response.
// The yamux transport writes that shape literally; the h2 transport lets
// net/http carry it. That is deliberately not the Kubernetes API surface — the
// agent terminates TLS and talks to its local APIServer over loopback, so no
// certificate for the spoke API is ever shipped to the hub.
package tunnel

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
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
	// Transport is the framing preference: "auto" (ALPN decides, the default),
	// "h2" or "yamux".
	Transport string
	// HandshakeTimeout bounds dial and accept setup.
	HandshakeTimeout time.Duration
	// KeepAliveInterval drives yamux keepalive pings. Zero uses 20s.
	KeepAliveInterval time.Duration
	// MaxStreamsPerConn caps concurrent streams per connection.
	MaxStreamsPerConn int
	// HeartbeatInterval is how often an h2 agent pushes a heartbeat. Zero uses
	// 20s; a negative value disables it.
	HeartbeatInterval time.Duration
	// AgentVersion and AgentCommit are reported in every heartbeat.
	AgentVersion string
	AgentCommit  string
	// OnHeartbeat is the agent-side or hub-side observer for a heartbeat; the
	// hub uses it to record the beat on ManagedCluster status.
	OnHeartbeat HeartbeatHandler
	// Logger receives operational messages. Nil uses slog.Default.
	Logger *slog.Logger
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
	if out.HeartbeatInterval == 0 {
		out.HeartbeatInterval = 20 * time.Second
	}
	if out.Transport == "" {
		out.Transport = TransportAuto
	}
	return out
}

func (c *Config) yamuxConfig() *yamux.Config {
	cfg := yamux.DefaultConfig()
	cfg.KeepAliveInterval = c.KeepAliveInterval
	cfg.ConnectionWriteTimeout = 30 * time.Second
	cfg.LogOutput = discardWriter{}
	cfg.MaxStreamWindowSize = 4 << 20
	return cfg
}

// logf logs one operational message through the configured logger.
func (c *Config) logf(msg string, args ...any) {
	log := c.Logger
	if log == nil {
		log = slog.Default()
	}
	log.Info(msg, args...)
}

// discardWriter is the sink for yamux's own logger.
type discardWriter struct{}

func (discardWriter) Write(p []byte) (int, error) { return len(p), nil }

// ErrClosed is returned once the tunnel has been shut down.
var ErrClosed = errors.New("tunnel: closed")

// agent is the agent-side connection to the hub, whatever the framing.
type agent interface {
	// Done is closed when the tunnel has ended.
	Done() <-chan struct{}
	// Close tears the tunnel down exactly once.
	Close() error
}

// Tunnel is the agent-side connection to the hub.
//
// The framing is hidden behind impl: yamux and h2 both expose the same Done
// and Close, and anything framing-specific (Session for yamux) is reached
// through the concrete type when a caller genuinely needs it.
type Tunnel struct {
	cfg  Config
	impl agent
}

// Dial opens the reverse tunnel from a compute cluster to kp-hub.
//
// hubURL is the https base URL of kp-hub; the tunnel listener address is
// derived from it (port 9443 unless the URL names one explicitly). The
// framing is negotiated by ALPN: h2 when both sides offer it, yamux otherwise.
func Dial(ctx context.Context, hubURL string, cfg Config) (*Tunnel, error) { //nolint:gocritic // Config is a start-up literal; see NewServer
	return dial(ctx, hubURL, cfg, nil)
}

// DialAndServe opens the tunnel and serves it until ctx is cancelled,
// reconnecting the framing fallback in between.
//
// The handler answers one HTTP exchange. It is the same handler for both
// framings, which is what keeps a yamux agent and an h2 agent from drifting
// into two behaviours the hub has to reason about separately.
func DialAndServe(ctx context.Context, hubURL string, cfg Config, //nolint:gocritic // start-up literal; see Dial
	handle func(*http.Request) (*http.Response, error)) (*Tunnel, error) {
	return dial(ctx, hubURL, cfg, handle)
}

// dial is the one place ALPN is read, and therefore the one place the yamux
// fallback lives.
func dial(ctx context.Context, hubURL string, cfg Config, //nolint:gocritic // unexported, called only from Dial
	handle func(*http.Request) (*http.Response, error)) (*Tunnel, error) {
	cfg = cfg.withDefaults()
	transport, err := normalizeTransport(cfg.Transport)
	if err != nil {
		return nil, err
	}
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

	t, negotiated, err := dialOnce(ctx, host, cfg, transport, handle)
	if err != nil {
		return nil, err
	}
	// A hub that predates ALPN negotiates nothing. In auto mode that is not a
	// failure, it is a yamux hub: redial with a yamux-only offer, which an old
	// hub accepts because it never advertised anything to begin with.
	if negotiated == "" && transport == TransportAuto {
		_ = t.impl.Close()
		t, _, err = dialOnce(ctx, host, cfg, TransportYamux, handle)
		if err != nil {
			return nil, err
		}
		return t, nil
	}
	if negotiated == "" && transport == TransportH2 {
		_ = t.impl.Close()
		return nil, ErrProtocolUnavailable
	}
	return t, nil
}

// dialOnce performs one TLS dial plus the preamble, and starts the framing
// the negotiated ALPN selected.
func dialOnce(ctx context.Context, host string, cfg Config, transport string, //nolint:gocritic // see Dial
	handle func(*http.Request) (*http.Response, error)) (*Tunnel, string, error) {
	dialer := &tls.Dialer{
		NetDialer: &net.Dialer{Timeout: cfg.HandshakeTimeout},
		Config:    withALPN(cfg.TLS, transport),
	}
	conn, err := dialer.DialContext(ctx, "tcp", host)
	if err != nil {
		return nil, "", fmt.Errorf("tunnel: dial %s: %w", host, err)
	}
	tc, ok := conn.(*tls.Conn)
	if !ok {
		_ = conn.Close()
		return nil, "", errors.New("tunnel: dial did not produce a TLS connection")
	}
	negotiated := tc.ConnectionState().NegotiatedProtocol

	// The preamble is written for both framings. An h2 hub still reads it —
	// that is where the cluster name is checked against the certificate — so
	// skipping it would make the h2 path bypass the one authentication step
	// the design relies on.
	if err := WriteHandshake(conn, cfg.ClusterName); err != nil {
		_ = conn.Close()
		return nil, negotiated, fmt.Errorf("tunnel: handshake: %w", err)
	}

	t := &Tunnel{cfg: cfg}
	switch negotiatedTransport(negotiated) {
	case TransportH2:
		if handle == nil {
			_ = conn.Close()
			return nil, negotiated, errors.New("tunnel: the hub negotiated h2 but no exchange handler was given")
		}
		h2 := newH2Tunnel(conn, cfg, handle, time.Now())
		t.impl = h2
		go h2.serve(ctx)
	default:
		sess, err := yamux.Client(conn, cfg.yamuxConfig())
		if err != nil {
			_ = conn.Close()
			return nil, negotiated, fmt.Errorf("tunnel: start session: %w", err)
		}
		ym := &yamuxTunnel{cfg: cfg, conn: conn, sess: sess, done: make(chan struct{})}
		go func() {
			<-sess.CloseChan()
			ym.closeOnce()
		}()
		if handle != nil {
			go ym.serve(ctx, handle)
		}
		t.impl = ym
	}
	return t, negotiated, nil
}

// yamuxTunnel is the original agent-side framing, kept as a type rather than a
// set of free functions so Tunnel can hold either framing behind one field.
type yamuxTunnel struct {
	cfg   Config
	conn  net.Conn
	sess  *yamux.Session
	done  chan struct{}
	close sync.Once
}

// Session exposes the yamux session. The hub opens a stream per exchange.
func (y *yamuxTunnel) Session() *yamux.Session { return y.sess }

// Done is closed when the tunnel shuts down.
func (y *yamuxTunnel) Done() <-chan struct{} { return y.done }

// Close tears the tunnel down exactly once.
func (y *yamuxTunnel) Close() error {
	var err error
	y.close.Do(func() {
		err = y.sess.Close()
		_ = y.conn.Close()
		close(y.done)
	})
	return err
}

func (y *yamuxTunnel) closeOnce() {
	y.close.Do(func() { close(y.done) })
}

// serve answers yamux streams until the session ends.
func (y *yamuxTunnel) serve(ctx context.Context, handle func(*http.Request) (*http.Response, error)) {
	for ctx.Err() == nil {
		stream, err := y.sess.AcceptStream()
		if err != nil {
			return
		}
		go ServeConn(ctx, stream, handle)
	}
}

// Done is closed when the tunnel shuts down.
func (t *Tunnel) Done() <-chan struct{} { return t.impl.Done() }

// Close tears the tunnel down exactly once.
func (t *Tunnel) Close() error { return t.impl.Close() }

// Session exposes the yamux session when this tunnel negotiated yamux, and nil
// when it negotiated h2.
func (t *Tunnel) Session() *yamux.Session {
	if y, ok := t.impl.(*yamuxTunnel); ok {
		return y.Session()
	}
	return nil
}

// TunnelAddress resolves the hub tunnel endpoint from a public hub URL.
//
// The tunnel listener is a separate port from the API so that the API can sit
// behind an ordinary L7 ingress while the tunnel keeps its own mTLS listener;
// the default is 9443.
func TunnelAddress(hubURL string) (string, error) {
	if !strings.Contains(hubURL, "://") {
		if host, port, err := net.SplitHostPort(hubURL); err == nil && host != "" && port != "" {
			return net.JoinHostPort(host, port), nil
		}
		hubURL = "https://" + hubURL
	}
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
