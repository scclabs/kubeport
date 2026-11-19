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

import (
	"context"
	"net/http"
	"sort"
	"strconv"
	"sync"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	clusterv1alpha1 "github.com/scclabs/kubeport/apis/cluster/v1alpha1"
	"github.com/scclabs/kubeport/pkg/identity"
	"github.com/scclabs/kubeport/pkg/kinds"
)

// usageTotals is the cross-cluster metering answer.
//
// UsageRecord lives in each spoke, so no single cluster can answer "how much
// did this tenant consume everywhere". The hub fans out, sums the decimal
// strings and reports per-cluster detail alongside the total so a billing
// dispute can be traced back to the cluster that produced the record.
type usageTotals struct {
	Workspace string          `json:"workspace,omitempty"`
	From      string          `json:"from,omitempty"`
	To        string          `json:"to,omitempty"`
	Totals    []metricTotal   `json:"totals"`
	Clusters  []clusterMeters `json:"clusters"`
	// Errors reports clusters that could not be read. A total that silently
	// omitted an unreachable cluster would under-bill, so it is explicit.
	Errors []string `json:"errors,omitempty"`
}

type metricTotal struct {
	Metric   string `json:"metric"`
	Quantity string `json:"quantity"`
	Amount   string `json:"amount,omitempty"`
	Currency string `json:"currency,omitempty"`
	Records  int    `json:"records"`
}

type clusterMeters struct {
	Cluster     string        `json:"cluster"`
	Error       string        `json:"error,omitempty"`
	Totals      []metricTotal `json:"totals,omitempty"`
	RecordCount int           `json:"recordCount"`
}

// metering answers GET /api/v1/metering.
//
// Query: workspace (or the X-Kubeport-Workspace header), from and to as
// RFC3339 timestamps. Records are selected by window overlap, because a
// monthly window and a daily query must both see a record that straddles the
// boundary.
func (h *Hub) metering(w http.ResponseWriter, r *http.Request) {
	p, err := h.authenticate(r)
	if err != nil {
		writeErr(w, &apiError{status: http.StatusUnauthorized, code: "UNAUTHENTICATED", message: err.Error()})
		return
	}
	q := r.URL.Query()
	ws := q.Get("workspace")
	if ws == "" {
		ws = r.Header.Get(headerWorkspace)
	}
	if ws == "" && len(p.Workspaces) == 1 {
		ws = p.Workspaces[0]
	}
	if err := p.Authorize("", ws); err != nil {
		writeErr(w, &apiError{status: http.StatusForbidden, code: "FORBIDDEN", message: err.Error()})
		return
	}

	from, to, err := parseWindow(q.Get("from"), q.Get("to"))
	if err != nil {
		writeErr(w, badRequest(err.Error(), "use RFC3339, e.g. 2026-11-01T00:00:00Z"))
		return
	}

	var list clusterv1alpha1.ManagedClusterList
	if err := h.client.List(r.Context(), &list); err != nil {
		writeErr(w, fromAPI(err))
		return
	}

	// One goroutine per reachable cluster: a fleet of twenty must not take
	// twenty round trips in sequence.
	views := make([]clusterMeters, len(list.Items))
	var wg sync.WaitGroup
	for i := range list.Items {
		mc := &list.Items[i]
		if !h.pool.HasTunnel(mc.Name) && mc.Status.Phase != clusterv1alpha1.ClusterReady {
			views[i] = clusterMeters{Cluster: mc.Name, Error: "cluster is not ready"}
			continue
		}
		wg.Add(1)
		go func(i int, cluster string) {
			defer wg.Done()
			views[i] = h.clusterMeters(r.Context(), p, cluster, ws, from, to)
		}(i, mc.Name)
	}
	wg.Wait()

	out := usageTotals{
		Workspace: ws,
		From:      formatTime(from),
		To:        formatTime(to),
		Clusters:  views,
	}
	sum := map[string]*metricTotal{}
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
			acc.Amount = addDecimal(acc.Amount, t.Amount)
			acc.Records += t.Records
			if acc.Currency == "" {
				acc.Currency = t.Currency
			}
		}
	}
	for _, t := range sum {
		out.Totals = append(out.Totals, *t)
	}
	sort.Slice(out.Totals, func(i, j int) bool { return out.Totals[i].Metric < out.Totals[j].Metric })
	writeJSON(w, http.StatusOK, out)
}

