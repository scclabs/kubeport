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
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"strings"
	"testing"
	"time"
)

// mintPKI issues one serving certificate (for the hub, SAN hub.internal) and
// one client certificate (for the agent, DNS SANs given), both from a
// throwaway CA, and returns the CA pool both sides verify with.
//
// This is the pair-a-certificate version of pin_test.go's mintCert: a real
// handshake is what exercises ALPN, and ALPN is the whole negotiation.
func mintPKI(t *testing.T, agentSANs []string) (server, agent tls.Certificate, pool *x509.CertPool) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}
	pool = x509.NewCertPool()
	pool.AddCert(caCert)

	issue := func(serial int64, cn string, dns []string, usages []x509.ExtKeyUsage) tls.Certificate {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		tmpl := &x509.Certificate{
			SerialNumber: big.NewInt(serial),
			Subject:      pkix.Name{CommonName: cn},
			NotBefore:    time.Now().Add(-time.Hour),
			NotAfter:     time.Now().Add(time.Hour),
			KeyUsage:     x509.KeyUsageDigitalSignature,
			ExtKeyUsage:  usages,
			DNSNames:     dns,
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, &key.PublicKey, caKey)
		if err != nil {
			t.Fatal(err)
		}
		return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
	}

	server = issue(2, "hub.internal", []string{"hub.internal"}, []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth})
	agent = issue(3, agentSANs[0], agentSANs, []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth})
	return server, agent, pool
}

// hubTLS is the serving half of the mTLS listener.
func hubTLS(server tls.Certificate, pool *x509.CertPool) *tls.Config { //nolint:gocritic // the pair is minted once per test and the copy is free
	return &tls.Config{
		Certificates: []tls.Certificate{server},
		ClientCAs:    pool,
		ClientAuth:   tls.RequireAndVerifyClientCert,
		MinVersion:   tls.VersionTLS13,
	}
}

// agentDialTLS is the dialing half; the hub's own certificate is checked
// against the same CA the tests minted.
func agentDialTLS(agent tls.Certificate, pool *x509.CertPool) *tls.Config { //nolint:gocritic // see hubTLS
	return &tls.Config{
		Certificates: []tls.Certificate{agent},
		RootCAs:      pool,
		ServerName:   "hub.internal",
		MinVersion:   tls.VersionTLS13,
	}
}

// loopbackHub starts a tunnel Server on an ephemeral port and reports the
// transports agents attach with.
func loopbackHub(t *testing.T, cfg Config, dials chan<- Transport) *Server { //nolint:gocritic // test helper; see NewServer
	t.Helper()
	srv, err := NewServer("127.0.0.1:0", cfg, func(_ string, tr Transport) {
		dials <- tr
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); _ = srv.Close() })
	go func() { _ = srv.Serve(ctx) }()
	return srv
}

// hubHost is "127.0.0.1:<port>" for a Server bound to an ephemeral port.
func hubHost(srv *Server) string { return srv.Addr().String() }

// TestH2RoundTrip is the core promise of the new transport: a request crosses
// an HTTP/2 stream and its response comes back whole, over mTLS, negotiated by
// ALPN with no --transport flag to force it.
func TestH2RoundTrip(t *testing.T) {
	server, agent, pool := mintPKI(t, []string{"bj"})
	dials := make(chan Transport, 1)
	srv := loopbackHub(t, Config{TLS: hubTLS(server, pool)}, dials)

	serveCtx, stopServe := context.WithCancel(context.Background())
	defer stopServe()

	client, err := DialAndServe(serveCtx, "https://"+hubHost(srv), Config{
		ClusterName:       "bj",
		TLS:               agentDialTLS(agent, pool),
		HeartbeatInterval: -1,
	}, func(r *http.Request) (*http.Response, error) {
		// The agent-side handler must see the request the hub sent, and the
		// exchange header is what marks it as a spoke request rather than a
		// control call.
		if got := r.Header.Get(ExchangeHeader); got == "" {
			t.Error("exchange header missing on the agent side")
		}
		body := `{"kind":"Pod","path":"` + r.URL.Path + `"}`
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = client.Close() }()

	var tr Transport
	select {
	case tr = <-dials:
	case <-time.After(5 * time.Second):
		t.Fatal("the hub never saw the agent attach")
	}
	if _, isH2 := tr.(*H2Transport); !isH2 {
		t.Fatalf("ALPN negotiated %T, want *H2Transport", tr)
	}

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet,
		"https://"+SpokeHost+"/api/v1/namespaces/default/pods", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := tr.RoundTrip(req)
	if err != nil {
		t.Fatalf("round trip: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", resp.StatusCode, body)
	}
	if !strings.Contains(string(body), "/api/v1/namespaces/default/pods") {
		t.Fatalf("agent did not receive the request path: %s", body)
	}
}

// TestH2HeartbeatReachesCallback proves a polled beat arrives where the hub
// records it, over the same connection the exchanges use. The agent is given no
// interval at all: the cadence is the hub's, and an agent that cannot push is
// the whole point.
func TestH2HeartbeatReachesCallback(t *testing.T) {
	server, agent, pool := mintPKI(t, []string{"bj"})
	dials := make(chan Transport, 1)
	beats := make(chan Heartbeat, 1)
	srv := loopbackHub(t, Config{
		TLS:               hubTLS(server, pool),
		HeartbeatInterval: 50 * time.Millisecond,
		OnHeartbeat: func(cluster string, hb *Heartbeat) {
			if cluster != "bj" {
				t.Errorf("heartbeat for cluster %q, want bj", cluster)
			}
			select {
			case beats <- *hb:
			default:
			}
		},
	}, dials)

	serveCtx, stopServe := context.WithCancel(context.Background())
	defer stopServe()
	client, err := DialAndServe(serveCtx, "https://"+hubHost(srv), Config{
		ClusterName:  "bj",
		TLS:          agentDialTLS(agent, pool),
		AgentVersion: "v-test",
		AgentCommit:  "deadbeef",
	}, func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
	})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = client.Close() }()

	select {
	case hb := <-beats:
		if hb.Version != "v-test" || hb.Sequence == 0 || hb.StartedAt.IsZero() {
			t.Fatalf("heartbeat not populated: %+v", hb)
		}
		payload, _ := json.Marshal(hb)
		if !strings.Contains(string(payload), `"sequence"`) {
			t.Fatalf("heartbeat wire shape changed: %s", payload)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no heartbeat reached the hub")
	}
}

