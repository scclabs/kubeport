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

// HTTP/2 transport — the negotiated default.
//
// # Why this file exists
//
// The design document specifies an HTTP/2 (or WebSocket) agent→hub transport.
// The tunnel began as hashicorp/yamux framed over raw TLS: correct, but a
// private framing protocol with no implementation outside this repository and
// a hand-written request/response serialiser of its own. This file carries the
// same traffic over real HTTP/2, so the hub reaches a spoke through an
// ordinary *net/http* client and the agent answers with an ordinary
// *http.Server*.
//
// # Negotiation, and why wire compatibility is kept
//
// Both framings share one mTLS listener on --tunnel-addr and are told apart by
// ALPN. The hub offers kp-tunnel-h2 then kp-tunnel-yamux; the agent offers a
// list steered by --transport (auto, h2, yamux; auto is the default). Three
// cases must keep working, and they drive the design:
//
//   - new agent, new hub: ALPN settles on kp-tunnel-h2. One HTTP/2 connection
//     per agent dial, one HTTP/2 *stream* per HTTP exchange. A watch, a log
//     follow and an exec never queue behind one another, and nothing is
//     buffered: a response body is copied to the stream as it arrives.
//   - new agent, old hub: an old hub sends no ALPN extension, so the agent
//     sees an empty negotiated protocol. It redials restricted to the yamux
//     list and speaks the original KP-TUNNEL/2 + yamux protocol untouched.
//   - old agent, new hub: an old agent sends no ALPN extension either, and an
//     empty protocol is read as yamux. Its preamble and framing are
//     byte-identical to before, so the hub can be deployed before the agents.
//
// An empty --transport value means auto, because that is what an unset flag
// means; no existing manifest has to change.
//
// # One client, one server, per connection
//
// The hub is the only HTTP/2 client and the agent the only HTTP/2 server on a
// tunnel connection. That is a protocol constraint, not a style choice: HTTP/2
// multiplexes streams in one direction per connection, and two peers that both
// open with a client preface on the same socket read each other's SETTINGS
// frame where the 24-byte client magic belongs — "bogus greeting". Everything
// the agent needs to say therefore has to be an answer to a hub request.
//
// The heartbeat follows from that. It is a GET the hub issues on a ticker to
// HeartbeatPath, answered by the agent with a small JSON body. A push
// heartbeat would not only need a second transport, it would prove less: an
// agent whose tunnel is wedged could still be scheduling a timer and posturing
// liveness, while a poll that succeeds proves the path in both directions and
// the agent's own request handler, which is what "connected and alive" should
// mean.
//
// # Identity
//
// ALPN chooses a framing; it authenticates nothing. The cluster name still
// travels in the KP-TUNNEL/2 preamble after the TLS handshake, and the hub
// still checks it against the client certificate's DNS SANs (certAllowsCluster,
// transport.go) before a single HTTP/2 byte is read. A self-declared name
// cannot grant a tunnel; only the mTLS identity can.
package tunnel

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sync"
	"time"

	"golang.org/x/net/http2"
)

const (
	// ALPNH2 selects the HTTP/2 transport.
	//
	// It is "h2", not a private label, because Go's HTTP/2 client — the
	// stdlib's, which x/net/http2 now delegates to — refuses a connection
	// whose negotiated protocol is not exactly "h2" before it reads a byte
	// ("unexpected ALPN protocol"). Advertising anything else would mean the
	// hub's own client cannot use its own tunnel.
	ALPNH2 = "h2"
	// ALPNH2Legacy is the private label early agents and hubs negotiated.
	// Both still accept it so a rolling upgrade keeps a working transport on
	// both sides of the cut: a new hub serving an old agent, and vice versa.
	ALPNH2Legacy = "kp-tunnel-h2"
	// ALPNYamux selects the yamux transport.
	ALPNYamux = "kp-tunnel-yamux"

	// TransportAuto lets ALPN decide (the default).
	TransportAuto = "auto"
	// TransportH2 forces HTTP/2.
	TransportH2 = "h2"
	// TransportYamux forces the yamux transport.
	TransportYamux = "yamux"

	// ClusterHeader names the cluster an exchange is for. The hub sets it on
	// every request and the agent checks it against the identity its
	// certificate pinned, so a transport can reach only the cluster it
	// authenticated as.
	ClusterHeader = "X-Kubeport-Cluster"

	// ExchangeHeader marks a request that targets the spoke APIServer, as
	// opposed to a tunnel control call such as the heartbeat. It is a header
	// rather than a path prefix because a proxied Kubernetes API uses
	// arbitrary paths (/api, /apis, /openapi/v2, …) and prefixing them would
	// mean rewriting every URL in both directions.
	ExchangeHeader = "X-Kubeport-Exchange"

	// HeartbeatPath is where the hub polls liveness over h2. It is a GET: the
	// answer is the beat, and an agent cannot volunteer one.
	HeartbeatPath = "/kubeport/v1/heartbeat"

	// heartbeatFailures is how many consecutive failed polls retire a
	// connection. At the 20s default that is a minute of a wedged tunnel —
	// long enough to ride out one stalled probe, short enough that the agent's
	// reconnect loop and the pool's invalidation happen on their own.
	heartbeatFailures = 3
)

