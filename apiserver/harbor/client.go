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
// kubeport's public image catalog and workspace private image endpoints.
package harbor

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultPublicProject is the Harbor project serving platform public images.
	DefaultPublicProject = "public"
	// DefaultProjectPrefix prefixes private per-workspace Harbor projects.
	DefaultProjectPrefix = "ws-"
	// DefaultPublicCacheTTL bounds how long the public image catalog is cached in memory.
	DefaultPublicCacheTTL = 30 * time.Second
	// MaxPageSize caps list pagination size sent to Harbor.
	MaxPageSize = 100
)

var (
	// ErrNotFound is returned when Harbor responds with HTTP 404.
	ErrNotFound = errors.New("harbor resource not found")
	// ErrInvalidInput is returned when a repository name or artifact reference fails OCI syntax validation.
	ErrInvalidInput = errors.New("invalid harbor resource identifier")

	repoNamePattern  = regexp.MustCompile(`^[a-z0-9]+([._-][a-z0-9]+)*(/[a-z0-9]+([._-][a-z0-9]+)*)*$`)
	tagRefPattern    = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
	digestRefPattern = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)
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

// Config configures the Harbor v2 client.
type Config struct {
	URL            string
	Username       string
	Password       string
	Insecure       bool
	PublicProject  string
	ProjectPrefix  string
	PublicCacheTTL time.Duration
	HTTPClient     *http.Client
}

// Client queries Harbor's /api/v2.0 REST endpoints.
type Client struct {
	cfg        Config
	baseURL    string
	httpClient *http.Client

	pubMu       sync.Mutex
	pubCached   []PublicImage
	pubCachedAt time.Time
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
	if c.PublicProject == "" {
		c.PublicProject = DefaultPublicProject
	}
	if c.PublicCacheTTL <= 0 {
		c.PublicCacheTTL = DefaultPublicCacheTTL
	}
	hc := c.HTTPClient
	if hc == nil {
		tr := http.DefaultTransport.(*http.Transport).Clone()
		if c.Insecure {
			tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // operator-configured --harbor-insecure
		}
		hc = &http.Client{Transport: tr, Timeout: 30 * time.Second}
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

// ProjectName maps a Kubernetes workspace/namespace to its Harbor project name.
func (c *Client) ProjectName(namespace string) string {
	return strings.ToLower(c.cfg.ProjectPrefix + namespace)
}

// PublicProject returns the configured Harbor public project name.
func (c *Client) PublicProject() string { return c.cfg.PublicProject }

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
		params.Set("q", "name=~"+q)
	}
	path := fmt.Sprintf("/api/v2.0/projects/%s/repositories?%s", url.PathEscape(project), params.Encode())
	status, hdr, body, err := c.do(ctx, http.MethodGet, path)
	if err != nil {
		return nil, 0, err
	}
	if status == http.StatusNotFound {
		return []Repository{}, 0, nil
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
		params.Set("q", q)
	}
	path := fmt.Sprintf("/api/v2.0/projects/%s/repositories/%s/artifacts?%s",
		url.PathEscape(project), EncodeRepository(repo), params.Encode())
	status, hdr, body, err := c.do(ctx, http.MethodGet, path)
	if err != nil {
		return nil, 0, err
	}
	if status == http.StatusNotFound {
		return nil, 0, ErrNotFound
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

// GetArtifact fetches one artifact by tag or digest.
func (c *Client) GetArtifact(ctx context.Context, project, repo, ref string) (*Artifact, error) {
	if err := ValidateRepository(repo); err != nil {
		return nil, err
	}
	if err := ValidateReference(ref); err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/api/v2.0/projects/%s/repositories/%s/artifacts/%s?with_tag=true&with_label=true&with_scan_overview=true",
		url.PathEscape(project), EncodeRepository(repo), url.PathEscape(ref))
	status, _, body, err := c.do(ctx, http.MethodGet, path)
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

// DeleteArtifact deletes an artifact by digest or tag.
func (c *Client) DeleteArtifact(ctx context.Context, project, repo, ref string) error {
	if err := ValidateRepository(repo); err != nil {
		return err
	}
	if err := ValidateReference(ref); err != nil {
		return err
	}
	path := fmt.Sprintf("/api/v2.0/projects/%s/repositories/%s/artifacts/%s",
		url.PathEscape(project), EncodeRepository(repo), url.PathEscape(ref))
	status, _, _, err := c.do(ctx, http.MethodDelete, path)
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

// GetProjectQuota fetches storage quota and usage for a Harbor project.
func (c *Client) GetProjectQuota(ctx context.Context, project string) (*Quota, error) {
	status, _, body, err := c.do(ctx, http.MethodGet, "/api/v2.0/projects/"+url.PathEscape(project))
	if err != nil {
		return nil, err
	}
	if status == http.StatusNotFound {
		return nil, ErrNotFound
	}
	if status != http.StatusOK {
		return nil, &UpstreamError{Operation: "get project", Status: status}
	}
	var proj struct {
		ProjectID int64 `json:"project_id"`
	}
	if err := json.Unmarshal(body, &proj); err != nil {
		return nil, fmt.Errorf("decode harbor project: %w", err)
	}

	qPath := fmt.Sprintf("/api/v2.0/quotas?reference=project&reference_id=%d", proj.ProjectID)
	status, _, body, err = c.do(ctx, http.MethodGet, qPath)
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
	c.pubMu.Lock()
	if c.pubCached != nil && time.Since(c.pubCachedAt) < c.cfg.PublicCacheTTL {
		cached := c.pubCached
		c.pubMu.Unlock()
		return cached, nil
	}
	c.pubMu.Unlock()

	repos, _, err := c.ListRepositories(ctx, c.cfg.PublicProject, 1, 100, "")
	if err != nil {
		return nil, err
	}
	var items []PublicImage
	for _, repo := range repos {
		arts, _, aErr := c.ListArtifacts(ctx, c.cfg.PublicProject, repo.Name, 1, 50, "")
		if aErr != nil {
			if errors.Is(aErr, ErrNotFound) {
				continue
			}
			return nil, aErr
		}
		for i := range arts {
			items = append(items, artifactToPublicImage(&arts[i]))
		}
	}

	c.pubMu.Lock()
	c.pubCached = items
	c.pubCachedAt = time.Now()
	c.pubMu.Unlock()
	return items, nil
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
		if short, ok := strings.CutPrefix(lk, "image.scclabs.dev/"); ok {
			attrs[short] = strings.TrimSpace(v)
		}
	}
	pi.Category = attrs["category"]
	pi.Framework = attrs["framework"]
	pi.FrameworkVersion = attrs["frameworkversion"]
	pi.CUDA = attrs["cuda"]
	pi.Python = attrs["python"]
	pi.MinDriverVersion = attrs["mindriverversion"]
	pi.DisplayName = firstNonEmpty(attrs["displayname"], attrs["org.opencontainers.image.title"])
	pi.Description = firstNonEmpty(attrs["description"], attrs["org.opencontainers.image.description"])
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

func (c *Client) do(ctx context.Context, method, path string) (status int, hdr http.Header, body []byte, err error) {
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, http.NoBody)
	if err != nil {
		return 0, nil, nil, err
	}
	req.Header.Set("Accept", "application/json")
	if c.cfg.Username != "" {
		req.SetBasicAuth(c.cfg.Username, c.cfg.Password)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return resp.StatusCode, resp.Header, nil, err
	}
	return resp.StatusCode, resp.Header, data, nil
}
