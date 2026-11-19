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

package hub

// The agent-facing ConnectRPC surface.
//
// REST stays the contract kpctl and the console use; this is a second wire
// format over the same handlers. The rule that keeps it honest is that no
// method here computes anything: each one authenticates, resolves the same
// scope REST resolves, then calls the projection in queries.go that the REST
// handler also calls. A new query belongs in queries.go, never in an RPC
// method, or the two protocols begin answering the same question differently.
//
// Authentication is deliberately not implemented here. The whole subtree is
// wrapped in rpcAuth, which calls the exact h.authenticate every REST handler
// calls; an RPC method that ran without a principal is a bug, so each one
// re-checks the context and fails closed.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"connectrpc.com/connect"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/dynamic"
	"sigs.k8s.io/controller-runtime/pkg/client"

	clusterv1alpha1 "github.com/scclabs/kubeport/apis/cluster/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/hub/api"
	kubeportv1 "github.com/scclabs/kubeport/hub/api/gen/kubeport/v1"
	"github.com/scclabs/kubeport/hub/api/gen/kubeport/v1/kubeportv1connect"
	"github.com/scclabs/kubeport/pkg/identity"
	"github.com/scclabs/kubeport/pkg/kinds"
)

// rpcPrefix is where the Connect surface lives.
//
// It sits under /api/v1 so one ingress rule, one auth proxy and one audit log
// cover both protocols, and beside (not inside) the kind routes so a resource
// named "rpc" could not shadow it.
const rpcPrefix = "/api/v1/rpc"

// rpcMetaCode carries the hub's stable error code on a Connect error.
//
// Connect's status codes are coarser than the hub's vocabulary — both
// CLUSTER_REQUIRED and NO_CLUSTER are failed-precondition-ish — and kpctl and
// agents branch on the stable code, so it travels in metadata as well as in
// the mapped Connect code.
const (
	// The keys are lowercase and hyphenated because Connect requires it; a
	// prefix in the hub's own header namespace keeps them from colliding with
	// a proxy's metadata.
	rpcMetaCode = "x-kubeport-error-code"
	rpcMetaHint = "x-kubeport-error-hint"
)

// rpcHandler builds the Connect mux, authenticated by the same path as REST.
func (h *Hub) rpcHandler() http.Handler {
	mux := http.NewServeMux()

	path, handler := kubeportv1connect.NewClusterServiceHandler(&clusterRPC{h: h})
	mux.Handle(path, handler)
	path, handler = kubeportv1connect.NewWorkspaceServiceHandler(&workspaceRPC{h: h})
	mux.Handle(path, handler)
	path, handler = kubeportv1connect.NewKindServiceHandler(&kindRPC{h: h})
	mux.Handle(path, handler)
	path, handler = kubeportv1connect.NewMeteringServiceHandler(&meteringRPC{h: h})
	mux.Handle(path, handler)

	return http.StripPrefix(rpcPrefix, h.rpcAuth(mux))
}

// principalKey is the context key rpcAuth stores the authenticated caller
// under.
type principalKey struct{}

// rpcAuth authenticates the caller before any RPC method runs.
//
// It calls h.authenticate, the same function every REST handler calls, and it
// fails closed: an error writes a Connect UNAUTHENTICATED response and never
// reaches the service. This is the security boundary — a Connect endpoint that
// accepted an anonymous request would expose the whole fleet through a second
// door.
func (h *Hub) rpcAuth(next http.Handler) http.Handler {
	errWriter := connect.NewErrorWriter()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, err := h.authenticate(r)
		if err != nil {
			_ = errWriter.Write(w, r, connect.NewError(connect.CodeUnauthenticated,
				errors.New("authentication required: "+err.Error())))
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), principalKey{}, p)))
	})
}

// principalFrom is the defence in depth behind rpcAuth: a method that somehow
// ran without a principal fails closed rather than treating the call as an
// anonymous one.
func principalFrom(ctx context.Context) (*identity.Principal, error) {
	p, ok := ctx.Value(principalKey{}).(*identity.Principal)
	if !ok || p == nil {
		return nil, connect.NewError(connect.CodeUnauthenticated, errors.New("authentication required"))
	}
	return p, nil
}