// ErrProtocolUnavailable is returned when a pinned transport cannot be agreed
// with the peer.
var ErrProtocolUnavailable = errors.New("tunnel: the hub does not speak the requested transport")

// normalizeTransport validates a --transport flag value.
func normalizeTransport(flag string) (string, error) {
	switch flag {
	case "", TransportAuto:
		return TransportAuto, nil
	case TransportH2, TransportYamux:
		return flag, nil
	default:
		return "", fmt.Errorf("tunnel: unknown transport %q (want auto, h2 or yamux)", flag)
	}
}

// alpnFor expands a transport preference into an ALPN list, best first.
//
// The legacy h2 label is offered after the standard one, never instead of it:
// a peer that speaks only kp-tunnel-h2 still negotiates h2, and the connection
// that results is byte-identical, so no code downstream has to care which
// label was agreed.
func alpnFor(transport string) []string {
	switch transport {
	case TransportH2:
		return []string{ALPNH2, ALPNH2Legacy}
	case TransportYamux:
		return []string{ALPNYamux}
	default:
		return []string{ALPNH2, ALPNH2Legacy, ALPNYamux}
	}
}

// withALPN returns a copy of cfg (never mutating the caller's) carrying the
// ALPN list for transport.
//
// A copy matters: the agent passes its config to a second dial when it falls
// back to yamux, and the hub shares one config across every accepted
// connection. Setting NextProtos on the shared value would race.
func withALPN(cfg *tls.Config, transport string) *tls.Config {
	out := cfg.Clone()
	out.NextProtos = alpnFor(transport)
	return out
}

// negotiatedTransport maps an ALPN result onto the framing that spoke it.
//
// Both h2 labels mean HTTP/2: the framing is identical and only the label
// differs, so a peer mid-upgrade is indistinguishable from one that is not.
// An empty protocol is an agent that predates ALPN, and those speak yamux.
func negotiatedTransport(proto string) string {
	if proto == ALPNH2 || proto == ALPNH2Legacy {
		return TransportH2
	}
	return TransportYamux
}

// Heartbeat is the liveness payload an agent answers a hub poll with.
type Heartbeat struct {
	// Version is the agent build (version.Version), shown beside the hub's own
	// in the console so a mixed fleet is visible.
	Version string `json:"version"`
	// Commit is the agent's git revision.
	Commit string `json:"commit,omitempty"`
	// StartedAt is when this agent process started, not when this connection
	// did: a flapping connection must not look like a fresh process.
	StartedAt time.Time `json:"startedAt"`
	// Sequence increases by one per answered poll on this connection. A hub
	// that sees it stop, or repeat, knows the agent's handler is stuck even
	// while the connection still moves bytes.
	Sequence uint64 `json:"sequence"`
	// SentAt is the agent's clock when it answered. The hub records the
	// arrival time as authoritative; this is for skew diagnostics.
	SentAt time.Time `json:"sentAt"`
}

// HeartbeatHandler is called on the hub for every heartbeat an agent answers.
//
// It is passed to the tunnel server rather than to a Transport because the
// server owns the poll cadence, and because a Transport built by hand in a
// test would otherwise need to know how to reach the hub's status writer.
type HeartbeatHandler func(cluster string, hb *Heartbeat)

