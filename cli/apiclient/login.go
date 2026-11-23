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

package apiclient

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/scclabs/kubeport/cli/ui"
)

// Session is what a password login returns.
type Session struct {
	Token     string `json:"token"`
	ExpiresAt string `json:"expiresAt"`
	Principal string `json:"principal"`
}

// Login exchanges a "name@tenant" password for a session token.
//
// It builds its own client because the caller has no key yet — the whole point
// of the call is to get one. Only the server URL and the two credentials are sent.
func Login(ctx context.Context, serverURL, user, password string) (*Session, error) {
	c := &Client{ServerURL: strings.TrimRight(serverURL, "/"), http: &http.Client{Timeout: 60 * time.Second}}
	var sess Session
	if err := c.Do(ctx, http.MethodPost, "/api/v1/auth/login",
		map[string]string{"user": user, "password": password}, &sess); err != nil {
		return nil, err
	}
	if sess.Token == "" {
		return nil, &ui.Error{
			Code:    "LOGIN_FAILED",
			Message: "the API server returned no session token",
			Hint:    "check that kp-apiserver runs with --accounts-file",
		}
	}
	return &sess, nil
}

// Logout ends a session at kp-apiserver. A key is not a session, so a 404-style
// answer is not an error worth surfacing: the local config is cleared either
// way.
func Logout(ctx context.Context, serverURL, token string) error {
	c := &Client{ServerURL: strings.TrimRight(serverURL, "/"), APIKey: token, http: &http.Client{Timeout: 30 * time.Second}}
	err := c.Do(ctx, http.MethodPost, "/api/v1/auth/logout", nil, nil)
	if err != nil {
		// Surfacing "not a session" would turn logging out of a key-based
		// config into a failure; the caller only wants the credential gone.
		var e *ui.Error
		if errors.As(err, &e) && (e.Code == "UNAUTHENTICATED" || strings.HasPrefix(e.Code, "HTTP_4")) {
			return nil
		}
	}
	return err
}