// rpcError maps the hub's error vocabulary onto Connect codes while keeping
// the stable hub code and hint in metadata.
func rpcError(err error) error {
	if err == nil {
		return nil
	}
	var already *connect.Error
	if errors.As(err, &already) {
		return err
	}
	var ae *api.Error
	if !errors.As(err, &ae) {
		return connect.NewError(connect.CodeUnknown, err)
	}
	out := connect.NewError(connectCode(ae.Code), errors.New(ae.Message))
	out.Meta().Set(rpcMetaCode, ae.Code)
	if ae.Hint != "" {
		out.Meta().Set(rpcMetaHint, ae.Hint)
	}
	return out
}

// connectCode translates a hub error code to the Connect code a generic
// client understands. The hub code itself is preserved in metadata, so this
// mapping is a courtesy for interoperating tooling, not the contract.
func connectCode(code string) connect.Code {
	switch code {
	case api.CodeUnauthenticated:
		return connect.CodeUnauthenticated
	case api.CodeForbidden:
		return connect.CodePermissionDenied
	case api.CodeNotFound:
		return connect.CodeNotFound
	case api.CodeAlreadyExists:
		return connect.CodeAlreadyExists
	case api.CodeConflict:
		return connect.CodeAborted
	case api.CodeBadRequest, api.CodeInvalid:
		return connect.CodeInvalidArgument
	case api.CodeClusterRequired:
		return connect.CodeFailedPrecondition
	case api.CodeNoCluster, api.CodeClusterError:
		return connect.CodeUnavailable
	case api.CodeClusterBusy:
		return connect.CodeResourceExhausted
	case api.CodeMethodNotAllowed:
		return connect.CodeUnimplemented
	default:
		return connect.CodeUnknown
	}
}

// clusterRPC implements ClusterService.
type clusterRPC struct{ h *Hub }

func (s *clusterRPC) List(ctx context.Context, _ *connect.Request[kubeportv1.ListClustersRequest]) (*connect.Response[kubeportv1.ListClustersResponse], error) {
	p, err := principalFrom(ctx)
	if err != nil {
		return nil, err
	}
	items, err := s.h.authorizedClusters(ctx, p)
	if err != nil {
		return nil, rpcError(err)
	}
	out := make([]*kubeportv1.Cluster, 0, len(items))
	for i := range items {
		out = append(out, clusterMessage(&items[i]))
	}
	return connect.NewResponse(&kubeportv1.ListClustersResponse{Items: out, Total: int32(len(out))}), nil
}

func (s *clusterRPC) Get(ctx context.Context, req *connect.Request[kubeportv1.GetClusterRequest]) (*connect.Response[kubeportv1.GetClusterResponse], error) {
	p, err := principalFrom(ctx)
	if err != nil {
		return nil, err
	}
	name := req.Msg.GetName()
	if err := p.Authorize(name, ""); err != nil {
		return nil, rpcError(api.Forbidden(err.Error(), "this API key is scoped to other clusters"))
	}
	var mc clusterv1alpha1.ManagedCluster
	if err := s.h.client.Get(ctx, client.ObjectKey{Name: name}, &mc); err != nil {
		return nil, rpcError(FromAPI(err))
	}
	item := s.h.toListItem(&mc)
	return connect.NewResponse(&kubeportv1.GetClusterResponse{Cluster: clusterMessage(&item)}), nil
}

func (s *clusterRPC) Inventory(ctx context.Context, req *connect.Request[kubeportv1.InventoryRequest]) (*connect.Response[kubeportv1.InventoryResponse], error) {
	p, err := principalFrom(ctx)
	if err != nil {
		return nil, err
	}
	if name := req.Msg.GetCluster(); name != "" {
		if err := p.Authorize(name, ""); err != nil {
			return nil, rpcError(api.Forbidden(err.Error(), "this API key is scoped to other clusters"))
		}
		// Same existence check as GET /api/v1/clusters/{cluster}/inventory:
		// a cluster the hub has never heard of is NOT_FOUND, while a known
		// but cold one is a synced=false answer.
		var mc clusterv1alpha1.ManagedCluster
		if err := s.h.client.Get(ctx, client.ObjectKey{Name: name}, &mc); err != nil {
			return nil, rpcError(FromAPI(err))
		}
		return connect.NewResponse(&kubeportv1.InventoryResponse{
			Clusters: []*kubeportv1.ClusterInventory{inventoryMessage(s.h.inventoryFor(ctx, name))},
		}), nil
	}
	views := s.h.fleetInventoryFor(p)
	out := make([]*kubeportv1.ClusterInventory, 0, len(views))
	for _, v := range views {
		out = append(out, inventoryMessage(v))
	}
	return connect.NewResponse(&kubeportv1.InventoryResponse{Clusters: out}), nil
}

