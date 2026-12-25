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

// Package harbor implements a stateless Harbor v2 REST API client for
// kubeport's public image catalog, workspace private image management, and
// scoped external push/pull Project Robot token issuance.
package harbor

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/scclabs/kubeport/pkg/wellknown"
)

const (
	// DefaultPublicProject is the Harbor project serving platform public images.
	DefaultPublicProject = "public"
	// DefaultProjectPrefix prefixes private per-workspace Harbor projects.
	// Empty maps 1:1 with the Kubernetes namespace name (aligned with workspace/imgbuild).
	DefaultProjectPrefix = ""
	// DefaultPublicCacheTTL bounds how long the public image catalog is cached in memory.
	DefaultPublicCacheTTL = 30 * time.Second
	// MaxPageSize caps list pagination size sent to Harbor.
	MaxPageSize = 100
	// ManagedRobotPrefix marks project-level robots minted through kubeport so
	// listing and revocation never touch cluster-internal robots managed by workspace.
	ManagedRobotPrefix = "kp-"
	// DefaultRobotDurationDays is the default lifetime for minted external push/pull tokens.
	DefaultRobotDurationDays = 30
	// DefaultRobotMaxDurationDays caps the lifetime of minted external push/pull tokens.
	DefaultRobotMaxDurationDays = 365

	maxRobotListPages        = 10
	maxResponseBodySize      = 4 << 20
	publicImagesFetchWorkers = 8
)

// RobotAccess controls the repository actions granted to a minted project robot.
type RobotAccess string

const (
	// RobotAccessRead grants repository:pull on the single tenant Harbor project.
	RobotAccessRead RobotAccess = "read"
	// RobotAccessWrite grants repository:pull and repository:push on the single tenant Harbor project.
	RobotAccessWrite RobotAccess = "write"
)

