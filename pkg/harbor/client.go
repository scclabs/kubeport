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

// Package harbor is a dependency-free Harbor v2 API client used by
// modules/image for project quotas, robot accounts, repository listing and
// tag garbage collection. It performs no Kubernetes I/O.
package harbor

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Config configures a Client.
type Config struct {
	// Host is the Harbor endpoint including scheme, e.g. https://harbor.example.com.
	Host string
	// Username / Password authenticate as an admin or a robot account.
	Username string
	Password string
	// Insecure skips TLS verification for on-prem certificates.
	Insecure bool
	// Timeout bounds a single request; defaults to 30s.
	Timeout time.Duration
}

// Client is a minimal Harbor v2 API client.
type Client struct {
	base *url.URL
	user string
	pass string
	http *http.Client
}

// New validates cfg and returns a client.
func New(cfg Config) (*Client, error) {
	if cfg.Host == "" {
		return nil, errors.New("harbor: Host is required")
	}
	rawHost := strings.TrimRight(strings.TrimSpace(cfg.Host), "/")
	if !strings.Contains(rawHost, "://") {
		rawHost = "https://" + rawHost
	}
	u, err := url.Parse(rawHost)
	if err != nil {
		return nil, fmt.Errorf("harbor: parse host: %w", err)
	}
	if u.Host == "" {
		return nil, fmt.Errorf("harbor: invalid host %q", cfg.Host)
	}
	timeout := cfg.Timeout
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if cfg.Insecure {
		tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // explicit on-prem opt-in
	}
	return &Client{
		base: u,
		user: cfg.Username,
		pass: cfg.Password,
		http: &http.Client{Timeout: timeout, Transport: tr},
	}, nil
}

// Project is the subset of a Harbor project the image module manages.
type Project struct {
	ProjectID    int               `json:"project_id,omitempty"`
	Name         string            `json:"name"`
	Metadata     map[string]string `json:"metadata,omitempty"`
	StorageLimit int64             `json:"storage_limit,omitempty"`
	RepoCount    int               `json:"repo_count,omitempty"`
}

// EnsureProject creates the project if absent, returning its ID.
func (c *Client) EnsureProject(ctx context.Context, project Project) (int, error) {
	existing, err := c.Project(ctx, project.Name)
	if err != nil {
		return 0, err
	}
	if existing != nil {
		return existing.ProjectID, nil
	}
	var created Project
	if err := c.do(ctx, http.MethodPost, "/api/v2.0/projects", project, &created); err != nil {
		return 0, err
	}
	if created.ProjectID == 0 {
		// Harbor returns 201 without a body; resolve the ID explicitly.
		got, err := c.Project(ctx, project.Name)
		if err != nil {
			return 0, err
		}
		if got == nil {
			return 0, fmt.Errorf("harbor: project %q not found after creation", project.Name)
		}
		return got.ProjectID, nil
	}
	return created.ProjectID, nil
}

// Project resolves a project by name; a missing project yields (nil, nil).
func (c *Client) Project(ctx context.Context, name string) (*Project, error) {
	var out Project
	err := c.do(ctx, http.MethodGet, "/api/v2.0/projects/"+url.PathEscape(name), nil, &out)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &out, nil
}

type harborQuota struct {
	ID int64 `json:"id"`
}

// SetQuota applies a storage quota (bytes) via Harbor v2's quotas API while
// preserving the project's existing visibility setting (defaulting to private).
func (c *Client) SetQuota(ctx context.Context, project string, limitBytes int64) error {
	proj, err := c.Project(ctx, project)
	if err != nil {
		return err
	}
	if proj == nil {
		return fmt.Errorf("harbor: project %q not found for quota update", project)
	}
	if proj.Metadata == nil || proj.Metadata["public"] == "" {
		metaBody := map[string]any{
			"metadata": map[string]string{
				"public": "false",
			},
		}
		if err := c.do(ctx, http.MethodPut, "/api/v2.0/projects/"+url.PathEscape(project), metaBody, nil); err != nil {
			return err
		}
	}
	var quotas []harborQuota
	qPath := fmt.Sprintf("/api/v2.0/quotas?reference=project&reference_id=%d", proj.ProjectID)
	if err := c.do(ctx, http.MethodGet, qPath, nil, &quotas); err != nil {
		return err
	}
	if len(quotas) == 0 {
		return nil
	}
	quotaBody := map[string]any{
		"hard": map[string]int64{
			"storage": limitBytes,
		},
	}
	return c.do(ctx, http.MethodPut, fmt.Sprintf("/api/v2.0/quotas/%d", quotas[0].ID), quotaBody, nil)
}

// RobotAccount is the least-privilege credential bound to a tenant project.
type RobotAccount struct {
	ID       int64  `json:"id,omitempty"`
	Name     string `json:"name"`
	Token    string `json:"token,omitempty"`
	Secret   string `json:"secret,omitempty"`
	Duration int    `json:"duration,omitempty"`
	Level    string `json:"level,omitempty"`
}