// workspaceRPC implements WorkspaceService.
type workspaceRPC struct{ h *Hub }

func (s *workspaceRPC) Overview(ctx context.Context, req *connect.Request[kubeportv1.WorkspaceOverviewRequest]) (*connect.Response[kubeportv1.WorkspaceOverviewResponse], error) {
	p, err := principalFrom(ctx)
	if err != nil {
		return nil, err
	}
	summary, err := s.h.workspaceSummaryOf(ctx, p, req.Msg.GetWorkspace())
	if err != nil {
		return nil, rpcError(err)
	}
	clusters := make([]*kubeportv1.ClusterObjects, 0, len(summary.Clusters))
	for _, view := range summary.Clusters {
		objects := make(map[string]int32, len(view.Objects))
		for plural, count := range view.Objects {
			if n, ok := count.(int); ok {
				objects[plural] = int32(n)
			}
		}
		clusters = append(clusters, &kubeportv1.ClusterObjects{
			Cluster: view.Cluster,
			Ready:   view.Ready,
			Objects: objects,
			Error:   view.Error,
		})
	}
	return connect.NewResponse(&kubeportv1.WorkspaceOverviewResponse{
		Workspace: summary.Workspace,
		Namespace: summary.Namespace,
		Clusters:  clusters,
	}), nil
}

func (s *workspaceRPC) Quota(ctx context.Context, req *connect.Request[kubeportv1.WorkspaceQuotaRequest]) (*connect.Response[kubeportv1.WorkspaceQuotaResponse], error) {
	p, err := principalFrom(ctx)
	if err != nil {
		return nil, err
	}
	ws := resolveWorkspace(p, req.Msg.GetWorkspace())
	out, err := s.h.usage(ctx, p, ws, req.Msg.GetFrom(), req.Msg.GetTo())
	if err != nil {
		return nil, rpcError(err)
	}
	return connect.NewResponse(&kubeportv1.WorkspaceQuotaResponse{
		Workspace: out.Workspace,
		From:      out.From,
		To:        out.To,
		Consumed:  metricMessages(out.Totals),
		Clusters:  clusterUsageMessages(out.Clusters),
		Errors:    out.Errors,
	}), nil
}

// kindRPC implements KindService.
type kindRPC struct{ h *Hub }

func (s *kindRPC) List(ctx context.Context, _ *connect.Request[kubeportv1.ListKindsRequest]) (*connect.Response[kubeportv1.ListKindsResponse], error) {
	if _, err := principalFrom(ctx); err != nil {
		return nil, err
	}
	items := kindItems()
	out := make([]*kubeportv1.KindInfo, 0, len(items))
	for i := range items {
		out = append(out, &kubeportv1.KindInfo{
			Name:          items[i].Name,
			Kind:          items[i].Kind,
			Group:         items[i].Group,
			Version:       items[i].Version,
			Plural:        items[i].Plural,
			Namespaced:    items[i].Namespaced,
			ClusterScoped: items[i].ClusterScoped,
			ApiResource:   items[i].APIResource,
			Aliases:       items[i].Aliases,
		})
	}
	return connect.NewResponse(&kubeportv1.ListKindsResponse{Items: out, Total: int32(len(out))}), nil
}