var (
	// ErrNotFound is returned when Harbor responds with HTTP 404 or when a robot does not belong to the project.
	ErrNotFound = errors.New("harbor resource not found")
	// ErrConflict is returned when Harbor responds with HTTP 409 (e.g. duplicate robot name).
	ErrConflict = errors.New("harbor resource already exists")
	// ErrInvalidInput is returned when a repository name, artifact reference, or robot option fails validation.
	ErrInvalidInput = errors.New("invalid harbor resource identifier")
	// ErrRedirectDisallowed is returned when Harbor replies with a redirect, preventing BasicAuth leaks.
	ErrRedirectDisallowed = errors.New("harbor client refuses HTTP redirects")

	repoNamePattern  = regexp.MustCompile(`^[a-z0-9]+([._-][a-z0-9]+)*(/[a-z0-9]+([._-][a-z0-9]+)*)*$`)
	tagRefPattern    = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
	digestRefPattern = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)
	robotNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,47}$`)
)

// UpstreamError represents a non-2xx/404 response from Harbor's REST API.
type UpstreamError struct {
	Operation string
	Status    int
}

func (e *UpstreamError) Error() string {
	return fmt.Sprintf("harbor %s failed with status %d", e.Operation, e.Status)
}

// Retryable reports whether retrying the upstream Harbor call may succeed.
func (e *UpstreamError) Retryable() bool {
	return e.Status == http.StatusTooManyRequests || e.Status >= http.StatusInternalServerError
}

// ValidateRepository verifies that repo is a safe, relative OCI repository path
// (no registry host, no leading/trailing slash, no "." or ".." path traversal).
func ValidateRepository(repo string) error {
	if repo == "" || len(repo) > 200 || !repoNamePattern.MatchString(repo) {
		return fmt.Errorf("%w: repository %q must match lowercase OCI path segments (e.g. alice/devbox)", ErrInvalidInput, repo)
	}
	return nil
}

// ValidateReference verifies that ref is either an OCI tag or a sha256 digest,
// rejecting path traversal segments such as "." or "..".
func ValidateReference(ref string) error {
	if digestRefPattern.MatchString(ref) || tagRefPattern.MatchString(ref) {
		return nil
	}
	return fmt.Errorf("%w: reference %q must be a valid OCI tag or sha256:<64-hex> digest", ErrInvalidInput, ref)
}

// ValidateRobotName validates the caller-supplied token name suffix (with or
// without the "kp-" prefix).
func ValidateRobotName(name string) error {
	short := strings.TrimPrefix(strings.TrimSpace(name), ManagedRobotPrefix)
	if short == "" || !robotNamePattern.MatchString(short) {
		return fmt.Errorf("%w: robot name %q must start with [a-z0-9] and contain only [a-z0-9._-] (max 48 chars)", ErrInvalidInput, name)
	}
	return nil
}

// Config configures the Harbor v2 client.
type Config struct {
	URL                      string
	Username                 string
	Password                 string
	CAFile                   string
	Insecure                 bool
	PublicProject            string
	ProjectPrefix            string
	PublicCacheTTL           time.Duration
	RobotDefaultDurationDays int
	RobotMaxDurationDays     int
	HTTPClient               *http.Client
}

// Client queries Harbor's /api/v2.0 REST endpoints using a dedicated, non-admin
// platform System Robot account.
type Client struct {
	cfg        Config
	baseURL    string
	httpClient *http.Client

	pubMu       sync.Mutex
	pubCached   []PublicImage
	pubCachedAt time.Time
	pubLoading  chan struct{}
	pubLoadErr  error
}

// Repository summarizes one Harbor repository inside a project.
type Repository struct {
	Name          string `json:"name"`
	FullName      string `json:"fullName"`
	ArtifactCount int64  `json:"artifactCount"`
	PullCount     int64  `json:"pullCount"`
	UpdateTime    string `json:"updateTime,omitempty"`
}

// ScanSummary summarizes Trivy vulnerability counts on an artifact.
type ScanSummary struct {
	Status   string `json:"status,omitempty"`
	Total    int    `json:"total,omitempty"`
	Critical int    `json:"critical,omitempty"`
	High     int    `json:"high,omitempty"`
	Medium   int    `json:"medium,omitempty"`
	Low      int    `json:"low,omitempty"`
}

// Artifact describes one OCI artifact (digest + tags + scan summary) in Harbor.
type Artifact struct {
	Repository  string            `json:"repository"`
	Digest      string            `json:"digest"`
	Tags        []string          `json:"tags,omitempty"`
	ImageRef    string            `json:"imageRef"`
	TaggedRefs  []string          `json:"taggedRefs,omitempty"`
	Size        int64             `json:"size"`
	PushTime    string            `json:"pushTime,omitempty"`
	Labels      []string          `json:"labels,omitempty"`
	Annotations map[string]string `json:"annotations,omitempty"`
	Scan        *ScanSummary      `json:"scan,omitempty"`
}

// PublicImage represents one entry in the platform public image catalog.
type PublicImage struct {
	Repository       string       `json:"repository"`
	Tag              string       `json:"tag,omitempty"`
	Digest           string       `json:"digest"`
	ImageRef         string       `json:"imageRef"`
	TaggedRef        string       `json:"taggedRef,omitempty"`
	DisplayName      string       `json:"displayName,omitempty"`
	Description      string       `json:"description,omitempty"`
	Category         string       `json:"category,omitempty"`
	Framework        string       `json:"framework,omitempty"`
	FrameworkVersion string       `json:"frameworkVersion,omitempty"`
	CUDA             string       `json:"cuda,omitempty"`
	Python           string       `json:"python,omitempty"`
	MinDriverVersion string       `json:"minDriverVersion,omitempty"`
	Size             int64        `json:"size"`
	PushTime         string       `json:"pushTime,omitempty"`
	Scan             *ScanSummary `json:"scan,omitempty"`
}

// PublicImageFilter filters the public image catalog.
type PublicImageFilter struct {
	Category  string
	Framework string
	CUDA      string
	Query     string
}

// Quota reports Harbor storage quota and usage for a workspace project.
type Quota struct {
	Project      string `json:"project"`
	StorageHard  int64  `json:"storageHard"`
	StorageUsed  int64  `json:"storageUsed"`
	ArtifactHard int64  `json:"artifactHard,omitempty"`
	ArtifactUsed int64  `json:"artifactUsed,omitempty"`
}

// ProjectRobot summarizes one kubeport-managed project-level Harbor robot account.
// It never includes the secret value.
type ProjectRobot struct {
	ID           int64       `json:"id"`
	Name         string      `json:"name"`
	ShortName    string      `json:"shortName"`
	Project      string      `json:"project"`
	Description  string      `json:"description,omitempty"`
	Creator      string      `json:"creator,omitempty"`
	Access       RobotAccess `json:"access"`
	Disabled     bool        `json:"disabled,omitempty"`
	DurationDays int64       `json:"durationDays,omitempty"`
	CreatedAt    string      `json:"createdAt,omitempty"`
	ExpiresAt    string      `json:"expiresAt,omitempty"`
}

// CreateRobotOptions configures one newly minted project-level push/pull robot.
type CreateRobotOptions struct {
	Name         string
	Description  string
	Creator      string
	Access       RobotAccess
	DurationDays int
}

// CreatedRobot returns the minted project-level robot metadata along with its
// one-time secret and ready-to-run docker login command.
type CreatedRobot struct {
	ProjectRobot
	Secret             string `json:"secret"`
	Registry           string `json:"registry"`
	OCIPrefix          string `json:"ociPrefix"`
	DockerLoginCommand string `json:"dockerLoginCommand"`
}

func refuseRedirect(*http.Request, []*http.Request) error {
	return ErrRedirectDisallowed
}

// NewClient creates a Harbor v2 REST client.
func NewClient(cfg *Config) (*Client, error) {
	if cfg == nil {
		return nil, errors.New("harbor config is required")
	}
	c := *cfg
	base := strings.TrimRight(strings.TrimSpace(c.URL), "/")
	if base == "" {
		return nil, errors.New("harbor URL is required")
	}
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, fmt.Errorf("invalid harbor URL %q", base)
	}
	if u.Scheme == "http" {
		slog.Warn("harbor: configured with plaintext http:// URL; BasicAuth credentials will be sent unencrypted", "url", base)
	} else if c.Insecure {
		slog.Warn("harbor: TLS certificate verification is disabled (--harbor-insecure)", "url", base)
	}
	if c.PublicProject == "" {
		c.PublicProject = DefaultPublicProject
	}
	if c.PublicCacheTTL <= 0 {
		c.PublicCacheTTL = DefaultPublicCacheTTL
	}
	if c.RobotDefaultDurationDays <= 0 {
		c.RobotDefaultDurationDays = DefaultRobotDurationDays
	}
	if c.RobotMaxDurationDays <= 0 {
		c.RobotMaxDurationDays = DefaultRobotMaxDurationDays
	}
	if c.RobotDefaultDurationDays > c.RobotMaxDurationDays {
		c.RobotDefaultDurationDays = c.RobotMaxDurationDays
	}

	var hc *http.Client
	if c.HTTPClient != nil {
		cp := *c.HTTPClient
		cp.CheckRedirect = refuseRedirect
		hc = &cp
	} else {
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12}
		if c.Insecure {
			tlsCfg.InsecureSkipVerify = true //nolint:gosec // operator-configured --harbor-insecure
		}
		if caFile := strings.TrimSpace(c.CAFile); caFile != "" {
			pemData, readErr := os.ReadFile(caFile) // #nosec G304 -- operator-supplied CA bundle path
			if readErr != nil {
				return nil, fmt.Errorf("read harbor CA file %q: %w", caFile, readErr)
			}
			pool, poolErr := x509.SystemCertPool()
			if poolErr != nil || pool == nil {
				pool = x509.NewCertPool()
			}
			if !pool.AppendCertsFromPEM(pemData) {
				return nil, fmt.Errorf("parse harbor CA file %q: no valid PEM certificates found", caFile)
			}
			tlsCfg.RootCAs = pool
		}
		tr.TLSClientConfig = tlsCfg
		hc = &http.Client{
			Transport:     tr,
			Timeout:       30 * time.Second,
			CheckRedirect: refuseRedirect,
		}
	}
	return &Client{cfg: c, baseURL: base, httpClient: hc}, nil
}

// RegistryHost returns the registry host[:port] without scheme.
func (c *Client) RegistryHost() string {
	u, err := url.Parse(c.baseURL)
	if err == nil && u.Host != "" {
		return u.Host
	}
	return strings.TrimRight(strings.TrimPrefix(strings.TrimPrefix(c.baseURL, "https://"), "http://"), "/")
}

// ProjectName maps a Kubernetes workspace/namespace to its default Harbor project name.
func (c *Client) ProjectName(namespace string) string {
	return strings.ToLower(c.cfg.ProjectPrefix + namespace)
}

// OCIPrefix returns the full OCI image prefix (host/project) for a Harbor project.
func (c *Client) OCIPrefix(project string) string {
	return c.RegistryHost() + "/" + project
}

// PublicProject returns the configured Harbor public project name.
func (c *Client) PublicProject() string { return c.cfg.PublicProject }

// RobotDefaultDurationDays returns the default lifetime in days for minted tokens.
func (c *Client) RobotDefaultDurationDays() int { return c.cfg.RobotDefaultDurationDays }

// RobotMaxDurationDays returns the maximum lifetime in days for minted tokens.
func (c *Client) RobotMaxDurationDays() int { return c.cfg.RobotMaxDurationDays }

// EncodeRepository double-URL-encodes a repository name as required by Harbor v2 API
// when the repository contains slashes (e.g. "alice/devbox" -> "alice%252Fdevbox").
func EncodeRepository(repo string) string {
	return url.PathEscape(url.PathEscape(strings.Trim(repo, "/")))
}

type rawRepo struct {
	Name          string `json:"name"`
	ArtifactCount int64  `json:"artifact_count"`
	PullCount     int64  `json:"pull_count"`
	UpdateTime    string `json:"update_time"`
}

// ListRepositories lists repositories inside a Harbor project.
func (c *Client) ListRepositories(ctx context.Context, project string, page, pageSize int, query string) ([]Repository, int, error) {
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = 20
	}
	if pageSize > MaxPageSize {
		pageSize = MaxPageSize
	}
	params := url.Values{
		"page":      {strconv.Itoa(page)},
		"page_size": {strconv.Itoa(pageSize)},
	}
	if q := strings.TrimSpace(query); q != "" {
		if strings.ContainsRune(q, ',') {
			return nil, 0, fmt.Errorf("%w: query filter must not contain commas", ErrInvalidInput)
		}
		params.Set("q", "name=~"+q)
	}
	path := fmt.Sprintf("/api/v2.0/projects/%s/repositories?%s", url.PathEscape(project), params.Encode())
	status, hdr, body, err := c.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, 0, err
	}
	if status == http.StatusNotFound {
		return []Repository{}, 0, nil
	}
	if status == http.StatusForbidden {
		if exists, headErr := c.projectExists(ctx, project); headErr == nil && !exists {
			return []Repository{}, 0, nil
		}
	}
	if status != http.StatusOK {
		return nil, 0, &UpstreamError{Operation: "list repositories", Status: status}
	}
	var raw []rawRepo
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, 0, fmt.Errorf("decode harbor repositories: %w", err)
	}
	prefix := project + "/"
	out := make([]Repository, 0, len(raw))
	for _, r := range raw {
		out = append(out, Repository{
			Name:          strings.TrimPrefix(r.Name, prefix),
			FullName:      r.Name,
			ArtifactCount: r.ArtifactCount,
			PullCount:     r.PullCount,
			UpdateTime:    r.UpdateTime,
		})
	}
	total := len(out)
	if tc, err := strconv.Atoi(hdr.Get("X-Total-Count")); err == nil && tc >= len(out) {
		total = tc
	}
	return out, total, nil
}

type rawArtifact struct {
	Digest      string                  `json:"digest"`
	Size        int64                   `json:"size"`
	PushTime    string                  `json:"push_time"`
	Tags        []struct{ Name string } `json:"tags"`
	Labels      []struct{ Name string } `json:"labels"`
	Annotations map[string]string       `json:"annotations"`
	ExtraAttrs  struct {
		Config struct {
			Labels map[string]string `json:"Labels"`
		} `json:"config"`
	} `json:"extra_attrs"`
	ScanOverview map[string]struct {
		ScanStatus string `json:"scan_status"`
		Summary    struct {
			Total   int            `json:"total"`
			Summary map[string]int `json:"summary"`
		} `json:"summary"`
	} `json:"scan_overview"`
}

func (c *Client) toArtifact(project, repo string, r *rawArtifact) Artifact {
	tags := make([]string, 0, len(r.Tags))
	for _, t := range r.Tags {
		if t.Name != "" {
			tags = append(tags, t.Name)
		}
	}
	labels := make([]string, 0, len(r.Labels))
	for _, l := range r.Labels {
		if l.Name != "" {
			labels = append(labels, l.Name)
		}
	}
	ann := map[string]string{}
	for k, v := range r.ExtraAttrs.Config.Labels {
		ann[k] = v
	}
	for k, v := range r.Annotations {
		ann[k] = v
	}
	var scan *ScanSummary
	for _, ov := range r.ScanOverview {
		scan = &ScanSummary{
			Status:   ov.ScanStatus,
			Total:    ov.Summary.Total,
			Critical: ov.Summary.Summary["Critical"],
			High:     ov.Summary.Summary["High"],
			Medium:   ov.Summary.Summary["Medium"],
			Low:      ov.Summary.Summary["Low"],
		}
		break
	}
	base := c.RegistryHost() + "/" + project + "/" + strings.Trim(repo, "/")
	taggedRefs := make([]string, 0, len(tags))
	for _, t := range tags {
		taggedRefs = append(taggedRefs, base+":"+t)
	}
	var annOut map[string]string
	if len(ann) > 0 {
		annOut = ann
	}
	return Artifact{
		Repository:  strings.Trim(repo, "/"),
		Digest:      r.Digest,
		Tags:        tags,
		ImageRef:    base + "@" + r.Digest,
		TaggedRefs:  taggedRefs,
		Size:        r.Size,
		PushTime:    r.PushTime,
		Labels:      labels,
		Annotations: annOut,
		Scan:        scan,
	}
}

// ListArtifacts lists artifacts in a Harbor repository.
func (c *Client) ListArtifacts(ctx context.Context, project, repo string, page, pageSize int, query string) ([]Artifact, int, error) {
	if err := ValidateRepository(repo); err != nil {
		return nil, 0, err
	}
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = 20
	}
	if pageSize > MaxPageSize {
		pageSize = MaxPageSize
	}
	params := url.Values{
		"page":               {strconv.Itoa(page)},
		"page_size":          {strconv.Itoa(pageSize)},
		"with_tag":           {"true"},
		"with_label":         {"true"},
		"with_scan_overview": {"true"},
	}
	if q := strings.TrimSpace(query); q != "" {
		if strings.ContainsRune(q, ',') {
			return nil, 0, fmt.Errorf("%w: query filter must not contain commas", ErrInvalidInput)
		}
		params.Set("q", "tags=~"+q)
	}
	path := fmt.Sprintf("/api/v2.0/projects/%s/repositories/%s/artifacts?%s",
		url.PathEscape(project), EncodeRepository(repo), params.Encode())
	status, hdr, body, err := c.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, 0, err
	}
	if status == http.StatusNotFound {
		return []Artifact{}, 0, nil
	}
	if status != http.StatusOK {
		return nil, 0, &UpstreamError{Operation: "list artifacts", Status: status}
	}
	var raw []rawArtifact
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, 0, fmt.Errorf("decode harbor artifacts: %w", err)
	}
	out := make([]Artifact, 0, len(raw))
	for i := range raw {
		out = append(out, c.toArtifact(project, repo, &raw[i]))
	}
	total := len(out)
	if tc, err := strconv.Atoi(hdr.Get("X-Total-Count")); err == nil && tc >= len(out) {
		total = tc
	}
	return out, total, nil
}

// GetArtifact fetches one artifact by tag or sha256 digest.
func (c *Client) GetArtifact(ctx context.Context, project, repo, reference string) (*Artifact, error) {
	if err := ValidateRepository(repo); err != nil {
		return nil, err
	}
	if err := ValidateReference(reference); err != nil {
		return nil, err
	}
	params := url.Values{
		"with_tag":           {"true"},
		"with_label":         {"true"},
		"with_scan_overview": {"true"},
	}
	path := fmt.Sprintf("/api/v2.0/projects/%s/repositories/%s/artifacts/%s?%s",
		url.PathEscape(project), EncodeRepository(repo), url.PathEscape(reference), params.Encode())
	status, _, body, err := c.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	if status == http.StatusNotFound {
		return nil, ErrNotFound
	}
	if status != http.StatusOK {
		return nil, &UpstreamError{Operation: "get artifact", Status: status}
	}
	var raw rawArtifact
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("decode harbor artifact: %w", err)
	}
	art := c.toArtifact(project, repo, &raw)
	return &art, nil
}

// DeleteArtifact deletes an artifact (by tag or sha256 digest) from Harbor.
func (c *Client) DeleteArtifact(ctx context.Context, project, repo, reference string) error {
	if err := ValidateRepository(repo); err != nil {
		return err
	}
	if err := ValidateReference(reference); err != nil {
		return err
	}
	path := fmt.Sprintf("/api/v2.0/projects/%s/repositories/%s/artifacts/%s",
		url.PathEscape(project), EncodeRepository(repo), url.PathEscape(reference))
	status, _, _, err := c.do(ctx, http.MethodDelete, path, nil)
	if err != nil {
		return err
	}
	if status == http.StatusNotFound {
		return ErrNotFound
	}
	if status != http.StatusOK && status != http.StatusNoContent {
		return &UpstreamError{Operation: "delete artifact", Status: status}
	}
	return nil
}

func (c *Client) getProjectID(ctx context.Context, project string) (int64, error) {
	status, _, body, err := c.do(ctx, http.MethodGet, "/api/v2.0/projects/"+url.PathEscape(project), nil)
	if err != nil {
		return 0, err
	}
	if status == http.StatusNotFound {
		return 0, ErrNotFound
	}
	if status == http.StatusForbidden {
		if exists, headErr := c.projectExists(ctx, project); headErr == nil && !exists {
			return 0, ErrNotFound
		}
	}
	if status != http.StatusOK {
		return 0, &UpstreamError{Operation: "get project", Status: status}
	}
	var proj struct {
		ProjectID int64 `json:"project_id"`
	}
	if err := json.Unmarshal(body, &proj); err != nil {
		return 0, fmt.Errorf("decode harbor project: %w", err)
	}
	return proj.ProjectID, nil
}

func (c *Client) projectExists(ctx context.Context, project string) (bool, error) {
	status, _, _, err := c.do(ctx, http.MethodHead, "/api/v2.0/projects?project_name="+url.QueryEscape(project), nil)
	if err != nil {
		return false, err
	}
	switch status {
	case http.StatusOK:
		return true, nil
	case http.StatusNotFound:
		return false, nil
	default:
		return false, &UpstreamError{Operation: "check project", Status: status}
	}
}

// GetProjectQuota reads the Harbor storage and artifact quota for a project.
func (c *Client) GetProjectQuota(ctx context.Context, project string) (*Quota, error) {
	projectID, err := c.getProjectID(ctx, project)
	if err != nil {
		return nil, err
	}
	qPath := fmt.Sprintf("/api/v2.0/quotas?reference=project&reference_id=%d", projectID)
	status, _, body, err := c.do(ctx, http.MethodGet, qPath, nil)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, &UpstreamError{Operation: "list quotas", Status: status}
	}
	var quotas []struct {
		Hard map[string]int64 `json:"hard"`
		Used map[string]int64 `json:"used"`
	}
	if err := json.Unmarshal(body, &quotas); err != nil {
		return nil, fmt.Errorf("decode harbor quotas: %w", err)
	}
	q := &Quota{Project: project, StorageHard: -1}
	if len(quotas) > 0 {
		if v, ok := quotas[0].Hard["storage"]; ok {
			q.StorageHard = v
		}
		q.StorageUsed = quotas[0].Used["storage"]
		q.ArtifactHard = quotas[0].Hard["count"]
		q.ArtifactUsed = quotas[0].Used["count"]
	}
	return q, nil
}

// ListPublicImages aggregates and filters artifacts from the configured public project.
func (c *Client) ListPublicImages(ctx context.Context, filter PublicImageFilter) ([]PublicImage, error) {
	all, err := c.loadPublicImages(ctx)
	if err != nil {
		return nil, err
	}
	cat := strings.TrimSpace(filter.Category)
	fw := strings.TrimSpace(filter.Framework)
	cuda := strings.TrimSpace(filter.CUDA)
	q := strings.ToLower(strings.TrimSpace(filter.Query))

	out := make([]PublicImage, 0, len(all))
	for i := range all {
		img := &all[i]
		if cat != "" && !strings.EqualFold(img.Category, cat) {
			continue
		}
		if fw != "" && !strings.EqualFold(img.Framework, fw) {
			continue
		}
		if cuda != "" && !strings.EqualFold(img.CUDA, cuda) {
			continue
		}
		if q != "" {
			hay := strings.ToLower(img.Repository + " " + img.Tag + " " + img.DisplayName + " " + img.Description + " " + img.Framework)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		out = append(out, *img)
	}
	return out, nil
}

func (c *Client) loadPublicImages(ctx context.Context) ([]PublicImage, error) {
	for {
		c.pubMu.Lock()
		if c.pubCached != nil && time.Since(c.pubCachedAt) < c.cfg.PublicCacheTTL {
			cached := c.pubCached
			c.pubMu.Unlock()
			return cached, nil
		}
		if waitCh := c.pubLoading; waitCh != nil {
			c.pubMu.Unlock()
			select {
			case <-waitCh:
				c.pubMu.Lock()
				cached, err := c.pubCached, c.pubLoadErr
				c.pubMu.Unlock()
				if cached != nil || err != nil {
					return cached, err
				}
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		loadCh := make(chan struct{})
		c.pubLoading = loadCh
		c.pubLoadErr = nil
		c.pubMu.Unlock()

		items, err := c.fetchPublicImages(ctx)

		c.pubMu.Lock()
		if err == nil {
			c.pubCached = items
			c.pubCachedAt = time.Now()
		}
		c.pubLoadErr = err
		c.pubLoading = nil
		close(loadCh)
		c.pubMu.Unlock()
		return items, err
	}
}

func (c *Client) fetchPublicImages(ctx context.Context) ([]PublicImage, error) {
	repos, _, err := c.ListRepositories(ctx, c.cfg.PublicProject, 1, 100, "")
	if err != nil {
		return nil, err
	}
	if len(repos) == 0 {
		return []PublicImage{}, nil
	}

	perRepo := make([][]PublicImage, len(repos))
	var firstErr error
	var errOnce sync.Once
	fetchCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	sem := make(chan struct{}, publicImagesFetchWorkers)
	var wg sync.WaitGroup
	for idx, repo := range repos {
		wg.Add(1)
		go func(i int, repoName string) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-fetchCtx.Done():
				return
			}
			arts, _, aErr := c.ListArtifacts(fetchCtx, c.cfg.PublicProject, repoName, 1, 50, "")
			if aErr != nil {
				if errors.Is(aErr, ErrNotFound) {
					return
				}
				errOnce.Do(func() {
					firstErr = aErr
					cancel()
				})
				return
			}
			imgs := make([]PublicImage, 0, len(arts))
			for j := range arts {
				imgs = append(imgs, artifactToPublicImage(&arts[j]))
			}
			perRepo[i] = imgs
		}(idx, repo.Name)
	}
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}

	total := 0
	for _, imgs := range perRepo {
		total += len(imgs)
	}
	items := make([]PublicImage, 0, total)
	for _, imgs := range perRepo {
		items = append(items, imgs...)
	}
	return items, nil
}

type rawRobotAccess struct {
	Resource string `json:"resource"`
	Action   string `json:"action"`
}

type rawRobotPermission struct {
	Kind      string           `json:"kind"`
	Namespace string           `json:"namespace"`
	Access    []rawRobotAccess `json:"access"`
}

type rawRobot struct {
	ID           int64                `json:"id"`
	Name         string               `json:"name"`
	Description  string               `json:"description,omitempty"`
	Secret       string               `json:"secret,omitempty"`
	Level        string               `json:"level,omitempty"`
	Disable      bool                 `json:"disable,omitempty"`
	Duration     int64                `json:"duration,omitempty"`
	CreationTime string               `json:"creation_time,omitempty"`
	ExpiresAt    int64                `json:"expires_at,omitempty"`
	Permissions  []rawRobotPermission `json:"permissions,omitempty"`
}

type createRobotPayload struct {
	Name        string               `json:"name"`
	Description string               `json:"description,omitempty"`
	Duration    int                  `json:"duration"`
	Level       string               `json:"level"`
	Disable     bool                 `json:"disable"`
	Permissions []rawRobotPermission `json:"permissions"`
}

// ListProjectRobots lists kubeport-managed single-project robots for project.
// Non-kubeport robots (such as workspace-managed cluster pull robots) are
// filtered out so internal credentials are never surfaced or touched.
func (c *Client) ListProjectRobots(ctx context.Context, project string) ([]ProjectRobot, error) {
	if _, err := c.getProjectID(ctx, project); err != nil {
		if errors.Is(err, ErrNotFound) {
			return []ProjectRobot{}, nil
		}
		return nil, err
	}
	out := make([]ProjectRobot, 0)
	for page := 1; page <= maxRobotListPages; page++ {
		params := url.Values{
			"page":      {strconv.Itoa(page)},
			"page_size": {strconv.Itoa(MaxPageSize)},
			"q":         {"name=~" + ManagedRobotPrefix},
		}
		status, _, body, err := c.do(ctx, http.MethodGet, "/api/v2.0/robots?"+params.Encode(), nil)
		if err != nil {
			return nil, err
		}
		if status == http.StatusNotFound {
			return []ProjectRobot{}, nil
		}
		if status != http.StatusOK {
			return nil, &UpstreamError{Operation: "list robots", Status: status}
		}
		var list []rawRobot
		if err := json.Unmarshal(body, &list); err != nil {
			return nil, fmt.Errorf("decode harbor robots: %w", err)
		}
		for i := range list {
			r := &list[i]
			if !isManagedProjectRobot(r, project) {
				continue
			}
			out = append(out, toProjectRobot(r, project))
		}
		if len(list) < MaxPageSize {
			break
		}
	}
	return out, nil
}

// CreateProjectRobot mints a single-project-scoped Harbor robot for external
// docker login/push/pull access. It uses Harbor's system-level robot API
// strictly constrained to one project and repository pull(/push) permissions so
// non-admin platform System Robots can mint tenant tokens without Harbor admin.
// The secret is returned only in this response.
func (c *Client) CreateProjectRobot(ctx context.Context, project string, opts CreateRobotOptions) (*CreatedRobot, error) {
	if err := ValidateRobotName(opts.Name); err != nil {
		return nil, err
	}
	shortName := strings.TrimPrefix(strings.TrimSpace(opts.Name), ManagedRobotPrefix)
	harborShortName := managedProjectRobotPrefix(project) + shortName

	access := opts.Access
	if access == "" {
		access = RobotAccessWrite
	}
	var perms []rawRobotAccess
	switch access {
	case RobotAccessRead:
		perms = []rawRobotAccess{{Resource: "repository", Action: "pull"}}
	case RobotAccessWrite:
		perms = []rawRobotAccess{
			{Resource: "repository", Action: "pull"},
			{Resource: "repository", Action: "push"},
		}
	default:
		return nil, fmt.Errorf("%w: access %q must be \"read\" or \"write\"", ErrInvalidInput, access)
	}

	duration := opts.DurationDays
	if duration == 0 {
		duration = c.cfg.RobotDefaultDurationDays
	}
	if duration < 1 || duration > c.cfg.RobotMaxDurationDays {
		return nil, fmt.Errorf("%w: durationDays must be between 1 and %d", ErrInvalidInput, c.cfg.RobotMaxDurationDays)
	}

	// Verify the target Harbor project exists before minting a project robot.
	if _, err := c.getProjectID(ctx, project); err != nil {
		return nil, err
	}

	desc := formatRobotDescription(opts.Creator, opts.Description)
	payload := createRobotPayload{
		Name:        harborShortName,
		Description: desc,
		Duration:    duration,
		Level:       "system",
		Disable:     false,
		Permissions: []rawRobotPermission{
			{
				Kind:      "project",
				Namespace: project,
				Access:    perms,
			},
		},
	}

	status, _, body, err := c.do(ctx, http.MethodPost, "/api/v2.0/robots", payload)
	if err != nil {
		return nil, err
	}
	if status == http.StatusConflict {
		return nil, ErrConflict
	}
	if status == http.StatusNotFound {
		return nil, ErrNotFound
	}
	if status != http.StatusCreated && status != http.StatusOK {
		return nil, &UpstreamError{Operation: "create robot", Status: status}
	}
	var rr rawRobot
	if err := json.Unmarshal(body, &rr); err != nil {
		return nil, fmt.Errorf("decode created harbor robot: %w", err)
	}
	if rr.Level == "" {
		rr.Level = "system"
	}
	if rr.Description == "" {
		rr.Description = desc
	}
	if rr.Duration == 0 {
		rr.Duration = int64(duration)
	}
	if len(rr.Permissions) == 0 {
		rr.Permissions = payload.Permissions
	}
	meta := toProjectRobot(&rr, project)
	meta.Access = access
	if meta.ExpiresAt == "" {
		meta.ExpiresAt = time.Now().UTC().Add(time.Duration(duration) * 24 * time.Hour).Format(time.RFC3339)
	}
	host := c.RegistryHost()
	return &CreatedRobot{
		ProjectRobot:       meta,
		Secret:             rr.Secret,
		Registry:           host,
		OCIPrefix:          c.OCIPrefix(project),
		DockerLoginCommand: formatDockerLoginCommand(host, meta.Name, rr.Secret),
	}, nil
}

// DeleteProjectRobot revokes one kubeport-managed project-level Harbor robot.
// It verifies ownership against project and the ManagedRobotPrefix before
// deleting so callers cannot perform cross-project IDOR deletion or revoke
// cluster-internal robots managed by workspace.
func (c *Client) DeleteProjectRobot(ctx context.Context, project string, robotID int64) error {
	if robotID <= 0 {
		return fmt.Errorf("%w: robotId must be a positive integer", ErrInvalidInput)
	}
	getPath := fmt.Sprintf("/api/v2.0/robots/%d", robotID)
	status, _, body, err := c.do(ctx, http.MethodGet, getPath, nil)
	if err != nil {
		return err
	}
	if status == http.StatusNotFound {
		return ErrNotFound
	}
	if status != http.StatusOK {
		return &UpstreamError{Operation: "get robot", Status: status}
	}
	var rr rawRobot
	if err := json.Unmarshal(body, &rr); err != nil {
		return fmt.Errorf("decode harbor robot: %w", err)
	}
	if !isManagedProjectRobot(&rr, project) {
		// Return ErrNotFound instead of Forbidden to avoid leaking whether a
		// robot ID exists in another tenant's Harbor project.
		return ErrNotFound
	}
	delStatus, _, _, err := c.do(ctx, http.MethodDelete, getPath, nil)
	if err != nil {
		return err
	}
	if delStatus == http.StatusNotFound {
		return ErrNotFound
	}
	if delStatus != http.StatusOK && delStatus != http.StatusNoContent {
		return &UpstreamError{Operation: "delete robot", Status: delStatus}
	}
	return nil
}

// managedProjectRobotPrefix returns a length-prefixed project robot prefix
// ("kp-<len>-<project>-") that is injective across arbitrary hyphenated project
// names (preventing collisions such as project="team"+name="prod-ci" vs
// project="team-prod"+name="ci").
func managedProjectRobotPrefix(project string) string {
	return fmt.Sprintf("%s%d-%s-", ManagedRobotPrefix, len(project), project)
}

func legacyManagedProjectRobotPrefix(project string) string {
	return ManagedRobotPrefix + project + "-"
}

func isManagedProjectRobot(r *rawRobot, project string) bool {
	if r == nil || len(r.Permissions) != 1 {
		return false
	}
	perm := r.Permissions[0]
	if perm.Kind != "project" || perm.Namespace != project || len(perm.Access) == 0 {
		return false
	}
	// Restrict managed tokens strictly to repository pull/push so elevated
	// system or project-admin robots can never be surfaced or deleted.
	for _, a := range perm.Access {
		if a.Resource != "repository" || (a.Action != "pull" && a.Action != "push") {
			return false
		}
	}
	short := extractRobotShortName(r.Name)
	switch r.Level {
	case "system":
		return strings.HasPrefix(short, managedProjectRobotPrefix(project)) ||
			strings.HasPrefix(short, legacyManagedProjectRobotPrefix(project))
	case "project":
		return strings.HasPrefix(short, ManagedRobotPrefix)
	default:
		return false
	}
}

func extractRobotShortName(fullName string) string {
	if idx := strings.LastIndexAny(fullName, "+$"); idx >= 0 && idx+1 < len(fullName) {
		return fullName[idx+1:]
	}
	return fullName
}

func toProjectRobot(r *rawRobot, project string) ProjectRobot {
	creator, userDesc := parseRobotDescription(r.Description)
	access := RobotAccessRead
	for _, perm := range r.Permissions {
		for _, a := range perm.Access {
			if a.Resource == "repository" && a.Action == "push" {
				access = RobotAccessWrite
				break
			}
		}
	}
	expiresAt := ""
	if r.ExpiresAt > 0 {
		expiresAt = time.Unix(r.ExpiresAt, 0).UTC().Format(time.RFC3339)
	}
	return ProjectRobot{
		ID:           r.ID,
		Name:         r.Name,
		ShortName:    extractRobotShortName(r.Name),
		Project:      project,
		Description:  userDesc,
		Creator:      creator,
		Access:       access,
		Disabled:     r.Disable,
		DurationDays: r.Duration,
		CreatedAt:    r.CreationTime,
		ExpiresAt:    expiresAt,
	}
}

func formatRobotDescription(creator, desc string) string {
	creator = strings.Map(func(r rune) rune {
		if r == '[' || r == ']' || r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, strings.TrimSpace(creator))
	desc = strings.TrimSpace(desc)
	if len(desc) > 200 {
		desc = desc[:200]
	}
	if creator == "" {
		return desc
	}
	tag := "[kubeport creator=" + creator + "]"
	if desc == "" {
		return tag
	}
	return tag + " " + desc
}

func parseRobotDescription(raw string) (creator, desc string) {
	raw = strings.TrimSpace(raw)
	const prefix = "[kubeport creator="
	if !strings.HasPrefix(raw, prefix) {
		return "", raw
	}
	rest := raw[len(prefix):]
	end := strings.IndexByte(rest, ']')
	if end < 0 {
		return "", raw
	}
	return strings.TrimSpace(rest[:end]), strings.TrimSpace(rest[end+1:])
}

func formatDockerLoginCommand(host, username, secret string) string {
	return fmt.Sprintf("docker login %s -u %s -p %s", shellQuote(host), shellQuote(username), shellQuote(secret))
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func artifactToPublicImage(a *Artifact) PublicImage {
	pi := PublicImage{
		Repository: a.Repository,
		Digest:     a.Digest,
		ImageRef:   a.ImageRef,
		Size:       a.Size,
		PushTime:   a.PushTime,
		Scan:       a.Scan,
	}
	if len(a.Tags) > 0 {
		pi.Tag = a.Tags[0]
		pi.TaggedRef = a.TaggedRefs[0]
	}
	attrs := map[string]string{}
	for _, l := range a.Labels {
		if k, v, ok := strings.Cut(l, "="); ok {
			attrs[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
		}
	}
	for k, v := range a.Annotations {
		lk := strings.ToLower(strings.TrimSpace(k))
		attrs[lk] = strings.TrimSpace(v)
	}
	pi.Category = firstNonEmpty(attrs[strings.ToLower(wellknown.AnnotationImageCategory)], attrs["category"])
	pi.Framework = firstNonEmpty(attrs[strings.ToLower(wellknown.AnnotationImageFramework)], attrs["framework"])
	pi.FrameworkVersion = firstNonEmpty(attrs[strings.ToLower(wellknown.AnnotationImageFrameworkVersion)], attrs["frameworkversion"])
	pi.CUDA = firstNonEmpty(attrs[strings.ToLower(wellknown.AnnotationImageCUDA)], attrs["cuda"])
	pi.Python = firstNonEmpty(attrs[strings.ToLower(wellknown.AnnotationImagePython)], attrs["python"])
	pi.MinDriverVersion = firstNonEmpty(attrs[strings.ToLower(wellknown.AnnotationImageMinDriverVersion)], attrs["mindriverversion"])
	pi.DisplayName = firstNonEmpty(attrs[strings.ToLower(wellknown.AnnotationImageDisplayName)], attrs["displayname"], attrs["org.opencontainers.image.title"])
	pi.Description = firstNonEmpty(attrs[strings.ToLower(wellknown.AnnotationImageDescription)], attrs["description"], attrs["org.opencontainers.image.description"])
	return pi
}

func firstNonEmpty(vs ...string) string {
	for _, v := range vs {
		if v != "" {
			return v
		}
	}
	return ""
}

func (c *Client) do(ctx context.Context, method, path string, payload any) (status int, hdr http.Header, body []byte, err error) {
	var bodyReader io.Reader = http.NoBody
	if payload != nil {
		raw, mErr := json.Marshal(payload)
		if mErr != nil {
			return 0, nil, nil, mErr
		}
		bodyReader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bodyReader)
	if err != nil {
		return 0, nil, nil, err
	}
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.cfg.Username != "" {
		req.SetBasicAuth(c.cfg.Username, c.cfg.Password)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBodySize))
	if err != nil {
		return resp.StatusCode, resp.Header, nil, err
	}
	return resp.StatusCode, resp.Header, data, nil
}
