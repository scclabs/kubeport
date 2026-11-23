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
	"encoding/base64"
	"math/big"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/hub/api"
	"github.com/scclabs/kubeport/pkg/identity"
	"github.com/scclabs/kubeport/pkg/kinds"
)

// MeteringRecord is one pure physical usage slice projected from a UsageRecord
// CRD (strictly without pricing, currency, or account balances).
type MeteringRecord struct {
	ID             string            `json:"id"`
	Workspace      string            `json:"workspace"`
	Cluster        string            `json:"cluster"`
	WorkloadUID    string            `json:"workloadUid,omitempty"`
	WorkloadKind   string            `json:"workloadKind,omitempty"`
	InstanceType   string            `json:"instanceType,omitempty"`
	ResourceType   string            `json:"resourceType,omitempty"`
	Metric         string            `json:"metric"`
	Quantity       string            `json:"quantity"`
	UsageSeconds   int64             `json:"usageSeconds,omitempty"`
	ExternalLabels map[string]string `json:"externalLabels,omitempty"`
	WindowStart    time.Time         `json:"windowStart"`
	WindowEnd      time.Time         `json:"windowEnd"`
	CreatedAt      time.Time         `json:"createdAt"`
}

// MeteringPage is a cursor-paginated list of physical metering records.
type MeteringPage struct {
	Items         []MeteringRecord `json:"items"`
	NextPageToken string           `json:"next_page_token,omitempty"`
	TotalSize     int              `json:"total_size"`
}

// usageTotals is the usage and cost-statistics answer.
//
// UsageRecord lives in each spoke, so no single cluster can answer "how much
// did this tenant consume everywhere". The hub fans out, sums the decimal
// strings with exact rational arithmetic, applies Hub spec pricing rules
// (falling back to spoke BillingRule amounts when present), and reports
// per-spec (`byInstanceType`) and per-cluster breakdowns alongside the totals.
type usageTotals struct {
	Workspace      string           `json:"workspace,omitempty"`
	From           string           `json:"from,omitempty"`
	To             string           `json:"to,omitempty"`
	Totals         []metricTotal    `json:"totals"`
	ByInstanceType []specUsageTotal `json:"byInstanceType,omitempty"`
	Clusters       []clusterMeters  `json:"clusters"`
	// Errors reports clusters that could not be read. A total that silently
	// omitted an unreachable cluster would under-report usage, so it is explicit.
	Errors []string `json:"errors,omitempty"`
}

type metricTotal struct {
	Metric   string `json:"metric"`
	Quantity string `json:"quantity"`
	Amount   string `json:"amount,omitempty"`
	Currency string `json:"currency,omitempty"`
	Records  int    `json:"records"`
}

// specUsageTotal aggregates usage and estimated cost by (instanceType,
// resourcePool, metric) for private-deployment usage statistics.
type specUsageTotal struct {
	InstanceType string `json:"instanceType"`
	ResourcePool string `json:"resourcePool,omitempty"`
	Metric       string `json:"metric"`
	Quantity     string `json:"quantity"`
	UnitPrice    string `json:"unitPrice,omitempty"`
	Amount       string `json:"amount,omitempty"`
	Currency     string `json:"currency,omitempty"`
	Records      int    `json:"records"`
}

type clusterMeters struct {
	Cluster        string           `json:"cluster"`
	Error          string           `json:"error,omitempty"`
	Totals         []metricTotal    `json:"totals,omitempty"`
	ByInstanceType []specUsageTotal `json:"byInstanceType,omitempty"`
	RecordCount    int              `json:"recordCount"`
}