// answerHeartbeat writes one beat. It is the agent's only control endpoint.
func answerHeartbeat(w http.ResponseWriter, hb Heartbeat) { //nolint:gocritic // a beat is a value type on the wire; taking a pointer would let a caller mutate it after the write
	// The body is small and its shape is a contract with the hub, so it is
	// written whole: a partial beat would be worse than none.
	body, err := json.Marshal(hb)
	if err != nil {
		http.Error(w, `{"code":"BAD_HEARTBEAT"}`, http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", fmt.Sprint(len(body)))
	_, _ = w.Write(body)
}

// readHeartbeat decodes a beat from a poll response, bounded.
func readHeartbeat(r io.Reader) (Heartbeat, error) {
	var hb Heartbeat
	// The peer is authenticated by mTLS, but a compromised agent should not be
	// able to make the hub allocate without limit.
	err := json.NewDecoder(io.LimitReader(r, 4<<10)).Decode(&hb)
	return hb, err
}

// ─────────────────────────── agent side ───────────────────────────

// h2Tunnel is the agent half of the HTTP/2 transport.
//
// It answers with an http2.Server over the single TLS connection the agent
// dialed. ServeConn — not http.Server.Serve — because the connection was
// accepted by the hub's listener, not this process's: handing it to
// http.Server means faking a net.Listener, and http.Server closes whatever
// Serve returns and whatever the listener hands it, which would shut the
// tunnel the moment the connection was served. Exactly one h2Tunnel lives per
// connection: when the connection dies ServeConn returns, the agent's
// reconnect loop redials, and a fresh one is built.
//
// The agent runs no HTTP/2 client at all. The hub is the only client on the
// connection (see the package comment), so everything the agent sends is a
// response.
type h2Tunnel struct {
	cfg     Config
	conn    net.Conn
	srv     *http2.Server //nolint:staticcheck // see newH2Tunnel
	handle  Answer
	started time.Time
	done    chan struct{}
	once    sync.Once

	mu  sync.Mutex
	seq uint64
}

// newH2Tunnel wraps a negotiated h2 connection in the agent's HTTP/2 server.
func newH2Tunnel(conn net.Conn, cfg Config, handle Answer, started time.Time) *h2Tunnel { //nolint:gocritic // Config is passed by value so a tunnel cannot observe a later mutation; the size is irrelevant once per connection
	return &h2Tunnel{
		cfg:  cfg,
		conn: conn,
		//nolint:staticcheck // x/net's Server is what takes a live net.Conn on an
		// already-negotiated connection; http.Server.Serve would dial or own a
		// listener, and this connection's identity is the tunnel's, not a socket's.
		srv:     &http2.Server{MaxConcurrentStreams: uint32(cfg.MaxStreamsPerConn)},
		handle:  handle,
		started: started,
		done:    make(chan struct{}),
	}
}

// Done is closed when the tunnel has stopped.
func (t *h2Tunnel) Done() <-chan struct{} { return t.done }

// Close tears the connection down and stops the server. Idempotent.
func (t *h2Tunnel) Close() error {
	t.once.Do(func() {
		// Closing the connection is the only stop this server has: ServeConn
		// returns once the connection is unreadable, and it has no Shutdown.
		_ = t.conn.Close()
		close(t.done)
	})
	return nil
}

// serve runs the HTTP/2 server until the connection ends.
func (t *h2Tunnel) serve(ctx context.Context) {
	defer func() { _ = t.Close() }()
	conn, err := t.readClientPreface(ctx)
	if err != nil {
		t.cfg.logf("tunnel: h2 handshake", "err", err)
		return
	}
	t.srv.ServeConn(conn, &http2.ServeConnOpts{ //nolint:staticcheck // see newH2Tunnel
		Context: ctx,
		// The preface was consumed above, so the server must be told: left to
		// read it itself, it would see the client's SETTINGS and call it a
		// bogus greeting. See readClientPreface.
		SawClientPreface: true,
		// BaseConfig carries no timeouts, deliberately: a watch or a log follow
		// is one response kept open for hours, and a write deadline would
		// truncate it. Liveness is the heartbeat poll's job, not a timeout's.
		BaseConfig: &http.Server{Handler: t},
	})
}

// readClientPreface completes the TLS handshake and consumes the HTTP/2 client
// preface, so the server starts from a known byte offset.
//
// http2.Server writes its SETTINGS the moment it starts, before reading
// anything, and only then reads the 24-byte preface. The hub's client, on the
// other hand, writes its preface on the first request or poll — and on this
// connection the agent is the only server, so nothing else may speak first.
// Whoever writes first wins the race in which the other side's SETTINGS lands
// where the preface belongs, which is the "bogus greeting" failure. Reading the
// preface here removes the race instead of widening it: the agent does not
// SERVE until the peer has IDENTIFIED itself, and ServeConnOpts.SawClientPreface
// then tells the server the greeting is already consumed.
func (t *h2Tunnel) readClientPreface(ctx context.Context) (net.Conn, error) {
	if tc, ok := t.conn.(*tls.Conn); ok {
		// The connection was dialed by this process, but the handshake is
		// lazy: nothing is exchanged until it completes.
		if err := tc.HandshakeContext(ctx); err != nil {
			return nil, err
		}
	}
	if timeout := t.cfg.HandshakeTimeout; timeout > 0 {
		deadline := time.Now().Add(timeout)
		_ = t.conn.SetReadDeadline(deadline)
		defer func() { _ = t.conn.SetReadDeadline(time.Time{}) }()
	}
	br := bufio.NewReader(t.conn)
	buf := make([]byte, len(http2.ClientPreface))
	if _, err := io.ReadFull(br, buf); err != nil {
		return nil, fmt.Errorf("read client preface: %w", err)
	}
	if !bytes.Equal(buf, []byte(http2.ClientPreface)) {
		return nil, fmt.Errorf("read client preface: got %q", buf)
	}
	return &prefixedConn{Conn: t.conn, r: br}, nil
}

// ServeHTTP answers one hub request.
//
// This is the h2 twin of ServeConn: same handler, same one-request-per-stream
// contract, but the response body is copied to the HTTP/2 stream as it arrives
// instead of being framed onto a yamux stream.
func (t *h2Tunnel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == HeartbeatPath {
		t.mu.Lock()
		t.seq++
		hb := Heartbeat{
			Version:   t.cfg.AgentVersion,
			Commit:    t.cfg.AgentCommit,
			StartedAt: t.started,
			Sequence:  t.seq,
			SentAt:    time.Now(),
		}
		t.mu.Unlock()
		answerHeartbeat(w, hb)
		return
	}
	if r.Header.Get(ExchangeHeader) == "" {
		// An h2 tunnel carries exactly two kinds of call. Anything else is a
		// probe, and answering it as an API request would forward a path the
		// hub never vetted.
		http.Error(w, `{"code":"BAD_TUNNEL_REQUEST","message":"missing `+ExchangeHeader+` header"}`,
			http.StatusBadRequest)
		return
	}
	resp, err := t.handle(r)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(w, `{"code":"SPOKE_UNREACHABLE","message":"`+jsonEscape(err.Error())+`"}`)
		return
	}
	if resp == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	defer func() {
		if resp.Body != nil {
			_ = resp.Body.Close()
		}
	}()
	for k, vs := range resp.Header {
		for _, v := range vs {
			w.Header().Add(k, v)
		}
	}
	// Content-Length is deliberately left to net/http: for a body of unknown
	// length that is chunked-and-streamed, which is what keeps `logs -f` and a
	// watch arriving line by line instead of after the fact.
	w.WriteHeader(resp.StatusCode)
	if resp.Body == nil {
		return
	}
	rc := http.NewResponseController(w)
	buf := make([]byte, 32<<10)
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return // the hub went away; stop reading the spoke
			}
			// A FlushError only means this ResponseWriter cannot flush, which
			// is not fatal: the copy still delivers the bytes, just later.
			_ = rc.Flush()
		}
		if readErr != nil {
			if !errors.Is(readErr, io.EOF) {
				t.cfg.logf("tunnel: forwarding the response body failed", "err", readErr)
				// Abort so the hub sees a truncated body, not one that ended
				// cleanly halfway through a log.
				panic(http.ErrAbortHandler)
			}
			return
		}
	}
}