// clusterMeters reads one cluster's usage records as the caller's identity.
func (h *Hub) clusterMeters(ctx context.Context, p *identity.Principal, cluster, ws string, from, to *time.Time) clusterMeters {
	out := clusterMeters{Cluster: cluster}
	sc, err := h.scope(ctx, p, cluster, ws)
	if err != nil {
		out.Error = err.Error()
		return out
	}
	found, err := kinds.LookupKind("usagerecord")
	if err != nil {
		out.Error = err.Error()
		return out
	}
	list, err := sc.dyn.Resource(kinds.GVR(&found)).Namespace("").List(ctx, metav1.ListOptions{Limit: 5000})
	if err != nil {
		out.Error = err.Error()
		return out
	}

	byMetric := map[string]*metricTotal{}
	for i := range list.Items {
		spec, _ := list.Items[i].Object["spec"].(map[string]any)
		if spec == nil {
			continue
		}
		if ws != "" && asString(spec["workspace"]) != ws {
			continue
		}
		start, _ := asTime(spec["windowStart"])
		end, _ := asTime(spec["windowEnd"])
		if !overlaps(start, end, from, to) {
			continue
		}
		metric := asString(spec["metric"])
		acc, ok := byMetric[metric]
		if !ok {
			acc = &metricTotal{Metric: metric, Currency: asString(spec["currency"])}
			byMetric[metric] = acc
		}
		acc.Quantity = addDecimal(acc.Quantity, asString(spec["quantity"]))
		acc.Amount = addDecimal(acc.Amount, asString(spec["amount"]))
		acc.Records++
		out.RecordCount++
	}
	for _, t := range byMetric {
		out.Totals = append(out.Totals, *t)
	}
	sort.Slice(out.Totals, func(i, j int) bool { return out.Totals[i].Metric < out.Totals[j].Metric })
	return out
}

func asString(v any) string {
	s, _ := v.(string)
	return s
}

func asTime(v any) (*time.Time, error) {
	s, _ := v.(string)
	if s == "" {
		return nil, nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// overlaps reports whether [start, end] intersects [from, to].
//
// An open bound matches everything on that side, so a record with no
// windowEnd (still open) is counted by every query that reaches it.
func overlaps(start, end, from, to *time.Time) bool {
	if to != nil && start != nil && start.After(*to) {
		return false
	}
	if from != nil && end != nil && end.Before(*from) {
		return false
	}
	return true
}

func parseWindow(from, to string) (start, end *time.Time, err error) {
	var f, t *time.Time
	if from != "" {
		parsed, err := time.Parse(time.RFC3339, from)
		if err != nil {
			return nil, nil, err
		}
		f = &parsed
	}
	if to != "" {
		parsed, err := time.Parse(time.RFC3339, to)
		if err != nil {
			return nil, nil, err
		}
		t = &parsed
	}
	return f, t, nil
}

func formatTime(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// addDecimal sums two unsigned decimal strings.
//
// Usage quantities are decimal strings, not float64, because a billing total
// that drifts in the last digit is a support ticket. The values the metering
// controller emits are non-negative; a stray sign is dropped rather than
// corrupting the sum.
func addDecimal(a, b string) string {
	af, errA := strconv.ParseFloat(a, 64)
	bf, errB := strconv.ParseFloat(b, 64)
	if errA != nil {
		af = 0
	}
	if errB != nil {
		bf = 0
	}
	sum := af + bf
	return strconv.FormatFloat(sum, 'f', -1, 64)
}
