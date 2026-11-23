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

// Shared read projections for the Hub REST API (/v1 and /api/v1).
//
// Both the canonical Google AIP /v1 routes and the /api/v1 console/CLI routes
// compute cluster, workspace, and inventory views through these functions so
// there is a single source of truth for every read projection.

import (
	"context"
	"sort"
	"sync"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	clusterv1alpha1 "github.com/scclabs/kubeport/apis/cluster/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/hub/aggregator"
	"github.com/scclabs/kubeport/hub/api"
	"github.com/scclabs/kubeport/pkg/identity"
	"github.com/scclabs/kubeport/pkg/kinds"
)

// kindItem is one row of the kind inventory the hub publishes.
type kindItem struct {
	Name          string   `json:"name"`
	Kind          string   `json:"kind"`
	Group         string   `json:"group"`
	Version       string   `json:"version"`
	Plural        string   `json:"plural"`
	Namespaced    bool     `json:"namespaced"`
	ClusterScoped bool     `json:"clusterScoped"`
	APIResource   string   `json:"apiResource"`
	Aliases       []string `json:"aliases"`
}

// kindItems projects pkg/kinds into the shape GET /api/v1/kinds has always
// answered. The RPC KindService.List maps these rows, so the two protocols
// advertise exactly the same catalog.
func kindItems() []kindItem {
	items := make([]kindItem, 0, len(kinds.Kinds))
	for i := range kinds.Kinds {
		k := &kinds.Kinds[i]
		items = append(items, kindItem{
			Name:          k.Name,
			Kind:          k.Kind,
			Group:         k.Group,
			Version:       k.Version,
			Plural:        k.Plural,
			Namespaced:    k.Namespaced,
			ClusterScoped: k.ClusterScoped,
			APIResource:   k.APIResource(),
			Aliases:       k.Aliases,
		})
	}
	return items
}

// authorizedClusters lists every ManagedCluster the principal may see.
//
// A key scoped to some clusters must not discover the others: the fleet
// inventory is itself information about the platform, so listings filter
// rather than refuse.
func (h *Hub) authorizedClusters(ctx context.Context, p *identity.Principal) ([]ListItem, error) {
	if h.isStandalone() {
		if p.Authorize(h.cfg.ClusterName, "") == nil {
			return []ListItem{h.localClusterItem(ctx)}, nil
		}
		return []ListItem{}, nil
	}
	var list clusterv1alpha1.ManagedClusterList
	if err := h.client.List(ctx, &list); err != nil {
		return nil, FromAPI(err)
	}
	items := make([]ListItem, 0, len(list.Items))
	for i := range list.Items {
		if p.Authorize(list.Items[i].Name, "") != nil {
			continue
		}
		items = append(items, h.toListItem(&list.Items[i]))
	}
	return items, nil
}

// inventoryFor answers one cluster's startable capacity, waiting for the first
// cache list when the hub is cold.
func (h *Hub) inventoryFor(ctx context.Context, name string) inventoryView {
	if !h.inv.Synced(name) {
		// The caller may be the first request after a hub restart. Wait for
		// the first list instead of reporting a cold zero, but only as long as
		// the cache's own bound allows.
		h.inv.WaitForSync(ctx, name, aggregator.WaitTimeout)
	}
	return h.inventoryOf(name)
}

// fleetInventoryFor answers every visible cluster from the cache.
func (h *Hub) fleetInventoryFor(p *identity.Principal) []inventoryView {
	views := make([]inventoryView, 0, len(h.inv.Clusters()))
	for _, name := range h.inv.Clusters() {
		if p.Authorize(name, "") != nil {
			continue
		}
		views = append(views, h.inventoryOf(name))
	}
	return views
}

// clusterTarget is the minimal cluster metadata shared by fan-out read queries.
type clusterTarget struct {
	name  string
	ready bool
}