// TestH2RejectsMismatchedClusterName is the security test: a certificate issued
// for "sh" may not announce itself as "bj", and the hub must drop it before a
// single HTTP/2 byte is read — the preamble check still applies to the new
// transport exactly as it does to yamux.
func TestH2RejectsMismatchedClusterName(t *testing.T) {
	server, agent, pool := mintPKI(t, []string{"sh"})
	dials := make(chan Transport, 1)
	srv := loopbackHub(t, Config{TLS: hubTLS(server, pool)}, dials)

	serveCtx, stopServe := context.WithCancel(context.Background())
	defer stopServe()
	client, err := DialAndServe(serveCtx, "https://"+hubHost(srv), Config{
		ClusterName: "bj", // the certificate says sh
		TLS:         agentDialTLS(agent, pool),
	}, func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
	})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = client.Close() }()

	select {
	case tr := <-dials:
		t.Fatalf("the hub attached a transport for an impersonated cluster (%T)", tr)
	case <-time.After(500 * time.Millisecond):
		// Dropped, as required.
	}
}

// TestYamuxFallback keeps the compatibility promise: an agent that offers only
// the original ALPN still gets the original framing, and a request still
// round-trips over it. This is the path an agent built before the h2 work takes.
func TestYamuxFallback(t *testing.T) {
	server, agent, pool := mintPKI(t, []string{"bj"})
	dials := make(chan Transport, 1)
	srv := loopbackHub(t, Config{TLS: hubTLS(server, pool)}, dials)

	serveCtx, stopServe := context.WithCancel(context.Background())
	defer stopServe()
	client, err := DialAndServe(serveCtx, "https://"+hubHost(srv), Config{
		ClusterName: "bj",
		TLS:         agentDialTLS(agent, pool),
		Transport:   TransportYamux,
	}, func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/plain"}},
			Body:       io.NopCloser(strings.NewReader("yamux " + r.URL.Path)),
		}, nil
	})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = client.Close() }()

	var tr Transport
	select {
	case tr = <-dials:
	case <-time.After(5 * time.Second):
		t.Fatal("the hub never saw the yamux agent attach")
	}
	if _, isYamux := tr.(*yamuxTransport); !isYamux {
		t.Fatalf("ALPN negotiated %T, want *yamuxTransport", tr)
	}

	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet,
		"https://"+SpokeHost+"/healthz", http.NoBody)
	resp, err := tr.RoundTrip(req)
	if err != nil {
		t.Fatalf("round trip: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "yamux /healthz" {
		t.Fatalf("body = %q", body)
	}
}

// TestDialAutoFallsBackToYamux covers a hub that predates ALPN: it negotiates
// nothing, which must be read as yamux rather than as a failure.
func TestDialAutoFallsBackToYamux(t *testing.T) {
	if got := negotiatedTransport(""); got != TransportYamux {
		t.Fatalf("empty ALPN = %q, want yamux", got)
	}
	if got := negotiatedTransport(ALPNH2); got != TransportH2 {
		t.Fatalf("ALPNH2 = %q", got)
	}
	// The pre-release label must still select h2: the framing is identical, and
	// a mixed fleet must not fall back to yamux just because one peer is older.
	if got := negotiatedTransport(ALPNH2Legacy); got != TransportH2 {
		t.Fatalf("ALPNH2Legacy = %q, want h2", got)
	}
}

