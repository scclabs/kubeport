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

package tunnel

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/hashicorp/yamux"
)

// ─────────────────────────── hub side ───────────────────────────

// Transport is a live hub-side tunnel, whatever framing it negotiated.
//
// The hub holds one per cluster and never needs to know which framing sits
// underneath: one RoundTrip is one HTTP exchange, on its own stream, carrying
// the caller's impersonated identity.
type Transport interface {
	http.RoundTripper
	// Done is closed when the connection has ended.
	Done() <-chan struct{}
	// Close tears the connection down. Idempotent.
	Close() error
}

// Server accepts agent connections on the hub side.
type Server struct {
	cfg    Config
	ln     net.Listener
	onDial func(cluster string, tr Transport)
}

// NewServer binds the hub tunnel listener on addr.
//
// cfg.TLS must carry a serving certificate and client CAs: the tunnel is mTLS
// only, and an agent that cannot present a certificate is dropped during the
// TLS handshake, before any cluster name is read.
//
// onDial receives every accepted, authenticated connection with the transport
// for its framing. It is called on the per-connection goroutine.
func NewServer(addr string, cfg Config, onDial func(cluster string, tr Transport)) (*Server, error) { //nolint:gocritic // Config is a start-up literal; copying it keeps the server immune to later mutation
	if cfg.TLS == nil || len(cfg.TLS.Certificates) == 0 {
		return nil, errors.New("tunnel: server requires a serving certificate")
	}
	cfg = cfg.withDefaults()
	pref, err := normalizeTransport(cfg.Transport)
	if err != nil {
		return nil, err
	}
	// The listener offers both framings so one port serves an old agent and a
	// new one. TLS lets the client's order win when it sends one, which is how
	// --transport on the agent steers; an agent that sends no ALPN at all
	// falls to yamux (see framingOf).
	ln, err := tls.Listen("tcp", addr, withALPN(cfg.TLS, pref))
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

// handle authenticates one connection and starts its framing.
//
// The order is the same for both framings and is the point of the whole
// design: read the preamble, pin the announced name to the certificate, and
// only then read HTTP. A cluster name is a routing label; it authorizes
// nothing on its own, and the CA remains the authority.
func (s *Server) handle(ctx context.Context, conn net.Conn) {
	cluster, br, err := readPreamble(conn, s.cfg.HandshakeTimeout)
	if err != nil || cluster == "" {
		_ = conn.Close()
		return
	}
	// The cluster name arrives in the plaintext preamble, so the certificate
	// has to agree with it: every agent on a shared CA could otherwise open a
	// tunnel under any other cluster's name and inherit its kubeconfig.
	if !certAllowsCluster(conn, cluster) {
		s.cfg.logf("tunnel: rejecting connection: certificate does not name cluster", "cluster", cluster)
		_ = conn.Close()
		return
	}

	switch framingOf(conn) {
	case TransportH2:
		s.serveH2(ctx, conn, br, cluster)
	default:
		s.serveYamux(&prefixedConn{Conn: conn, r: br}, cluster)
	}
}

// framingOf reports which transport the handshake selected.
//
// An empty ALPN result is an agent that predates ALPN, and those speak yamux,
// which is what keeps a new hub usable with an old agent fleet.
func framingOf(conn net.Conn) string {
	tc, ok := conn.(*tls.Conn)
	if !ok {
		return TransportYamux
	}
	return negotiatedTransport(tc.ConnectionState().NegotiatedProtocol)
}

// serveH2 hands an authenticated connection to an HTTP/2 server.
//
// The hub is the connection's only HTTP/2 client and the agent its only
// server, so this function starts no server of its own: it wraps the client,
// publishes it to the pool, and starts the heartbeat poll that the client is
// uniquely able to issue. The agent's heartbeat endpoint is where the poll
// lands, and the poll is what a "connected and alive" verdict is made of.
func (s *Server) serveH2(ctx context.Context, conn net.Conn, br *bufio.Reader, cluster string) {
	// br may already hold bytes the client sent right after the preamble. The
	// hub's own client writes its preface on the first poll, so these are
	// usually the agent's — but they are carried over regardless, because a
	// reader that starts from the socket would drop them.
	pc := &prefixedConn{Conn: conn, r: br}
	tr, err := NewH2Transport(cluster, pc)
	if err != nil {
		s.cfg.logf("tunnel: h2 client", "cluster", cluster, "err", err)
		_ = conn.Close()
		return
	}
	tr.NoteHeartbeat(time.Now())
	s.cfg.logf("tunnel: agent connected", "cluster", cluster, "transport", TransportH2)
	if s.onDial != nil {
		s.onDial(cluster, tr)
	}
	defer tr.markClosed()

	hbCtx, stopHB := context.WithCancel(ctx)
	defer stopHB()
	tr.startHeartbeat(hbCtx, s.cfg.HeartbeatInterval, s.cfg.OnHeartbeat)

	// The connection has exactly one reader, and it belongs to the client: the
	// agent is the only HTTP/2 server on it, so there is nothing here to serve.
	// It lives until the client's reads fail (the poll retires the transport
	// after heartbeatFailures misses) or the hub shuts down.
	select {
	case <-tr.Done():
	case <-ctx.Done():
	}
}

// serveYamux runs the original framing over an already-read preamble.
func (s *Server) serveYamux(conn net.Conn, cluster string) {
	defer func() { _ = conn.Close() }()
	sess, err := yamux.Server(conn, s.cfg.yamuxConfig())
	if err != nil {
		return
	}
	s.cfg.logf("tunnel: agent connected", "cluster", cluster, "transport", TransportYamux)
	tr := NewTransport(sess, s.cfg.HandshakeTimeout)
	if s.onDial != nil {
		s.onDial(cluster, tr)
	}
	<-sess.CloseChan()
}

// certAllowsCluster reports whether the peer certificate's DNS SANs explicitly
// name cluster. Certificates with no DNS SANs are rejected (fail closed) so a
// generic client cert issued by the same CA cannot impersonate an arbitrary
// spoke cluster.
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
	for _, name := range certs[0].DNSNames {
		if name == cluster {
			return true
		}
	}
	return false
}