func (h *Hub) clusterTargets(ctx context.Context) ([]clusterTarget, error) {
	if h.isStandalone() {
		return []clusterTarget{{name: h.cfg.ClusterName, ready: true}}, nil
	}
	var list clusterv1alpha1.ManagedClusterList
	if err := h.client.List(ctx, &list); err != nil {
		return nil, FromAPI(err)
	}
	targets := make([]clusterTarget, 0, len(list.Items))
	for i := range list.Items {
		mc := &list.Items[i]
		targets = append(targets, clusterTarget{
			name:  mc.Name,
			ready: h.pool.HasTunnel(mc.Name) || mc.Status.Phase == clusterv1alpha1.ClusterReady,
		})
	}
	return targets, nil
}

// clusterView is one cluster's row in a workspace overview.
type clusterView struct {
	Cluster string         `json:"cluster"`
	Ready   bool           `json:"ready"`
	Objects map[string]any `json:"objects,omitempty"`
	Error   string         `json:"error,omitempty"`
}

// workspaceSummary is "what does this tenant have, everywhere".
type workspaceSummary struct {
	Workspace string        `json:"workspace"`
	Namespace string        `json:"namespace"`
	Clusters  []clusterView `json:"clusters"`
}

// workspaceSummaryOf fans out over every cluster and counts the tenant's
// namespaced objects. The caller must already be authenticated; the workspace
// scope check lives here because both protocols need it in the same place.
func (h *Hub) workspaceSummaryOf(ctx context.Context, p *identity.Principal, ws string) (*workspaceSummary, error) {
	if err := p.Authorize("", ws); err != nil {
		return nil, forbidden(err.Error())
	}

	targets, err := h.clusterTargets(ctx)
	if err != nil {
		return nil, err
	}
	ns := wellknown.WorkspaceNamespace(ws)

	views := make([]clusterView, 0, len(targets))
	for _, target := range targets {
		if p.Authorize(target.name, "") != nil {
			continue
		}
		view := clusterView{Cluster: target.name, Ready: target.ready}
		if !view.Ready {
			views = append(views, view)
			continue
		}
		sc, err := h.scope(ctx, p, target.name, ws)
		if err != nil {
			view.Error = err.Error()
			views = append(views, view)
			continue
		}
		counts := map[string]any{}
		for j := range kinds.Kinds {
			k := &kinds.Kinds[j]
			if !k.Namespaced {
				continue
			}
			res := sc.dyn.Resource(kinds.GVR(k)).Namespace(ns)
			if list, err := res.List(ctx, metav1.ListOptions{Limit: 500}); err == nil {
				counts[k.Plural] = len(list.Items)
			}
		}
		view.Objects = counts
		views = append(views, view)
	}
	return &workspaceSummary{Workspace: ws, Namespace: ns, Clusters: views}, nil
}

// resolveWorkspace applies the "a key pinned to one tenant is pinned to it"
// rule that /metering and the RPC services share.
//
// Without it, omitting the workspace reached the cluster-wide path and escaped
// the scope check entirely, because Authorize only validates a workspace that
// was named.
func resolveWorkspace(p *identity.Principal, named string) string {
	if named == "" && len(p.Workspaces) == 1 {
		return p.Workspaces[0]
	}
	return named
}

