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

package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
)

// MaxBody bounds control-plane JSON DTO request body reads at 64 KiB
// (Kubernetes manifest passthrough uses k8sproxy's separate 8 MiB limit).
const MaxBody = 64 << 10

// ResolveRequestedNamespace extracts the target namespace from the chi URL
// params, request headers, or query parameters, in that order.
func ResolveRequestedNamespace(r *http.Request) string {
	for _, v := range []string{
		chi.URLParam(r, "namespace"),
		r.Header.Get(HeaderNamespace),
		r.URL.Query().Get("namespace"),
	} {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

// UnmarshalBodyStrict decodes a JSON request body into dst and rejects unknown
// fields so typos fail loudly instead of being silently ignored.
func UnmarshalBodyStrict(raw []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if dec.More() {
		return fmt.Errorf("request body must contain exactly one JSON value")
	}
	return nil
}

// ReadBody reads a required JSON/YAML request body bounded by MaxBody.
func ReadBody(r *http.Request) ([]byte, error) {
	raw, err := ReadBodyOptional(r)
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, BadRequest("empty body", "send a JSON request body")
	}
	return raw, nil
}

// ReadBodyOptional reads an optional request body bounded by MaxBody.
func ReadBodyOptional(r *http.Request) ([]byte, error) {
	if r.Body == nil {
		return nil, nil
	}
	defer func() { _ = r.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(r.Body, MaxBody+1))
	if err != nil {
		return nil, BadRequest("read body: "+err.Error(), "")
	}
	if len(raw) > MaxBody {
		return nil, &Error{
			Status:  http.StatusRequestEntityTooLarge,
			Code:    "PAYLOAD_TOO_LARGE",
			Message: fmt.Sprintf("request body exceeds %d bytes", MaxBody),
		}
	}
	return raw, nil
}