// ─────────────────────────── hub side ───────────────────────────

// H2Transport adapts one agent's HTTP/2 connection into an http.RoundTripper.
//
// Every RoundTrip becomes one HTTP/2 stream on that one connection. Because
// HTTP/2 multiplexes, a long watch occupies a stream and no connection slot,
// which is the property yamux bought with a whole session.
//
// It is also the connection's only client, which is why the heartbeat poll
// lives here and not on the agent.
type H2Transport struct {
	cluster string
	conn    net.Conn
	cc      *http2.ClientConn //nolint:staticcheck // see NewH2Transport
	closed  chan struct{}
	once    sync.Once

	mu     sync.Mutex
	beats  uint64
	lastAt time.Time
}

// NewH2Transport wraps a negotiated hub-side h2 connection.
//
// conn must already have passed the KP-TUNNEL/2 preamble check and the
// certificate pin; this function assumes the peer is authenticated.
//
// The client is one http2.ClientConn holding this exact connection, not an
// http.Client: net/http identifies a connection by its address, so a transport
// whose dialer returns an already-live conn has it registered as a *second*
// connection to that address — and the pool then closes one of the two, taking
// the tunnel with it. A ClientConn has no pool to confuse, and it is the same
// multiplexing: one RoundTrip is one stream.
func NewH2Transport(cluster string, conn net.Conn) (*H2Transport, error) {
	//nolint:staticcheck // x/net's ClientConn is what takes an existing net.Conn;
	// http.ClientConn has no public constructor from one.
	cc, err := (&http2.Transport{
		// Compression would be per-connection state shared by unrelated
		// callers' streams, and the spoke's responses are small JSON; the
		// cross-caller correlation risk is not worth it.
		DisableCompression: true,
	}).NewClientConn(conn)
	if err != nil {
		return nil, fmt.Errorf("tunnel: h2 client conn: %w", err)
	}
	return &H2Transport{
		cluster: cluster,
		conn:    conn,
		cc:      cc,
		closed:  make(chan struct{}),
	}, nil
}