// usage sums UsageRecords for one tenant across every cluster.
//
// It returns the same usageTotals the REST /metering endpoint has always
// written, so MeteringService.Usage and WorkspaceService.Quota are two views
// on one calculation rather than two calculations.
func (h *Hub) usage(ctx context.Context, p *identity.Principal, ws, from, to string) (*usageTotals, error) {
	if len(p.Workspaces) > 0 && ws == "" {
		return nil, badRequest("workspace is required for a workspace-scoped credential", "pass ?workspace= or X-Kubeport-Workspace")
	}
	if err := p.Authorize("", ws); err != nil {
		return nil, forbidden(err.Error())
	}
	start, end, err := parseWindow(from, to)
	if err != nil {
		return nil, badRequest(err.Error(), "use RFC3339, e.g. 2026-11-01T00:00:00Z")
	}

	allTargets, err := h.clusterTargets(ctx)
	if err != nil {
		return nil, err
	}
	targets := make([]clusterTarget, 0, len(allTargets))
	for _, t := range allTargets {
		if p.Authorize(t.name, "") == nil {
			targets = append(targets, t)
		}
	}

	// Load Hub spec pricing once per query so every cluster fan-out computes
	// consistent per-spec cost statistics without redundant store reads.
	prices, _ := h.store.ListSpecPrices(ctx, nil)

	// One goroutine per reachable cluster: a fleet of twenty must not take
	// twenty round trips in sequence.
	views := make([]clusterMeters, len(targets))
	var wg sync.WaitGroup
	for i, target := range targets {
		if !target.ready {
			views[i] = clusterMeters{Cluster: target.name, Error: "cluster is not ready"}
			continue
		}
		wg.Add(1)
		go func(i int, cluster string) {
			defer wg.Done()
			views[i] = h.clusterMeters(ctx, p, cluster, ws, start, end, prices)
		}(i, target.name)
	}
	wg.Wait()

	out := &usageTotals{
		Workspace: ws,
		From:      formatTime(start),
		To:        formatTime(end),
		Clusters:  views,
	}
	sum := map[string]*metricTotal{}
	bySpec := map[string]*specUsageTotal{}
	for i := range views {
		if views[i].Error != "" {
			out.Errors = append(out.Errors, views[i].Cluster+": "+views[i].Error)
			continue
		}
		for _, t := range views[i].Totals {
			acc, ok := sum[t.Metric]
			if !ok {
				acc = &metricTotal{Metric: t.Metric, Currency: t.Currency}
				sum[t.Metric] = acc
			}
			acc.Quantity = addDecimal(acc.Quantity, t.Quantity)
			if t.Amount != "" {
				acc.Amount = addDecimal(acc.Amount, t.Amount)
			}
			acc.Records += t.Records
			if acc.Currency == "" {
				acc.Currency = t.Currency
			}
		}
		for _, s := range views[i].ByInstanceType {
			key := s.InstanceType + "|" + s.ResourcePool + "|" + s.Metric
			acc, ok := bySpec[key]
			if !ok {
				acc = &specUsageTotal{
					InstanceType: s.InstanceType,
					ResourcePool: s.ResourcePool,
					Metric:       s.Metric,
					UnitPrice:    s.UnitPrice,
					Currency:     s.Currency,
				}
				bySpec[key] = acc
			}
			acc.Quantity = addDecimal(acc.Quantity, s.Quantity)
			if s.Amount != "" {
				acc.Amount = addDecimal(acc.Amount, s.Amount)
			}
			acc.Records += s.Records
			if acc.UnitPrice == "" {
				acc.UnitPrice = s.UnitPrice
			}
			if acc.Currency == "" {
				acc.Currency = s.Currency
			}
		}
	}
	for _, t := range sum {
		out.Totals = append(out.Totals, *t)
	}
	sort.Slice(out.Totals, func(i, j int) bool { return out.Totals[i].Metric < out.Totals[j].Metric })
	for _, s := range bySpec {
		out.ByInstanceType = append(out.ByInstanceType, *s)
	}
	sort.Slice(out.ByInstanceType, func(i, j int) bool {
		if out.ByInstanceType[i].InstanceType != out.ByInstanceType[j].InstanceType {
			return out.ByInstanceType[i].InstanceType < out.ByInstanceType[j].InstanceType
		}
		if out.ByInstanceType[i].ResourcePool != out.ByInstanceType[j].ResourcePool {
			return out.ByInstanceType[i].ResourcePool < out.ByInstanceType[j].ResourcePool
		}
		return out.ByInstanceType[i].Metric < out.ByInstanceType[j].Metric
	})
	return out, nil
}

// forbidden and badRequest are small constructors so queries.go can return the
// hub's stable vocabulary without importing hub/api for one literal each.
func forbidden(message string) *api.Error { return api.Forbidden(message, "") }

func badRequest(message, hint string) *api.Error { return api.BadRequest(message, hint) }
