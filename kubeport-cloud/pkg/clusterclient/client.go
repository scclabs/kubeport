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

// Package clusterclient connects kubeport-cloud to each managed cluster's
// stateless kp-apiserver over REST + 60s Ed25519 delegated JWTs.
package clusterclient

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/auth"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/order"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/store"
)

// APIError captures an upstream kp-apiserver non-2xx JSON response.
type APIError struct {
	Status    int    `json:"-"`
	Code      string `json:"code"`
	Message   string `json:"message"`
	Hint      string `json:"hint,omitempty"`
	Retryable bool   `json:"retryable,omitempty"`
}

func (e *APIError) Error() string {
	return fmt.Sprintf("cluster API (%d %s): %s", e.Status, e.Code, e.Message)
}

// MeteringRecord mirrors kp-apiserver's /v1/metering/records item.
type MeteringRecord struct {
	ID                 string            `json:"id"`
	Workspace          string            `json:"workspace"`
	Cluster            string            `json:"cluster"`
	WorkloadUID        string            `json:"workloadUid,omitempty"`
	WorkloadKind       string            `json:"workloadKind,omitempty"`
	WorkloadName       string            `json:"workloadName,omitempty"`
	InstanceType       string            `json:"instanceType,omitempty"`
	ResourcePool       string            `json:"resourcePool,omitempty"`
	ResourceType       string            `json:"resourceType,omitempty"`
	BillingMode        string            `json:"billingMode,omitempty"`
	QueueClass         string            `json:"queueClass,omitempty"`
	ActualProvisioning string            `json:"actualProvisioning,omitempty"`
	Metric             string            `json:"metric"`
	Quantity           string            `json:"quantity"`
	ExternalLabels     map[string]string `json:"externalLabels,omitempty"`
	WindowStart        time.Time         `json:"windowStart"`
	WindowEnd          *time.Time        `json:"windowEnd,omitempty"`
	CreatedAt          time.Time         `json:"createdAt,omitempty"`
}

// MeteringPage mirrors kp-apiserver's cursor-paginated /v1/metering/records response.
type MeteringPage struct {
	Items         []MeteringRecord `json:"items"`
	NextPageToken string           `json:"next_page_token,omitempty"`
	TotalSize     int              `json:"total_size"`
}

// InventoryAvailability mirrors one item in kp-apiserver's /v1/inventory response.
type InventoryAvailability struct {
	Pool              string `json:"pool"`
	Flavor            string `json:"flavor"`
	GPUs              int32  `json:"gpus"`
	GPUType           string `json:"gpuType"`
	FreeGPU           int32  `json:"freeGPU"`
	Startable         int32  `json:"startable"`
	AvailabilityKind  string `json:"availabilityKind,omitempty"`
	AvailabilityState string `json:"availabilityState,omitempty"`
	NextTransitionAt  string `json:"nextTransitionAt,omitempty"`
}

// InstanceTypeAvailability mirrors one item in kp-apiserver's /v1/inventory instanceTypes list.
type InstanceTypeAvailability struct {
	Cluster              string `json:"cluster,omitempty"`
	Flavor               string `json:"flavor"`
	HardwareFamily       string `json:"hardwareFamily"`
	GPUs                 int32  `json:"gpus,omitempty"`
	GPUType              string `json:"gpuType,omitempty"`
	RDMA                 bool   `json:"rdma,omitempty"`
	FreeGPU              int32  `json:"freeGPU"`
	ReclaimableSpotGPU   int32  `json:"reclaimableSpotGPU,omitempty"`
	PhysicalStartable    int32  `json:"physicalStartable"`
	ReclaimableStartable int32  `json:"reclaimableStartable,omitempty"`
	QuotaRemainingGPUs   *int32 `json:"quotaRemainingGPUs,omitempty"`
	QuotaCeilingGPUs     *int32 `json:"quotaCeilingGPUs,omitempty"`
	Startable            int32  `json:"startable"`
	State                string `json:"state"`
	Reason               string `json:"reason,omitempty"`
}