// Cluster is the pinned cluster name this transport speaks for.
func (t *H2Transport) Cluster() string { return t.cluster }

// Done is closed when the connection has ended.
func (t *H2Transport) Done() <-chan struct{} { return t.closed }

// Close ends the connection. Idempotent.
func (t *H2Transport) Close() error {
	t.markClosed()
	return nil
}

// markClosed records that the connection is unusable.
//
// Closing the connection is what unblocks every in-flight stream: an h2 stream
// has no cancel other than its context, and the hub's client-go callers often
// have none.
func (t *H2Transport) markClosed() {
	t.once.Do(func() {
		close(t.closed)
		_ = t.conn.Close()
	})
}

// NoteHeartbeat records a beat so liveness can be judged from the hub's memory
// instead of only from the status write that follows it.
func (t *H2Transport) NoteHeartbeat(now time.Time) {
	t.mu.Lock()
	t.beats++
	t.lastAt = now
	t.mu.Unlock()
}

// Heartbeat returns the beat count and when the last one arrived.
func (t *H2Transport) Heartbeat() (count uint64, last time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.beats, t.lastAt
}

// PollHeartbeat issues one heartbeat poll and records the answer.
//
// The poll is a real HTTP exchange on the same connection as every other
// caller's traffic, so a 2xx is proof that the tunnel carries both directions
// through the agent's handler. It does not travel through RoundTrip: that path
// exists to reach a spoke APIServer, and a control call must not be mistaken
// for one by anything watching the exchange header.
func (t *H2Transport) PollHeartbeat(ctx context.Context) (Heartbeat, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+SpokeHost+HeartbeatPath, http.NoBody)
	if err != nil {
		return Heartbeat{}, err
	}
	resp, err := t.cc.RoundTrip(req)
	if err != nil {
		return Heartbeat{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
		return Heartbeat{}, fmt.Errorf("hub: heartbeat poll answered %s", resp.Status)
	}
	hb, err := readHeartbeat(resp.Body)
	if err != nil {
		return Heartbeat{}, fmt.Errorf("hub: decode heartbeat: %w", err)
	}
	t.NoteHeartbeat(time.Now())
	return hb, nil
}

// startHeartbeat polls HeartbeatPath until ctx ends or the connection is
// retired, and reports every answered beat to onBeat.
//
// The first poll goes immediately: with a 20s interval an operator would
// otherwise see "silent" for the first 20s after every reconnect, and the very
// first request on a fresh connection is also what establishes the hub's
// client side, so doing it eagerly means the connection is verified before any
// caller's request depends on it.
//
// A single failed poll is not fatal — a busy agent can miss one — but
// heartbeatFailures in a row retires the connection. Retiring is the recovery:
// the agent's reconnect loop redials, this transport's Done closes, and
// clustermgr forgets the route instead of routing into a dead tunnel.
func (t *H2Transport) startHeartbeat(ctx context.Context, interval time.Duration, onBeat HeartbeatHandler) {
	if interval <= 0 {
		return // heartbeats disabled for this deployment
	}
	go func() {
		failures := 0
		for {
			pollCtx, cancel := context.WithTimeout(ctx, interval)
			hb, err := t.PollHeartbeat(pollCtx)
			cancel()
			switch {
			case err == nil:
				failures = 0
				if onBeat != nil {
					onBeat(t.cluster, &hb)
				}
			case ctx.Err() != nil:
				return
			default:
				select {
				case <-t.Done():
					return
				default:
				}
				failures++
				if failures >= heartbeatFailures {
					t.markClosed()
					return
				}
			}
			select {
			case <-t.Done():
				return
			case <-ctx.Done():
				return
			case <-time.After(interval):
			}
		}
	}()
}