// TestStreamingIsNotBuffered checks the regression the task called out: a body
// that arrives slowly must arrive at the hub slowly. If the agent buffered the
// response, the first chunk would not be readable until the second was sent.
func TestStreamingIsNotBuffered(t *testing.T) {
	server, agent, pool := mintPKI(t, []string{"bj"})
	dials := make(chan Transport, 1)
	srv := loopbackHub(t, Config{TLS: hubTLS(server, pool)}, dials)

	release := make(chan struct{})
	serveCtx, stopServe := context.WithCancel(context.Background())
	defer stopServe()
	client, err := DialAndServe(serveCtx, "https://"+hubHost(srv), Config{
		ClusterName:       "bj",
		TLS:               agentDialTLS(agent, pool),
		HeartbeatInterval: -1,
	}, func(*http.Request) (*http.Response, error) {
		pr, pw := io.Pipe()
		go func() {
			_, _ = pw.Write([]byte("first\n"))
			<-release
			_, _ = pw.Write([]byte("second\n"))
			_ = pw.Close()
		}()
		return &http.Response{
			StatusCode:    http.StatusOK,
			Header:        http.Header{"Content-Type": []string{"text/plain"}},
			Body:          pr,
			ContentLength: -1,
		}, nil
	})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = client.Close() }()

	tr := <-dials
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet,
		"https://"+SpokeHost+"/logs", http.NoBody)
	resp, err := tr.RoundTrip(req)
	if err != nil {
		t.Fatalf("round trip: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	first := make([]byte, 6)
	if _, err := io.ReadFull(resp.Body, first); err != nil {
		t.Fatalf("first chunk: %v", err)
	}
	if string(first) != "first\n" {
		t.Fatalf("first chunk = %q", first)
	}
	// The second chunk is still gated. That the read above returned at all is
	// the assertion: buffering would have blocked it until release closed.
	close(release)
	rest, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("rest: %v", err)
	}
	if string(rest) != "second\n" {
		t.Fatalf("rest = %q", rest)
	}
}

func TestH2SingleStreamCancelKeepsTunnelAlive(t *testing.T) {
	server, agent, pool := mintPKI(t, []string{"bj"})
	dials := make(chan Transport, 1)
	srv := loopbackHub(t, Config{TLS: hubTLS(server, pool)}, dials)

	serveCtx, stopServe := context.WithCancel(context.Background())
	defer stopServe()
	client, err := DialAndServe(serveCtx, "https://"+hubHost(srv), Config{
		ClusterName:       "bj",
		TLS:               agentDialTLS(agent, pool),
		HeartbeatInterval: -1,
	}, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/stream" {
			pr, pw := io.Pipe()
			go func() {
				_, _ = pw.Write([]byte("chunk1\n"))
				<-r.Context().Done()
				_ = pw.Close()
			}()
			return &http.Response{
				StatusCode:    http.StatusOK,
				Header:        http.Header{"Content-Type": []string{"text/plain"}},
				Body:          pr,
				ContentLength: -1,
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/plain"}},
			Body:       io.NopCloser(strings.NewReader("ok")),
		}, nil
	})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = client.Close() }()

	tr := <-dials
	streamCtx, cancelStream := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(streamCtx, http.MethodGet, "https://"+SpokeHost+"/stream", http.NoBody)
	resp, err := tr.RoundTrip(req)
	if err != nil {
		t.Fatalf("stream round trip: %v", err)
	}
	buf := make([]byte, 7)
	if _, err := io.ReadFull(resp.Body, buf); err != nil {
		t.Fatalf("read first chunk: %v", err)
	}
	// Cancel this single stream and read again to trigger the cancellation error.
	cancelStream()
	_, _ = resp.Body.Read(buf)
	_ = resp.Body.Close()

	// The shared H2 tunnel must remain alive for subsequent requests.
	req2, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://"+SpokeHost+"/healthz", http.NoBody)
	resp2, err := tr.RoundTrip(req2)
	if err != nil {
		t.Fatalf("subsequent request failed after single-stream cancel: %v", err)
	}
	defer func() { _ = resp2.Body.Close() }()
	body, _ := io.ReadAll(resp2.Body)
	if string(body) != "ok" {
		t.Fatalf("subsequent body = %q, want ok", body)
	}
}

func TestReadFrameRejectsOversized(t *testing.T) {
	// 0x7FFFFFFF length prefix must be rejected before allocation.
	hdr := []byte{0x7f, 0xff, 0xff, 0xff}
	if _, err := ReadFrame(strings.NewReader(string(hdr))); err == nil {
		t.Fatal("oversized frame header was accepted")
	}
}

func TestTunnelAddress(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"https://hub.example.com", "hub.example.com:9443"},
		{"https://hub.example.com:443", "hub.example.com:9443"},
		{"https://127.0.0.1:54321", "127.0.0.1:54321"},
		{"hub.example.com:9443", "hub.example.com:9443"},
	}
	for _, tc := range cases {
		got, err := TunnelAddress(tc.in)
		if err != nil || got != tc.want {
			t.Fatalf("TunnelAddress(%q) = (%q, %v), want (%q, nil)", tc.in, got, err, tc.want)
		}
	}
}
