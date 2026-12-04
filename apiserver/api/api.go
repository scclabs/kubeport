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

// Package api is the API server's HTTP contract: the structured error
// vocabulary and the two response writers.
//
// It sits below the handlers so the vocabulary is one type with one spelling.
// An error code is not a log message — kpctl and AI agents branch on it, and
// the console maps it to a sentence — so a code typed by hand in two places is
// a bug waiting for the day the two spellings disagree. The handlers still
// decide which code applies; this package only guarantees there is one.
package api

import (
	"encoding/json"
	"errors"
	"net/http"
)

// Error is a failure the API server reports to a caller.
//
// The JSON shape is deliberately identical to what kpctl prints in agent mode,
// so one decoder handles the CLI's own failures and the API server's.
type Error struct {
	Status    int    `json:"-"`
	Code      string `json:"code"`
	Message   string `json:"message"`
	Hint      string `json:"hint,omitempty"`
	Retryable bool   `json:"retryable"`
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

// Routing headers a caller may set instead of passing namespace/cluster in the path.
const (
	// HeaderCluster selects the target cluster.
	HeaderCluster = "X-Kubeport-Cluster"
	// HeaderNamespace selects the target Kubernetes namespace.
	HeaderNamespace = "X-Kubeport-Namespace"
	// HeaderWorkspace is kept as a compatible fallback alias for HeaderNamespace.
	HeaderWorkspace = "X-Kubeport-Workspace"
)

// Codes stable enough to branch on. The full set is free-form — a new endpoint
// may introduce a new code — but these are the ones a client already branches
// on, so they are named once here rather than retyped at each site.
const (
	CodeUnauthenticated     = "UNAUTHENTICATED"
	CodeForbidden           = "FORBIDDEN"
	CodeCapabilityDisabled  = "CAPABILITY_DISABLED"
	CodeVolumeInUse         = "VOLUME_IN_USE"
	CodeIdempotencyConflict = "IDEMPOTENCY_CONFLICT"
	CodeNotFound            = "NOT_FOUND"
	CodeAlreadyExists       = "ALREADY_EXISTS"
	CodeConflict            = "CONFLICT"
	CodeBadRequest          = "BAD_REQUEST"
	CodeInvalid             = "INVALID"
	CodeMethodNotAllowed    = "METHOD_NOT_ALLOWED"
	CodeClusterBusy         = "CLUSTER_BUSY"
	CodeClusterError        = "CLUSTER_ERROR"
)

// BadRequest reports a malformed or incomplete call.
func BadRequest(message, hint string) *Error {
	return &Error{Status: http.StatusBadRequest, Code: CodeBadRequest, Message: message, Hint: hint}
}

// Unauthenticated reports a missing or rejected credential.
func Unauthenticated(message, hint string) *Error {
	return &Error{Status: http.StatusUnauthorized, Code: CodeUnauthenticated, Message: message, Hint: hint}
}

// Forbidden reports a valid identity that may not do this.
func Forbidden(message, hint string) *Error {
	return &Error{Status: http.StatusForbidden, Code: CodeForbidden, Message: message, Hint: hint}
}

// NotFound reports a missing object or endpoint.
func NotFound(message, hint string) *Error {
	return &Error{Status: http.StatusNotFound, Code: CodeNotFound, Message: message, Hint: hint}
}

// MethodNotAllowed reports a verb an endpoint does not implement.
func MethodNotAllowed(method string) *Error {
	return &Error{Status: http.StatusMethodNotAllowed, Code: CodeMethodNotAllowed,
		Message: method + " is not supported here"}
}

// TooManyRequests reports a caller that exceeded a rate limit.
func TooManyRequests(message, hint string) *Error {
	return &Error{Status: http.StatusTooManyRequests, Code: CodeClusterBusy, Message: message, Hint: hint, Retryable: true}
}

// WriteJSON writes one JSON document with the API server's content type.
func WriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// WriteErr renders err as the structured error body.
//
// mapErr converts an error this package does not know (a Kubernetes status
// error, typically) into an *Error; nil means "no mapping, use the 502 default".
// The API server passes its own mapper so the Kubernetes-specific vocabulary stays in
// the package that speaks to Kubernetes.
func WriteErr(w http.ResponseWriter, err error, mapErr func(error) *Error) {
	var ae *Error
	switch {
	case errors.As(err, &ae):
	case mapErr != nil:
		ae = mapErr(err)
	}
	if ae == nil {
		ae = &Error{Status: http.StatusBadGateway, Code: CodeClusterError, Message: err.Error(), Retryable: true}
	}
	WriteJSON(w, ae.Status, ae)
}