// yamuxTransport adapts a hub-side yamux session into an http.RoundTripper.
//
// Every RoundTrip opens its own yamux stream, so a long-running watch or log
// tail occupies one stream and never blocks the next request — the property the
// single-stream version could not offer. This is the original framing;
// H2Transport offers the same contract over HTTP/2.
type yamuxTransport struct {
	sess *yamux.Session
	// timeout bounds a request that carries no deadline of its own.
	timeout time.Duration
}

// NewTransport wraps a live yamux session.
func NewTransport(sess *yamux.Session, timeout time.Duration) *yamuxTransport {
	if timeout == 0 {
		timeout = 60 * time.Second
	}
	return &yamuxTransport{sess: sess, timeout: timeout}
}

// Session exposes the underlying yamux session.
func (t *yamuxTransport) Session() *yamux.Session { return t.sess }

// Done is closed when the session ends.
func (t *yamuxTransport) Done() <-chan struct{} { return t.sess.CloseChan() }

// Close ends the session. Idempotent.
func (t *yamuxTransport) Close() error {
	if t.sess == nil || t.sess.IsClosed() {
		return nil
	}
	return t.sess.Close()
}

// RoundTrip sends one request over a dedicated stream.
func (t *yamuxTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.sess == nil || t.sess.IsClosed() {
		return nil, ErrClosed
	}
	stream, err := t.sess.OpenStream()
	if err != nil {
		return nil, fmt.Errorf("tunnel: open stream: %w", err)
	}

	reqCtx := req.Context()
	headerCtx := reqCtx
	headerCancel := func() {}
	if _, hasDeadline := reqCtx.Deadline(); !hasDeadline {
		headerCtx, headerCancel = context.WithTimeout(reqCtx, t.timeout)
	}

	writeErr := make(chan error, 1)
	go func() {
		if err := writeExchange(stream, req.WithContext(headerCtx)); err != nil {
			writeErr <- err
			_ = stream.Close()
			return
		}
		if req.Body != nil {
			_ = req.Body.Close()
		}
		writeErr <- nil
	}()

	headerStop := streamContext(headerCtx, stream)

	br := bufio.NewReader(stream)
	resp, err := readResponse(br)
	headerStop()
	headerCancel()
	if err != nil {
		_ = stream.Close()
		if cerr := <-writeErr; cerr != nil {
			return nil, fmt.Errorf("tunnel: write request: %w", cerr)
		}
		return nil, fmt.Errorf("tunnel: read response: %w", err)
	}
	// Tie caller context cancellation to the live stream for the remainder of
	// the response body read (e.g. watches and log streams).
	bodyStop := streamContext(reqCtx, stream)
	resp.Body = &streamBody{body: resp.Body, stream: stream, stop: bodyStop}
	return resp, nil
}

// streamBody closes its stream when the response body is closed.
//
// Without this a refused or abbreviated read would leak a stream per request
// and the session would eventually refuse to open new ones.
type streamBody struct {
	body   io.ReadCloser
	stream net.Conn
	stop   func()
}

// Read implements io.Reader.
func (b *streamBody) Read(p []byte) (int, error) { return b.body.Read(p) }

// Close closes the body and then the stream.
func (b *streamBody) Close() error {
	if b.stop != nil {
		b.stop()
	}
	err := b.body.Close()
	if cerr := b.stream.Close(); err == nil {
		err = cerr
	}
	return err
}

var (
	_ http.RoundTripper = (*yamuxTransport)(nil)
	_ Transport         = (*yamuxTransport)(nil)
)

// ─────────────────────────── agent side ───────────────────────────

// Answer is the agent's handler for one HTTP exchange.
type Answer func(*http.Request) (*http.Response, error)

// ServeConn answers inbound yamux streams on the agent side.
//
// Each stream carries exactly one request. The handler returns the response to
// send; returning nil means the stream was closed without an answer. The h2
// transport answers through h2Tunnel.ServeHTTP instead; both end in the same
// handler, so the two framings cannot drift into two behaviours.
func ServeConn(_ context.Context, conn net.Conn, handle Answer) {
	defer func() { _ = conn.Close() }()
	br := bufio.NewReader(conn)
	req, err := readExchange(br)
	if err != nil {
		return
	}
	resp, err := handle(req)
	if err != nil {
		resp = &http.Response{
			StatusCode: http.StatusBadGateway,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"code":"SPOKE_UNREACHABLE","message":"` + jsonEscape(err.Error()) + `"}`)),
		}
	}
	if resp == nil {
		return
	}
	if resp.Header == nil {
		resp.Header = http.Header{}
	}
	_ = writeResponse(conn, resp)
	if resp.Body != nil {
		_ = resp.Body.Close()
	}
}

func jsonEscape(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '"', '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case '\n', '\r', '\t':
			b.WriteByte(' ')
		default:
			if r < 0x20 {
				continue
			}
			b.WriteRune(r)
		}
	}
	return b.String()
}
