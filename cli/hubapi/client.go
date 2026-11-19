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

// Package hubapi is the kpctl client for the kp-hub semantic API.
//
// It depends only on cli/ui, so both the root command and its subcommands can
// use it without an import cycle.
package hubapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/scclabs/kubeport/cli/ui"
)

// Client calls the kp-hub semantic API.
type Client struct {
	HubURL    string
	APIKey    string
	Cluster   string
	Workspace string
	// IdempotencyKey is sent as X-Kubeport-Idempotency-Key, which the hub
	// records as an annotation so a retried create does not double-book.
	IdempotencyKey string

	http *http.Client
}

// NewClient resolves the endpoint and credentials from flags, environment and
// the client config file, in that order.
func NewClient(a *ui.Attributes) (*Client, error) {
	cfg, err := ui.LoadConfig()
	if err != nil {
		cfg = &ui.Config{}
	}
	hubURL, apiKey, cluster, workspace := a.Effective(cfg)
	if hubURL == "" {
		return nil, &ui.Error{
			Code:    "NO_HUB_URL",
			Message: "no kp-hub endpoint configured",
			Hint:    "run `kpctl auth login --hub https://hub.example.com` or set " + ui.EnvHubURL,
		}
	}
	return &Client{
		HubURL:         strings.TrimRight(hubURL, "/"),
		APIKey:         apiKey,
		Cluster:        cluster,
		Workspace:      workspace,
		IdempotencyKey: a.IdempotencyKey,
		http:           &http.Client{Timeout: 60 * time.Second},
	}, nil
}

// Do performs one API call, decoding into out and mapping failures to *ui.Error.
func (c *Client) Do(ctx context.Context, method, path string, body, out any) error {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return &ui.Error{Code: "ENCODE_FAILED", Message: err.Error()}
		}
		reader = bytes.NewReader(raw)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.HubURL+path, reader)
	if err != nil {
		return &ui.Error{Code: "BAD_REQUEST", Message: err.Error()}
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
	}
	if c.Cluster != "" {
		req.Header.Set("X-Kubeport-Cluster", c.Cluster)
	}
	if c.Workspace != "" {
		req.Header.Set("X-Kubeport-Workspace", c.Workspace)
	}
	if c.IdempotencyKey != "" {
		req.Header.Set("X-Kubeport-Idempotency-Key", c.IdempotencyKey)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return &ui.Error{
			Code:      "HUB_UNREACHABLE",
			Message:   err.Error(),
			Hint:      "check VPN / DNS for " + c.HubURL,
			Retryable: true,
		}
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return &ui.Error{Code: "READ_FAILED", Message: err.Error(), Retryable: true}
	}

	if resp.StatusCode >= 300 {
		var apiErr ui.Error
		if json.Unmarshal(raw, &apiErr) == nil && apiErr.Code != "" {
			return &apiErr
		}
		return &ui.Error{
			Code:      "HTTP_" + strings.ReplaceAll(resp.Status, " ", "_"),
			Message:   strings.TrimSpace(string(raw)),
			Retryable: resp.StatusCode >= 500,
		}
	}
	if out == nil || len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return &ui.Error{Code: "DECODE_FAILED", Message: err.Error()}
	}
	return nil
}

// Get is a convenience wrapper for GET requests.
func (c *Client) Get(ctx context.Context, path string, out any) error {
	return c.Do(ctx, http.MethodGet, path, nil, out)
}

// Post is a convenience wrapper for POST requests.
func (c *Client) Post(ctx context.Context, path string, body, out any) error {
	return c.Do(ctx, http.MethodPost, path, body, out)
}

// Delete is a convenience wrapper for DELETE requests.
func (c *Client) Delete(ctx context.Context, path string, out any) error {
	return c.Do(ctx, http.MethodDelete, path, nil, out)
}