func (s *kindRPC) Get(ctx context.Context, req *connect.Request[kubeportv1.GetResourceRequest]) (*connect.Response[kubeportv1.GetResourceResponse], error) {
	p, err := principalFrom(ctx)
	if err != nil {
		return nil, err
	}
	found, err := kinds.LookupKind(req.Msg.GetKind())
	if err != nil {
		return nil, rpcError(api.BadRequest(err.Error(), "KindService.List lists every addressable kind"))
	}
	c, err := s.h.resolveScope(ctx, p, req.Msg.GetCluster(), req.Msg.GetWorkspace())
	if err != nil {
		return nil, rpcError(err)
	}
	sc, err := s.h.scope(ctx, c.principal, c.cluster, c.workspace)
	if err != nil {
		return nil, rpcError(FromAPI(err))
	}
	res := sc.dyn.Resource(kinds.GVR(&found))
	var target dynamic.ResourceInterface = res
	if ns := namespaceForScope(&found, c); ns != "" {
		target = res.Namespace(ns)
	}
	obj, err := target.Get(ctx, req.Msg.GetName(), metav1.GetOptions{})
	if err != nil {
		return nil, rpcError(FromAPI(err))
	}
	raw, err := json.Marshal(obj.Object)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	return connect.NewResponse(&kubeportv1.GetResourceResponse{Resource: &kubeportv1.Resource{
		ApiVersion: obj.GetAPIVersion(),
		Kind:       obj.GetKind(),
		Name:       obj.GetName(),
		Namespace:  obj.GetNamespace(),
		Json:       raw,
	}}), nil
}

// meteringRPC implements MeteringService.
type meteringRPC struct{ h *Hub }

func (s *meteringRPC) Usage(ctx context.Context, req *connect.Request[kubeportv1.UsageRequest]) (*connect.Response[kubeportv1.UsageResponse], error) {
	p, err := principalFrom(ctx)
	if err != nil {
		return nil, err
	}
	ws := resolveWorkspace(p, req.Msg.GetWorkspace())
	out, err := s.h.usage(ctx, p, ws, req.Msg.GetFrom(), req.Msg.GetTo())
	if err != nil {
		return nil, rpcError(err)
	}
	return connect.NewResponse(&kubeportv1.UsageResponse{
		Workspace: out.Workspace,
		From:      out.From,
		To:        out.To,
		Totals:    metricMessages(out.Totals),
		Clusters:  clusterUsageMessages(out.Clusters),
		Errors:    out.Errors,
	}), nil
}

// namespaceForScope is namespaceFor without the HTTP header fallback: the
// scope in c already carries the resolved workspace.
func namespaceForScope(kind *kinds.Kind, c *call) string {
	if !kind.Namespaced || kind.ClusterScoped || c.workspace == "" {
		return ""
	}
	return wellknown.WorkspaceNamespace(c.workspace)
}

func clusterMessage(item *ListItem) *kubeportv1.Cluster {
	return &kubeportv1.Cluster{
		Name:                item.Name,
		DisplayName:         item.DisplayName,
		Region:              item.Region,
		ConnectMode:         item.ConnectMode,
		Phase:               item.Phase,
		KubernetesVersion:   item.KubernetesVersion,
		EnabledCapabilities: item.EnabledCapabilities,
		Ready:               item.Ready,
		AgentConnected:      item.AgentConnected,
	}
}

func inventoryMessage(view inventoryView) *kubeportv1.ClusterInventory {
	availability := make([]*kubeportv1.FlavorAvailability, 0, len(view.Availability))
	for _, a := range view.Availability {
		availability = append(availability, &kubeportv1.FlavorAvailability{
			Cluster:   a.Cluster,
			Pool:      a.Pool,
			Flavor:    a.Flavor,
			Gpus:      a.GPUs,
			GpuType:   a.GPUType,
			FreeGpu:   a.FreeGPU,
			Startable: a.Startable,
		})
	}
	return &kubeportv1.ClusterInventory{
		Cluster:      view.Cluster,
		Synced:       view.Synced,
		Error:        view.Error,
		Availability: availability,
	}
}

func metricMessages(totals []metricTotal) []*kubeportv1.MetricTotal {
	out := make([]*kubeportv1.MetricTotal, 0, len(totals))
	for _, t := range totals {
		out = append(out, &kubeportv1.MetricTotal{
			Metric:   t.Metric,
			Quantity: t.Quantity,
			Amount:   t.Amount,
			Currency: t.Currency,
			Records:  int32(t.Records),
		})
	}
	return out
}

func clusterUsageMessages(views []clusterMeters) []*kubeportv1.ClusterUsage {
	out := make([]*kubeportv1.ClusterUsage, 0, len(views))
	for _, v := range views {
		out = append(out, &kubeportv1.ClusterUsage{
			Cluster:     v.Cluster,
			Error:       v.Error,
			Totals:      metricMessages(v.Totals),
			RecordCount: int32(v.RecordCount),
		})
	}
	return out
}
