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
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// HandshakeMagic prefixes every tunnel preamble so garbage connections fail fast.
//
// Version 2 means one yamux stream per HTTP exchange; version 1 was a single
// serialized stream and cannot carry a watch or a log tail alongside anything
// else.
const HandshakeMagic = "KP-TUNNEL/2 "

// SpokeHost is the placeholder Host every tunneled request carries. The agent
// rewrites it to the spoke APIServer, so the hub never needs the spoke address.
const SpokeHost = "spoke.kubeport.internal"

// WriteHandshake writes the magic, cluster name and a newline.
func WriteHandshake(w io.Writer, cluster string) error {
	_, err := fmt.Fprintf(w, "%s%s\n", HandshakeMagic, cluster)
	return err
}

// ReadHandshake parses the magic and returns the cluster name.
func ReadHandshake(r *bufio.Reader) (string, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return "", err
	}
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, HandshakeMagic) {
		return "", errors.New("tunnel: bad handshake")
	}
	return strings.TrimPrefix(line, HandshakeMagic), nil
}

const (
	frameHeaderSize = 4
	// MaxFrameSize bounds a single length-prefixed frame so a corrupt or
	// malicious 4-byte length prefix cannot trigger a multi-gigabyte allocation.
	MaxFrameSize = 16 << 20
)

// WriteFrame sends one length-prefixed frame.
func WriteFrame(w io.Writer, p []byte) error {
	var hdr [frameHeaderSize]byte
	if len(p) == 0 {
		return errors.New("tunnel: empty frame")
	}
	if len(p) > MaxFrameSize {
		return fmt.Errorf("tunnel: frame too large (%d > %d)", len(p), MaxFrameSize)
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
	if n == 0 {
		return nil, errors.New("tunnel: empty frame")
	}
	if n > MaxFrameSize {
		return nil, fmt.Errorf("tunnel: frame too large (%d > %d)", n, MaxFrameSize)
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

// writeExchange serializes one request onto a stream.
//
// http.Request.Write handles both a known Content-Length and chunked framing,
// so the request travels as ordinary HTTP/1.1 and the agent can hand it to
// the APIServer with a plain UpgradeAwareHandler.
func writeExchange(w io.Writer, req *http.Request) error {
	clone := req.Clone(req.Context())
	clone.RequestURI = ""
	if clone.URL != nil {
		clone.URL.Scheme = ""
		clone.URL.Host = ""
	}
	clone.Host = SpokeHost
	return clone.Write(w)
}

// readExchange parses one request written by writeExchange.
func readExchange(r *bufio.Reader) (*http.Request, error) {
	req, err := http.ReadRequest(r)
	if err != nil {
		return nil, err
	}
	return req, nil
}

// writeResponse serializes one response onto a stream.
//
// A response body whose length is unknown is written chunked, which is what
// makes `logs -f` and long watch calls stream as they arrive rather than
// buffering until the tail finishes.
func writeResponse(w io.Writer, resp *http.Response) error {
	clone := *resp
	clone.Close = true
	clone.Request = nil
	return clone.Write(w)
}

// readResponse parses one response written by writeResponse. The caller owns
// the returned body and must close it.
func readResponse(r *bufio.Reader) (*http.Response, error) {
	return http.ReadResponse(r, nil)
}

// streamContext closes a tunnel stream when ctx is cancelled.
//
// yamux streams expose no deadline, so context cancellation is expressed as
// closing the stream: the peer sees EOF and the in-flight request aborts
// instead of hanging for its full server-side timeout.
func streamContext(ctx context.Context, s io.Closer) (stop func()) {
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = s.Close()
		case <-done:
		}
	}()
	return func() { close(done) }
}