// RoundTrip sends one request over its own HTTP/2 stream.
func (t *H2Transport) RoundTrip(req *http.Request) (*http.Response, error) {
	select {
	case <-t.closed:
		return nil, ErrClosed
	default:
	}

	out := req.Clone(req.Context())
	out.RequestURI = ""
	// The URL authority is a fixed label: the agent owns the real address and
	// the hub must not be told which APIServer a spoke runs.
	if out.URL != nil {
		out.URL.Scheme = "https"
		out.URL.Host = SpokeHost
	}
	out.Host = SpokeHost
	out.Header.Set(ExchangeHeader, "1")
	out.Header.Set(ClusterHeader, t.cluster)
	// A per-exchange stream makes connection reuse meaningless; saying so keeps
	// a caller's `Connection: close` from closing the whole h2 connection.
	out.Close = false

	resp, err := t.cc.RoundTrip(out)
	if err != nil {
		select {
		case <-t.closed:
			return nil, ErrClosed
		default:
		}
		return nil, fmt.Errorf("tunnel: h2 exchange: %w", err)
	}
	resp.Body = &h2Body{body: resp.Body, tr: t, ctx: req.Context()}
	return resp, nil
}

// h2Body marks the transport closed when the underlying HTTP/2 connection
// breaks mid-stream, while leaving the shared tunnel alive when a single
// caller cancels its context or a single stream is reset.
type h2Body struct {
	body io.ReadCloser
	tr   *H2Transport
	ctx  context.Context
}

// Read implements io.Reader.
func (b *h2Body) Read(p []byte) (int, error) {
	n, err := b.body.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		if isPerStreamError(b.ctx, err) {
			return n, err
		}
		if !b.tr.cc.CanTakeNewRequest() {
			b.tr.markClosed()
		}
	}
	return n, err
}

func isPerStreamError(ctx context.Context, err error) bool {
	if ctx != nil && ctx.Err() != nil {
		return true
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, http.ErrBodyReadAfterClose) {
		return true
	}
	var se http2.StreamError
	return errors.As(err, &se)
}

// Close closes the stream.
func (b *h2Body) Close() error { return b.body.Close() }

// ─────────────────────── framing-independent plumbing ───────────────────────

// readPreamble reads the KP-TUNNEL/2 line and returns the receiving reader.
//
// The reader is returned, not discarded, because the client's next bytes are
// already in it: on h2 that is the HTTP/2 preface, which the hub's client
// writes as its first frame and which usually lands in the same TCP segment as
// the preamble. A bufio.Reader built from scratch afterwards would wait for a
// preface that has already been consumed.
func readPreamble(conn net.Conn, timeout time.Duration) (string, *bufio.Reader, error) {
	if timeout > 0 {
		_ = conn.SetReadDeadline(time.Now().Add(timeout))
		defer func() { _ = conn.SetReadDeadline(time.Time{}) }()
	}
	br := bufio.NewReader(conn)
	cluster, err := ReadHandshake(br)
	if err != nil {
		return "", br, err
	}
	return cluster, br, nil
}

// prefixedConn is a net.Conn whose reads drain already-buffered bytes first.
//
// The hub has read the preamble before it knows which framing follows, so the
// bytes after it may already sit in a bufio.Reader. http2.Server needs a
// net.Conn, and handing it the raw connection would drop them.
type prefixedConn struct {
	net.Conn
	r *bufio.Reader
}

// Read drains the buffered preamble tail before touching the socket.
func (c *prefixedConn) Read(p []byte) (int, error) { return c.r.Read(p) }

var (
	_ http.RoundTripper = (*H2Transport)(nil)
	_ Transport         = (*H2Transport)(nil)
	_ net.Conn          = (*prefixedConn)(nil)
)