// CreateRobotAccount mints a non-expiring pull/push robot account for one project.
func (c *Client) CreateRobotAccount(ctx context.Context, project, name string) (*RobotAccount, error) {
	shortName := strings.TrimPrefix(name, "robot$")
	body := map[string]any{
		"name":     shortName,
		"duration": -1,
		"level":    "project",
		"permissions": []map[string]any{
			{
				"kind":      "project",
				"namespace": project,
				"access": []map[string]string{
					{"action": "pull", "resource": "repository"},
					{"action": "push", "resource": "repository"},
				},
			},
		},
	}
	var out RobotAccount
	if err := c.do(ctx, http.MethodPost, "/api/v2.0/robots", body, &out); err != nil {
		return nil, err
	}
	if out.Token == "" {
		out.Token = out.Secret
	}
	return &out, nil
}

// RobotAccountName is Harbor's canonical robot name inside a project.
//
// Harbor mints a robot as "{project}+{name}" under the "robot$" prefix and
// the API expects that suffix, so callers pass the account's short name and
// get the wire name back here.
func RobotAccountName(project, name string) string {
	return project + "+" + strings.TrimPrefix(name, "robot$")
}

// FindRobot returns the robot account with the given short name inside project, or nil.
func (c *Client) FindRobot(ctx context.Context, project, name string) (*RobotAccount, error) {
	proj, err := c.Project(ctx, project)
	if err != nil {
		return nil, err
	}
	if proj == nil {
		return nil, nil
	}
	q := url.QueryEscape(fmt.Sprintf("Level=project,ProjectID=%d", proj.ProjectID))
	want := RobotAccountName(project, name)
	wantPrefixed := "robot$" + want
	for page := 1; ; page++ {
		var batch []RobotAccount
		path := fmt.Sprintf("/api/v2.0/robots?q=%s&page=%d&page_size=100", q, page)
		if err := c.do(ctx, http.MethodGet, path, nil, &batch); err != nil {
			return nil, err
		}
		for i := range batch {
			if batch[i].Name == want || batch[i].Name == wantPrefixed {
				if batch[i].Token == "" {
					batch[i].Token = batch[i].Secret
				}
				return &batch[i], nil
			}
		}
		if len(batch) < 100 {
			return nil, nil
		}
	}
}

// CurrentUser probes Harbor's authenticated identity endpoint to validate
// connectivity and admin credentials.
func (c *Client) CurrentUser(ctx context.Context) error {
	var user map[string]any
	return c.do(ctx, http.MethodGet, "/api/v2.0/users/current", nil, &user)
}

// Repository summarizes one repository in a project.
type Repository struct {
	Name      string `json:"name"`
	Size      int64  `json:"size"`
	Artifacts int    `json:"artifact_count"`
	Updated   string `json:"update_time"`
}

// ListRepositories pages through a project's repositories.
func (c *Client) ListRepositories(ctx context.Context, project string) ([]Repository, error) {
	var all []Repository
	for page := 1; ; page++ {
		var batch []Repository
		path := fmt.Sprintf("/api/v2.0/projects/%s/repositories?page=%d&page_size=100",
			url.PathEscape(project), page)
		if err := c.do(ctx, http.MethodGet, path, nil, &batch); err != nil {
			return nil, err
		}
		all = append(all, batch...)
		if len(batch) < 100 {
			return all, nil
		}
	}
}

// ProjectUsageGiB sums repository sizes in a project and returns GiB.
func (c *Client) ProjectUsageGiB(ctx context.Context, project string) (float64, error) {
	repos, err := c.ListRepositories(ctx, project)
	if err != nil {
		return 0, err
	}
	var total int64
	for _, r := range repos {
		total += r.Size
	}
	return float64(total) / (1 << 30), nil
}

// ErrNotFound is returned on HTTP 404.
var ErrNotFound = errors.New("harbor: not found")

// APIError carries a non-2xx Harbor response.
type APIError struct {
	Status int
	Body   string
}

func (e *APIError) Error() string {
	return "harbor: HTTP " + strconv.Itoa(e.Status) + ": " + strings.TrimSpace(e.Body)
}

func (c *Client) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return fmt.Errorf("harbor: marshal: %w", err)
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base.String()+path, body)
	if err != nil {
		return fmt.Errorf("harbor: build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.user != "" {
		req.SetBasicAuth(c.user, c.pass)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("harbor: %s %s: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()

	switch {
	case resp.StatusCode == http.StatusNotFound:
		return ErrNotFound
	case resp.StatusCode >= 300:
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return &APIError{Status: resp.StatusCode, Body: string(raw)}
	case out == nil || resp.StatusCode == http.StatusNoContent:
		return nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		if errors.Is(err, io.EOF) {
			return nil
		}
		return fmt.Errorf("harbor: decode: %w", err)
	}
	return nil
}
