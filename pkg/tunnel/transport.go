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
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/hashicorp/yamux"
)

// Transport adapts a hub-side tunnel session into an http.RoundTripper.
//
// Every RoundTrip opens its own yamux stream, so a long-running watch or log
// tail occupies one stream and never blocks the next request — the property
// the single-stream version could not offer.
type Transport struct {
	sess *yamux.Session
	// Timeout bounds a request that carries no deadline of its own.
	Timeout time.Duration
}

// NewTransport wraps a live yamux session.
func NewTransport(sess *yamux.Session, timeout time.Duration) *Transport {
	if timeout == 0 {
		timeout = 60 * time.Second
	}
	return &Transport{sess: sess, Timeout: timeout}
}

// Session reports whether the tunnel is still usable.
func (t *Transport) Session() *yamux.Session { return t.sess }

// RoundTrip sends one request over a dedicated stream.
func (t *Transport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.sess == nil || t.sess.IsClosed() {
		return nil, ErrClosed
	}
	stream, err := t.sess.OpenStream()
	if err != nil {
		return nil, fmt.Errorf("tunnel: open stream: %w", err)
	}

	ctx := req.Context()
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, t.Timeout)
		defer cancel()
	}

	writeErr := make(chan error, 1)
	go func() {
		if err := writeExchange(stream, req.WithContext(ctx)); err != nil {
			writeErr <- err
			_ = stream.Close()
			return
		}
		if req.Body != nil {
			_ = req.Body.Close()
		}
		writeErr <- nil
	}()

	stop := streamContext(ctx, stream)
	defer stop()

	br := bufio.NewReader(stream)
	resp, err := readResponse(br)
	if err != nil {
		if cerr := <-writeErr; cerr != nil {
			return nil, fmt.Errorf("tunnel: write request: %w", cerr)
		}
		return nil, fmt.Errorf("tunnel: read response: %w", err)
	}
	resp.Body = &streamBody{body: resp.Body, stream: stream}
	return resp, nil
}

// streamBody closes its stream when the response body is closed.
//
// Without this a refused or abbreviated read would leak a stream per request
// and the session would eventually refuse to open new ones.
type streamBody struct {
	body   io.ReadCloser
	stream net.Conn
}

// Read implements io.Reader.
func (b *streamBody) Read(p []byte) (int, error) { return b.body.Read(p) }

// Close closes the body and then the stream.
func (b *streamBody) Close() error {
	err := b.body.Close()
	if cerr := b.stream.Close(); err == nil {
		err = cerr
	}
	return err
}

// ServeConn answers inbound tunnel streams on the agent side.
//
// Each stream carries exactly one request. The handler returns the response
// to send; returning nil means the stream was closed without an answer.
func ServeConn(ctx context.Context, conn net.Conn, handle func(*http.Request) (*http.Response, error)) {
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

var _ http.RoundTripper = (*Transport)(nil)