// InventoryResponse mirrors kp-apiserver's GET /v1/inventory response.
type InventoryResponse struct {
	Cluster       string                     `json:"cluster,omitempty"`
	Synced        bool                       `json:"synced"`
	Error         string                     `json:"error,omitempty"`
	Availability  []InventoryAvailability    `json:"availability"`
	InstanceTypes []InstanceTypeAvailability `json:"instanceTypes,omitempty"`
}

// Client talks to single-cluster kp-apiserver endpoints with delegated JWTs.
type Client struct {
	signer  *auth.Signer
	timeout time.Duration

	mu      sync.Mutex
	clients map[string]*http.Client
}

// New builds a Client that delegates identities using signer.
func New(signer *auth.Signer) *Client {
	return &Client{
		signer:  signer,
		timeout: 30 * time.Second,
		clients: map[string]*http.Client{},
	}
}

func (c *Client) httpClientFor(cluster *store.ClusterRecord) (*http.Client, error) {
	caPEM := ""
	if cluster != nil {
		caPEM = strings.TrimSpace(cluster.CAPEM)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if cl, ok := c.clients[caPEM]; ok {
		return cl, nil
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if caPEM != "" {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM([]byte(caPEM)) {
			return nil, fmt.Errorf("invalid CA PEM for cluster %q", cluster.Name)
		}
		tr.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	}
	cl := &http.Client{Transport: tr, Timeout: c.timeout}
	c.clients[caPEM] = cl
	return cl, nil
}

// AdminPrincipal returns a short-lived cloud system principal for background
// reconciliation against clusters.
func AdminPrincipal() *auth.Principal {
	return &auth.Principal{
		Username:      "system:kubeport-cloud",
		Role:          "platform_admin",
		Groups:        []string{auth.GroupPlatformAdmins},
		PlatformAdmin: true,
	}
}

func (c *Client) authHeader(p *auth.Principal) (string, error) {
	if c.signer == nil {
		return "", nil
	}
	if p == nil {
		p = AdminPrincipal()
	}
	tok, err := c.signer.MintDelegatedToken(p, 60*time.Second)
	if err != nil {
		return "", err
	}
	return "Bearer " + tok, nil
}

// DoJSON issues a REST request to cluster's kp-apiserver with JWT delegation and optional Idempotency-Key.
func (c *Client) DoJSON(ctx context.Context, cluster *store.ClusterRecord, p *auth.Principal, method, path string, body any, idemKey string, out any) (int, error) {
	if cluster == nil || strings.TrimSpace(cluster.APIURL) == "" {
		return 0, fmt.Errorf("cluster API URL is required")
	}
	base := strings.TrimRight(cluster.APIURL, "/")
	var reqBody io.Reader = http.NoBody
	var contentType string
	if body != nil {
		switch v := body.(type) {
		case []byte:
			reqBody = bytes.NewReader(v)
			contentType = "application/json"
		case string:
			reqBody = strings.NewReader(v)
			contentType = "application/json"
		default:
			raw, err := json.Marshal(body)
			if err != nil {
				return 0, err
			}
			reqBody = bytes.NewReader(raw)
			contentType = "application/json"
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, reqBody)
	if err != nil {
		return 0, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if idemKey != "" {
		req.Header.Set("Idempotency-Key", idemKey)
	}
	if hdr, err := c.authHeader(p); err != nil {
		return 0, err
	} else if hdr != "" {
		req.Header.Set("Authorization", hdr)
	}
	cl, err := c.httpClientFor(cluster)
	if err != nil {
		return 0, err
	}
	resp, err := cl.Do(req)
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return resp.StatusCode, err
	}
	if resp.StatusCode >= 400 {
		ae := &APIError{Status: resp.StatusCode, Code: http.StatusText(resp.StatusCode), Message: strings.TrimSpace(string(raw))}
		_ = json.Unmarshal(raw, ae)
		if ae.Status == 0 {
			ae.Status = resp.StatusCode
		}
		if resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests {
			ae.Retryable = true
		}
		return resp.StatusCode, ae
	}
	if out != nil && len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return resp.StatusCode, fmt.Errorf("decode %s %s: %w", method, path, err)
		}
	}
	return resp.StatusCode, nil
}

// Forward forwards a caller's raw HTTP request onto cluster's kp-apiserver,
// stripping caller credentials and injecting a 60s delegated Ed25519 JWT.
func (c *Client) Forward(ctx context.Context, cluster *store.ClusterRecord, p *auth.Principal, in *http.Request) (*http.Response, error) {
	if cluster == nil || strings.TrimSpace(cluster.APIURL) == "" {
		return nil, fmt.Errorf("cluster API URL is required")
	}
	base, err := url.Parse(strings.TrimRight(cluster.APIURL, "/"))
	if err != nil {
		return nil, err
	}
	targetURL := *in.URL
	targetURL.Scheme = base.Scheme
	targetURL.Host = base.Host
	if base.Path != "" && base.Path != "/" {
		targetURL.Path = strings.TrimRight(base.Path, "/") + targetURL.Path
	}
	req, err := http.NewRequestWithContext(ctx, in.Method, targetURL.String(), in.Body)
	if err != nil {
		return nil, err
	}
	for k, vals := range in.Header {
		if strings.EqualFold(k, "Authorization") || strings.EqualFold(k, "Cookie") || strings.EqualFold(k, "Host") {
			continue
		}
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}
	if hdr, err := c.authHeader(p); err != nil {
		return nil, err
	} else if hdr != "" {
		req.Header.Set("Authorization", hdr)
	}
	cl, err := c.httpClientFor(cluster)
	if err != nil {
		return nil, err
	}
	return cl.Do(req)
}

func (c *Client) GetOverview(ctx context.Context, cluster *store.ClusterRecord, p *auth.Principal) (map[string]any, error) {
	var out map[string]any
	_, err := c.DoJSON(ctx, cluster, p, http.MethodGet, "/v1/overview", nil, "", &out)
	return out, err
}

// GetWorkspaceOverview reads /v1/workspaces/{workspace}/overview from a single cluster.
func (c *Client) GetWorkspaceOverview(ctx context.Context, cluster *store.ClusterRecord, p *auth.Principal, workspace string) (map[string]any, error) {
	var out map[string]any
	_, err := c.DoJSON(ctx, cluster, p, http.MethodGet, "/v1/workspaces/"+url.PathEscape(workspace)+"/overview", nil, "", &out)
	return out, err
}

// GetInventory reads per-flavor startable capacity from cluster's /v1/inventory,
// optionally filtered to a single ResourcePool.
func (c *Client) GetInventory(ctx context.Context, cluster *store.ClusterRecord, p *auth.Principal, resourcePool ...string) ([]InventoryAvailability, error) {
	pool := ""
	if len(resourcePool) > 0 {
		pool = strings.TrimSpace(resourcePool[0])
	}
	resp, err := c.GetInventoryView(ctx, cluster, p, "", pool)
	return resp.Availability, err
}

// GetInventoryView reads the full /v1/inventory payload from cluster, optionally
// filtered by workspace quota headroom and/or resourcePool.
func (c *Client) GetInventoryView(ctx context.Context, cluster *store.ClusterRecord, p *auth.Principal, workspace, resourcePool string) (InventoryResponse, error) {
	path := "/v1/inventory"
	params := url.Values{}
	if pool := strings.TrimSpace(resourcePool); pool != "" {
		params.Set("resourcePool", pool)
	}
	if ws := strings.TrimSpace(workspace); ws != "" {
		params.Set("workspace", ws)
	}
	if encoded := params.Encode(); encoded != "" {
		path += "?" + encoded
	}
	var resp InventoryResponse
	_, err := c.DoJSON(ctx, cluster, p, http.MethodGet, path, nil, "", &resp)
	return resp, err
}

func (c *Client) GetInstanceType(ctx context.Context, cluster *store.ClusterRecord, p *auth.Principal, name string) (*workspacev1alpha1.InstanceType, error) {
	var out workspacev1alpha1.InstanceType
	_, err := c.DoJSON(ctx, cluster, p, http.MethodGet, "/v1/instancetypes/"+url.PathEscape(name), nil, "", &out)
	return &out, err
}

func (c *Client) ListInstanceTypes(ctx context.Context, cluster *store.ClusterRecord, p *auth.Principal) ([]workspacev1alpha1.InstanceType, error) {
	var resp struct {
		Items []workspacev1alpha1.InstanceType `json:"items"`
	}
	_, err := c.DoJSON(ctx, cluster, p, http.MethodGet, "/v1/instancetypes", nil, "", &resp)
	return resp.Items, err
}

func (c *Client) ListResourcePools(ctx context.Context, cluster *store.ClusterRecord, p *auth.Principal) ([]workspacev1alpha1.ResourcePool, error) {
	var resp struct {
		Items []workspacev1alpha1.ResourcePool `json:"items"`
	}
	_, err := c.DoJSON(ctx, cluster, p, http.MethodGet, "/v1/resourcepools", nil, "", &resp)
	return resp.Items, err
}

// ListCollectionRaw fetches full unstructured manifests of kind from cluster via
// /v1/{kind}?view=full, optionally scoped to workspace and extra query parameters.
func (c *Client) ListCollectionRaw(ctx context.Context, cluster *store.ClusterRecord, p *auth.Principal, kind, workspace string, extraQuery url.Values) ([]map[string]any, error) {
	q := url.Values{}
	q.Set("view", "full")
	if ws := strings.TrimSpace(workspace); ws != "" {
		q.Set("workspace", ws)
	}
	for k, vals := range extraQuery {
		if k == "view" || k == "workspace" {
			continue
		}
		for _, v := range vals {
			if strings.TrimSpace(v) != "" {
				q.Add(k, v)
			}
		}
	}
	var resp struct {
		Items []map[string]any `json:"items"`
	}
	path := "/v1/" + url.PathEscape(kind) + "?" + q.Encode()
	_, err := c.DoJSON(ctx, cluster, p, http.MethodGet, path, nil, "", &resp)
	return resp.Items, err
}

// ListResourcePoolsRaw fetches full unstructured ResourcePool manifests from cluster
// via /v1/resourcepools?view=full, preserving all spec and status fields for UI rendering.
func (c *Client) ListResourcePoolsRaw(ctx context.Context, cluster *store.ClusterRecord, p *auth.Principal) ([]map[string]any, error) {
	return c.ListCollectionRaw(ctx, cluster, p, "resourcepools", "", nil)
}

// AnnotationCloudOrders stores serialized active commercial order GPU quota
// grants on a Workspace so repeated provisioning or cancellations stay idempotent.
const AnnotationCloudOrders = "kubeport.scclabs.dev/cloud-orders"

// CloudOrderGrant records the guaranteed GPU reservation granted by one cloud order.
type CloudOrderGrant struct {
	GPUModel     string `json:"gpuModel"`
	RDMA         bool   `json:"rdma,omitempty"`
	GPUs         int32  `json:"gpus"`
	InstanceType string `json:"instanceType,omitempty"`
	NodeCount    int32  `json:"nodeCount,omitempty"`
}

// ParseCloudOrderGrants decodes AnnotationCloudOrders from ws if present.
func ParseCloudOrderGrants(ws *workspacev1alpha1.Workspace) map[string]CloudOrderGrant {
	grants := map[string]CloudOrderGrant{}
	if ws == nil || len(ws.Annotations) == 0 {
		return grants
	}
	raw := strings.TrimSpace(ws.Annotations[AnnotationCloudOrders])
	if raw == "" {
		return grants
	}
	_ = json.Unmarshal([]byte(raw), &grants)
	return grants
}

func normalizeOrderGPUModel(gpuType, flavorName string) string {
	raw := strings.TrimSpace(gpuType)
	if raw == "" {
		raw = strings.TrimSpace(flavorName)
	}
	s := strings.ToLower(raw)
	for _, prefix := range []string{"nvidia-", "amd-", "ascend-", "gpu-"} {
		s = strings.TrimPrefix(s, prefix)
	}
	s = strings.TrimSuffix(s, "-8x")
	s = strings.TrimSuffix(s, "-4x")
	s = strings.TrimSuffix(s, "-2x")
	s = strings.TrimSuffix(s, "-1x")
	return strings.Trim(s, "-")
}

// poolIsSellable reports whether nodes in rp represent sellable on-demand capacity.
// Spot, IaaS-spot, SharedDevBox, and Tidal pools are excluded.
func poolIsSellable(rp *workspacev1alpha1.ResourcePool) bool {
	if rp == nil {
		return false
	}
	if prov := strings.TrimSpace(rp.Spec.Provisioning); prov != "" && prov != wellknown.ProvisioningOnDemand {
		return false
	}
	if rp.Spec.Availability != nil && rp.Spec.Availability.Kind == workspacev1alpha1.ResourcePoolAvailabilityTidal {
		return false
	}
	return true
}

// CountSellableNodes estimates whole-node idle capacity on cluster for flavorName
// by inspecting sellable on-demand pools and live /v1/inventory startable counts.
func (c *Client) CountSellableNodes(ctx context.Context, cluster *store.ClusterRecord, p *auth.Principal, flavorName string) (int32, error) {
	pools, err := c.ListResourcePools(ctx, cluster, p)
	if err != nil {
		return 0, err
	}
	publicPool := map[string]bool{}
	for i := range pools {
		rp := &pools[i]
		if poolIsSellable(rp) {
			publicPool[rp.Name] = true
		}
	}
	avail, err := c.GetInventory(ctx, cluster, p)
	if err != nil {
		return 0, err
	}
	var total int32
	for _, a := range avail {
		if a.Flavor == flavorName && publicPool[a.Pool] && a.Startable > 0 {
			total += a.Startable
		}
	}
	return total, nil
}

// GetWorkspace fetches one Workspace resource from cluster as admin.
func (c *Client) GetWorkspace(ctx context.Context, cluster *store.ClusterRecord, name string) (*workspacev1alpha1.Workspace, int, error) {
	var out workspacev1alpha1.Workspace
	st, err := c.DoJSON(ctx, cluster, AdminPrincipal(), http.MethodGet, "/v1/workspaces/"+url.PathEscape(name), nil, "", &out)
	if err != nil {
		return nil, st, err
	}
	return &out, st, nil
}

// EnsureOrderWorkspaceQuota idempotently grants ord's guaranteed GPU reservation
// in Workspace.spec.computeQuotas and tracks the order in AnnotationCloudOrders.
func (c *Client) EnsureOrderWorkspaceQuota(ctx context.Context, cluster *store.ClusterRecord, ord *order.Record, idemKey string) error {
	it, err := c.GetInstanceType(ctx, cluster, AdminPrincipal(), ord.InstanceType)
	if err != nil {
		return err
	}
	if it.Spec.GPU == nil || *it.Spec.GPU <= 0 {
		return &APIError{
			Status:  http.StatusBadRequest,
			Code:    "INVALID_ARGUMENT",
			Message: fmt.Sprintf("instance type %s has no GPUs for compute quota reservation", ord.InstanceType),
		}
	}
	gpuModel := normalizeOrderGPUModel(it.Spec.GPUType, it.Name)
	rdma := it.Spec.RDMA
	grantGPUs := (*it.Spec.GPU) * ord.NodeCount

	ws, _, err := c.GetWorkspace(ctx, cluster, ord.Workspace)
	if err != nil {
		return err
	}
	grants := ParseCloudOrderGrants(ws)
	prev := grants[ord.ID]
	delta := grantGPUs - prev.GPUs
	grants[ord.ID] = CloudOrderGrant{
		GPUModel:     gpuModel,
		RDMA:         rdma,
		GPUs:         grantGPUs,
		InstanceType: ord.InstanceType,
		NodeCount:    ord.NodeCount,
	}

	quotas := append([]workspacev1alpha1.WorkspaceComputeQuota(nil), ws.Spec.ComputeQuotas...)
	if prev.GPUs > 0 && (!strings.EqualFold(prev.GPUModel, gpuModel) || prev.RDMA != rdma) {
		quotas = adjustComputeQuota(quotas, prev.GPUModel, prev.RDMA, -prev.GPUs)
		quotas = adjustComputeQuota(quotas, gpuModel, rdma, grantGPUs)
	} else {
		quotas = adjustComputeQuota(quotas, gpuModel, rdma, delta)
	}

	grantsJSON, err := json.Marshal(grants)
	if err != nil {
		return err
	}
	patch := map[string]any{
		"metadata": map[string]any{
			"annotations": map[string]any{
				AnnotationCloudOrders: string(grantsJSON),
			},
		},
		"spec": map[string]any{
			"computeQuotas": quotas,
		},
	}
	_, err = c.DoJSON(ctx, cluster, AdminPrincipal(), http.MethodPatch, "/v1/workspaces/"+url.PathEscape(ord.Workspace), patch, idemKey, nil)
	return err
}

// ReleaseOrderWorkspaceQuota idempotently removes orderID's GPU grant from
// Workspace.spec.computeQuotas and AnnotationCloudOrders.
func (c *Client) ReleaseOrderWorkspaceQuota(ctx context.Context, cluster *store.ClusterRecord, workspace, orderID, idemKey string) error {
	ws, st, err := c.GetWorkspace(ctx, cluster, workspace)
	if err != nil {
		if st == http.StatusNotFound {
			return nil
		}
		return err
	}
	grants := ParseCloudOrderGrants(ws)
	grant, ok := grants[orderID]
	if !ok {
		return nil
	}
	delete(grants, orderID)

	quotas := adjustComputeQuota(append([]workspacev1alpha1.WorkspaceComputeQuota(nil), ws.Spec.ComputeQuotas...), grant.GPUModel, grant.RDMA, -grant.GPUs)

	var annoVal any
	if len(grants) > 0 {
		raw, err := json.Marshal(grants)
		if err != nil {
			return err
		}
		annoVal = string(raw)
	}
	patch := map[string]any{
		"metadata": map[string]any{
			"annotations": map[string]any{
				AnnotationCloudOrders: annoVal,
			},
		},
		"spec": map[string]any{
			"computeQuotas": quotas,
		},
	}
	_, err = c.DoJSON(ctx, cluster, AdminPrincipal(), http.MethodPatch, "/v1/workspaces/"+url.PathEscape(workspace), patch, idemKey, nil)
	return err
}

func adjustComputeQuota(quotas []workspacev1alpha1.WorkspaceComputeQuota, gpuModel string, rdma bool, delta int32) []workspacev1alpha1.WorkspaceComputeQuota {
	for i := range quotas {
		q := &quotas[i]
		if strings.EqualFold(q.GPUModel, gpuModel) && q.RDMA == rdma {
			q.GuaranteedGPUs += delta
			if q.GuaranteedGPUs < 0 {
				q.GuaranteedGPUs = 0
			}
			if q.GuaranteedGPUs == 0 && q.BorrowLimitGPUs == nil && q.LendingLimitGPUs == nil {
				return append(quotas[:i], quotas[i+1:]...)
			}
			return quotas
		}
	}
	if delta > 0 {
		quotas = append(quotas, workspacev1alpha1.WorkspaceComputeQuota{
			GPUModel:       gpuModel,
			RDMA:           rdma,
			GuaranteedGPUs: delta,
		})
	}
	return quotas
}

func (c *Client) GetResourcePool(ctx context.Context, cluster *store.ClusterRecord, name string) (*workspacev1alpha1.ResourcePool, int, error) {
	var out workspacev1alpha1.ResourcePool
	st, err := c.DoJSON(ctx, cluster, AdminPrincipal(), http.MethodGet, "/v1/resourcepools/"+url.PathEscape(name), nil, "", &out)
	if err != nil {
		return nil, st, err
	}
	return &out, st, nil
}

func (c *Client) DeleteResourcePool(ctx context.Context, cluster *store.ClusterRecord, name, idemKey string) (int, error) {
	return c.DoJSON(ctx, cluster, AdminPrincipal(), http.MethodDelete, "/v1/resourcepools/"+url.PathEscape(name), nil, idemKey, nil)
}

func (c *Client) SuspendWorkspace(ctx context.Context, cluster *store.ClusterRecord, workspace string, suspend bool, idemKey string) error {
	action := ":suspend"
	if !suspend {
		action = ":unsuspend"
	}
	_, err := c.DoJSON(ctx, cluster, AdminPrincipal(), http.MethodPost, "/v1/workspaces/"+url.PathEscape(workspace)+action, map[string]any{}, idemKey, nil)
	return err
}

func (c *Client) FetchMeteringRecords(ctx context.Context, cluster *store.ClusterRecord, pageToken string, pageSize int) (MeteringPage, error) {
	if pageSize <= 0 {
		pageSize = 200
	}
	q := url.Values{}
	q.Set("page_size", strconv.Itoa(pageSize))
	if pageToken != "" {
		q.Set("page_token", pageToken)
	}
	var out MeteringPage
	_, err := c.DoJSON(ctx, cluster, AdminPrincipal(), http.MethodGet, "/v1/metering/records?"+q.Encode(), nil, "", &out)
	return out, err
}

// WorkspaceFlavorCapacity mirrors kp-apiserver's /v1/workspaces/{workspace}/capacity item.
type WorkspaceFlavorCapacity struct {
	Flavor                string `json:"flavor"`
	GPUModel              string `json:"gpuModel"`
	RDMA                  bool   `json:"rdma,omitempty"`
	GuaranteedGPUs        int32  `json:"guaranteedGPUs"`
	AllocatedGPUs         int32  `json:"allocatedGPUs,omitempty"`
	RemainingGPUs         *int32 `json:"remainingGPUs,omitempty"`
	BorrowLimitGPUs       *int32 `json:"borrowLimitGPUs,omitempty"`
	LendingLimitGPUs      *int32 `json:"lendingLimitGPUs,omitempty"`
	CohortElasticGPUs     int32  `json:"cohortElasticGPUs"`
	TidalSchedulableGPUs  int32  `json:"tidalSchedulableGPUs"`
	IaaSSpotCapGPUs       int32  `json:"iaasSpotCapGPUs"`
	SellableGuaranteeGPUs int32  `json:"sellableGuaranteeGPUs"`
	DegradedShortfallGPUs int32  `json:"degradedShortfallGPUs,omitempty"`
	SpotBorrowLimitGPUs   *int32 `json:"spotBorrowLimitGPUs,omitempty"`
}

// WorkspaceCapacity mirrors kp-apiserver's GET /v1/workspaces/{workspace}/capacity response.
type WorkspaceCapacity struct {
	Cluster       string                     `json:"cluster"`
	Workspace     string                     `json:"workspace"`
	Cohort        string                     `json:"cohort"`
	CohortPhase   string                     `json:"cohortPhase,omitempty"`
	Synced        bool                       `json:"synced"`
	Flavors       []WorkspaceFlavorCapacity  `json:"flavors"`
	InstanceTypes []InstanceTypeAvailability `json:"instanceTypes,omitempty"`
}

// GetWorkspaceCapacity fetches joined logical quota and cohort headroom for workspace.
func (c *Client) GetWorkspaceCapacity(ctx context.Context, cluster *store.ClusterRecord, p *auth.Principal, workspace string) (WorkspaceCapacity, error) {
	if p == nil {
		p = AdminPrincipal()
	}
	var out WorkspaceCapacity
	_, err := c.DoJSON(ctx, cluster, p, http.MethodGet, "/v1/workspaces/"+url.PathEscape(workspace)+"/capacity", nil, "", &out)
	return out, err
}

// PatchWorkspaceComputeQuotas applies updated Workspace.spec.computeQuotas via
// kp-apiserver's PATCH /v1/workspaces/{workspace} endpoint.
func (c *Client) PatchWorkspaceComputeQuotas(ctx context.Context, cluster *store.ClusterRecord, workspace string, quotas []workspacev1alpha1.WorkspaceComputeQuota, idemKey string) error {
	patch := map[string]any{
		"spec": map[string]any{
			"computeQuotas": quotas,
		},
	}
	_, err := c.DoJSON(ctx, cluster, AdminPrincipal(), http.MethodPatch, "/v1/workspaces/"+url.PathEscape(workspace), patch, idemKey, nil)
	return err
}
