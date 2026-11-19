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

// Package tunnel provides the chunked, length-prefixed stream helpers the
// hub and agent use on top of the raw connection: a handshake preamble, a
// framed reader and writer, and an HTTP request tunnel that lets the hub's
// client-go RoundTripper reuse one connection per cluster.
package tunnel

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sync"
	"time"
)

// HandshakeMagic prefixes every tunnel preamble so garbage connections fail fast.
const HandshakeMagic = "KP-TUNNEL/1 "

// WriteHandshake writes the magic, cluster name and a newline.
func WriteHandshake(w io.Writer, cluster string) error {
	_, err := fmt.Fprintf(w, "%s%s\n", HandshakeMagic, cluster)
	return err
}

func peerClusterName(conn net.Conn) string {
	_ = conn.SetReadDeadline(time.Now().Add(15 * time.Second))
	defer func() { _ = conn.SetReadDeadline(time.Time{}) }()
	name, err := ReadHandshake(bufio.NewReader(conn))
	if err != nil {
		return ""
	}
	return name
}

const frameHeaderSize = 4

// WriteFrame sends one length-prefixed frame.
func WriteFrame(w io.Writer, p []byte) error {
	var hdr [frameHeaderSize]byte
	if len(p) > 1<<31-1 {
		return errors.New("tunnel: frame too large")
	}
	binary.BigEndian.PutUint32(hdr[:], uint32(len(p)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	_, err := w.Write(p)
	return err
}

// ReadFrame reads one length-prefixed frame.
func ReadFrame(r io.Reader) ([]byte, error) {
	var hdr [frameHeaderSize]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(hdr[:])
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

// Transport adapts a tunnel connection into an http.RoundTripper so that a
// single client-go client can proxy K8s API, watch and log streams to a
// spoke without any inbound connectivity on the spoke.
type Transport struct {
	mu   sync.Mutex
	conn net.Conn
}

// NewTransport wraps a live tunnel connection.
func NewTransport(conn net.Conn) *Transport { return &Transport{conn: conn} }

// RoundTrip serializes one request/response pair over the tunnel.
//
// RoundTrip must never be returned to the caller concurrently: the tunnel is
// a single ordered stream, so requests are serialized by mu.
func (t *Transport) RoundTrip(req *http.Request) (*http.Response, error) {
	t.mu.Lock()
	defer t.mu.Unlock()

	ctx, cancel := context.WithCancel(req.Context())
	defer cancel()

	if t.conn == nil {
		return nil, ErrClosed
	}

	if err := req.Write(t.conn); err != nil {
		return nil, fmt.Errorf("tunnel: write request: %w", err)
	}
	canceled := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = t.conn.SetReadDeadline(time.Now())
		case <-canceled:
		}
	}()
	defer close(canceled)

	resp, err := http.ReadResponse(bufio.NewReader(t.conn), req)
	if err != nil {
		return nil, fmt.Errorf("tunnel: read response: %w", err)
	}
	return resp, nil
}

// Close drops the tunnel connection.
func (t *Transport) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.conn == nil {
		return nil
	}
	err := t.conn.Close()
	t.conn = nil
	return err
}