// metering answers GET /api/v1/metering and GET /v1/workspaces/{ws}/metering.
//
// Query: workspace (or the X-Kubeport-Workspace header), from and to as
// RFC3339 timestamps. Records are selected by window overlap, because a
// monthly window and a daily query must both see a record that straddles the
// boundary.
func (h *Hub) metering(w http.ResponseWriter, r *http.Request) {
	p, err := h.authenticate(r)
	if err != nil {
		writeErr(w, api.Unauthenticated(err.Error(), ""))
		return
	}
	q := r.URL.Query()
	ws := q.Get("workspace")
	if ws == "" {
		ws = r.Header.Get(api.HeaderWorkspace)
	}
	ws = resolveWorkspace(p, ws)

	out, err := h.usage(r.Context(), p, ws, q.Get("from"), q.Get("to"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// clusterMeters reads one cluster's usage records as the caller's identity,
// following Kubernetes list pagination cursors so no billing records are
// silently truncated past a single page limit. Hub spec prices are applied
// when configured to produce per-spec cost statistics.
func (h *Hub) clusterMeters(ctx context.Context, p *identity.Principal, cluster, ws string, from, to *time.Time, prices []SpecPriceRecord) clusterMeters {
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

	res := sc.dyn.Resource(kinds.GVR(&found)).Namespace("")
	var items []unstructured.Unstructured
	cont := ""
	for {
		list, err := res.List(ctx, metav1.ListOptions{Limit: 500, Continue: cont})
		if err != nil {
			out.Error = err.Error()
			return out
		}
		items = append(items, list.Items...)
		cont = list.GetContinue()
		if cont == "" {
			break
		}
	}

	byMetric := map[string]*metricTotal{}
	bySpec := map[string]*specUsageTotal{}
	for i := range items {
		spec, _ := items[i].Object["spec"].(map[string]any)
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
		qty := asString(spec["quantity"])
		instType := asString(spec["instanceType"])
		pool := asString(spec["resourcePool"])
		unitPrice := asString(spec["unitPrice"])
		amount := asString(spec["amount"])
		currency := asString(spec["currency"])

		if matched := matchSpecPrice(prices, instType, pool, metric); matched != nil {
			unitPrice = matched.UnitPrice
			amount = multiplyDecimal(qty, matched.UnitPrice)
			currency = matched.Currency
		}

		acc, ok := byMetric[metric]
		if !ok {
			acc = &metricTotal{Metric: metric, Currency: currency}
			byMetric[metric] = acc
		}
		acc.Quantity = addDecimal(acc.Quantity, qty)
		if amount != "" {
			acc.Amount = addDecimal(acc.Amount, amount)
		}
		if acc.Currency == "" {
			acc.Currency = currency
		}
		acc.Records++

		specLabel := instType
		if specLabel == "" {
			specLabel = "default"
		}
		specKey := specLabel + "|" + pool + "|" + metric
		sAcc, ok := bySpec[specKey]
		if !ok {
			sAcc = &specUsageTotal{
				InstanceType: specLabel,
				ResourcePool: pool,
				Metric:       metric,
				UnitPrice:    unitPrice,
				Currency:     currency,
			}
			bySpec[specKey] = sAcc
		}
		sAcc.Quantity = addDecimal(sAcc.Quantity, qty)
		if amount != "" {
			sAcc.Amount = addDecimal(sAcc.Amount, amount)
		}
		if sAcc.UnitPrice == "" {
			sAcc.UnitPrice = unitPrice
		}
		if sAcc.Currency == "" {
			sAcc.Currency = currency
		}
		sAcc.Records++
		out.RecordCount++
	}
	for _, t := range byMetric {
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

// addDecimal sums two decimal strings with exact rational arithmetic (math/big.Rat)
// to eliminate IEEE-754 floating-point drift in billing rollups.
func addDecimal(a, b string) string {
	ra := parseRatOrZero(a)
	rb := parseRatOrZero(b)
	sum := new(big.Rat).Add(ra, rb)
	if sum.Sign() < 0 {
		sum.SetInt64(0)
	}
	return trimDecimal(sum.FloatString(6))
}

func parseRatOrZero(s string) *big.Rat {
	s = strings.TrimSpace(s)
	if s == "" {
		return new(big.Rat)
	}
	r, ok := new(big.Rat).SetString(s)
	if !ok || r.Sign() < 0 {
		return new(big.Rat)
	}
	return r
}

func trimDecimal(s string) string {
	if !strings.Contains(s, ".") {
		return s
	}
	s = strings.TrimRight(s, "0")
	s = strings.TrimRight(s, ".")
	if s == "" {
		return "0"
	}
	return s
}

// meteringRecords answers GET /v1/metering/records and
// GET /v1/workspaces/{workspace}/meteringRecords.
//
// Unlike the legacy summary rollup, this endpoint emits raw physical usage
// slices with opaque externalLabels and cursor pagination — strictly without
// pricing, currency, or account balances — so upper-layer billing systems
// (Layer 3) can pull metering reliably as an idempotent outbox.
func (h *Hub) meteringRecords(w http.ResponseWriter, r *http.Request) {
	p, ok := h.caller(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	ws := chi.URLParam(r, "workspace")
	if ws == "" {
		ws = q.Get("workspace")
	}
	if ws == "" {
		ws = r.Header.Get(api.HeaderWorkspace)
	}
	ws = resolveWorkspace(p, ws)

	cluster := q.Get("cluster")
	if cluster == "" {
		cluster = r.Header.Get(api.HeaderCluster)
	}
	if err := p.Authorize(cluster, ws); err != nil {
		writeErr(w, api.Forbidden(err.Error(), ""))
		return
	}

	from, to, err := parseWindow(q.Get("from"), q.Get("to"))
	if err != nil {
		writeErr(w, api.BadRequest("invalid time window: "+err.Error(), "pass RFC3339 timestamps for from and to"))
		return
	}
	pageSize := parsePageSize(q.Get("page_size"), 100, 1000)
	pageToken := q.Get("page_token")
	metric := strings.TrimSpace(q.Get("metric"))

	if cluster != "" && cluster != h.cfg.ClusterName {
		writeErr(w, api.NotFound("cluster "+cluster+" not found", "this gateway serves cluster "+h.cfg.ClusterName))
		return
	}
	page, err := h.localMeteringRecords(r.Context(), p, ws, metric, from, to, pageSize, pageToken)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (h *Hub) localMeteringRecords(
	ctx context.Context,
	p *identity.Principal,
	ws, metric string,
	from, to *time.Time,
	pageSize int,
	pageToken string,
) (MeteringPage, error) {
	sc, err := h.scope(ctx, p, h.cfg.ClusterName, ws)
	if err != nil {
		return MeteringPage{}, FromAPI(err)
	}
	found, err := kinds.LookupKind("usagerecord")
	if err != nil {
		return MeteringPage{}, err
	}
	ns := ""
	if ws != "" {
		ns = wellknown.WorkspaceNamespace(ws)
	}
	res := sc.dyn.Resource(kinds.GVR(&found)).Namespace(ns)
	var items []unstructured.Unstructured
	cont := ""
	for {
		list, err := res.List(ctx, metav1.ListOptions{Limit: 500, Continue: cont})
		if err != nil {
			return MeteringPage{}, FromAPI(err)
		}
		items = append(items, list.Items...)
		cont = list.GetContinue()
		if cont == "" {
			break
		}
	}

	matched := make([]MeteringRecord, 0, len(items))
	for i := range items {
		u := &items[i]
		spec, _ := u.Object["spec"].(map[string]any)
		if spec == nil {
			continue
		}
		recWS := asString(spec["workspace"])
		if ws != "" && recWS != ws {
			continue
		}
		recMetric := asString(spec["metric"])
		if metric != "" && recMetric != metric {
			continue
		}
		start, _ := asTime(spec["windowStart"])
		end, _ := asTime(spec["windowEnd"])
		if !overlaps(start, end, from, to) {
			continue
		}
		wlKind := asString(spec["workloadKind"])
		if wlKind == "" {
			wlKind = asString(spec["workloadType"])
		}
		rec := MeteringRecord{
			ID:             u.GetNamespace() + "/" + u.GetName(),
			Workspace:      recWS,
			Cluster:        h.cfg.ClusterName,
			WorkloadKind:   wlKind,
			InstanceType:   asString(spec["instanceType"]),
			ResourceType:   asString(spec["resourcePool"]),
			Metric:         recMetric,
			Quantity:       asString(spec["quantity"]),
			ExternalLabels: extractSpecExternalLabels(spec, u.GetAnnotations()),
			CreatedAt:      u.GetCreationTimestamp().UTC(),
		}
		if start != nil {
			rec.WindowStart = start.UTC()
		}
		if end != nil {
			rec.WindowEnd = end.UTC()
			if start != nil && end.After(*start) {
				rec.UsageSeconds = int64(end.Sub(*start).Seconds())
			}
		}
		matched = append(matched, rec)
	}
	sort.Slice(matched, func(i, j int) bool {
		if !matched[i].CreatedAt.Equal(matched[j].CreatedAt) {
			return matched[i].CreatedAt.Before(matched[j].CreatedAt)
		}
		return matched[i].ID < matched[j].ID
	})

	total := len(matched)
	offset := decodeCursorOffset(pageToken)
	if offset > total {
		offset = total
	}
	endIdx := offset + pageSize
	if endIdx > total {
		endIdx = total
	}
	pageItems := make([]MeteringRecord, endIdx-offset)
	copy(pageItems, matched[offset:endIdx])
	page := MeteringPage{
		Items:     pageItems,
		TotalSize: total,
	}
	if endIdx < total {
		page.NextPageToken = encodeCursorOffset(endIdx)
	}
	return page, nil
}

func extractSpecExternalLabels(spec map[string]any, annotations map[string]string) map[string]string {
	out := wellknown.ExtractExternalLabels(annotations)
	if raw, ok := spec["externalLabels"].(map[string]any); ok {
		for k, v := range raw {
			if s, ok := v.(string); ok {
				if out == nil {
					out = map[string]string{}
				}
				out[k] = s
			}
		}
	}
	return out
}

func parsePageSize(raw string, def, maxSize int) int {
	if raw == "" {
		return def
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return def
	}
	if n > maxSize {
		return maxSize
	}
	return n
}

func encodeCursorOffset(offset int) string {
	return base64.RawURLEncoding.EncodeToString([]byte("o:" + strconv.Itoa(offset)))
}

func decodeCursorOffset(token string) int {
	if token == "" {
		return 0
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return 0
	}
	s := string(raw)
	if len(s) < 3 || s[:2] != "o:" {
		return 0
	}
	n, err := strconv.Atoi(s[2:])
	if err != nil || n < 0 {
		return 0
	}
	return n
}
