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

// Package aigateway implements an OpenAI-compatible AI Gateway data plane
// inside kubeport-cloud supporting model-based weighted/priority/latency routing,
// failover, streaming SSE token extraction, RPM/TPM/budget rate limiting,
// and asynchronous batched wallet billing.
package aigateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/scclabs/kubeport/kubeport-cloud/pkg/auth"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/pricing"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/store"
)

const (
	maxRequestBytes     = 16 << 20
	maxResponseBytes    = 16 << 20
	defaultFlushEvery   = 500 * time.Millisecond
	defaultFlushMaxSize = 64
)

// GatewayError represents an OpenAI-compatible HTTP error returned by the AI Gateway.
type GatewayError struct {
	Status  int
	Code    string
	Message string
	Hint    string
}

func (e *GatewayError) Error() string { return e.Message }

func newGatewayError(status int, code, msg, hint string) *GatewayError {
	return &GatewayError{Status: status, Code: code, Message: msg, Hint: hint}
}

// AuthResult holds validated caller key, workspace wallet binding, and target model.
type AuthResult struct {
	Key         *store.AIAPIKeyRecord
	Model       *store.AIModelRecord
	Workspace   string
	WalletOwner string
}

// Gateway serves OpenAI-compatible inference routes and buffers async token metering rows.
type Gateway struct {
	Store      store.Store
	HTTPClient *http.Client
	Limiter    *Limiter
	Router     *Router
	Now        func() time.Time

	bufMu   sync.Mutex
	pending []store.AITokenUsageRecord
	flushMu sync.Mutex
	reqSeq  uint64
}

// New constructs a Gateway backed by st with streaming-safe HTTP transport defaults.
func New(st store.Store) *Gateway {
	tr := &http.Transport{
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		MaxIdleConns:          128,
		MaxIdleConnsPerHost:   32,
		IdleConnTimeout:       90 * time.Second,
		ResponseHeaderTimeout: 60 * time.Second,
	}
	return &Gateway{
		Store: st,
		HTTPClient: &http.Client{
			Transport: tr, // no global Timeout so long SSE streams never abort mid-generation
		},
		Limiter: NewLimiter(),
		Router:  NewRouter(),
	}
}

func (g *Gateway) now() time.Time {
	if g.Now != nil {
		return g.Now().UTC()
	}
	return time.Now().UTC()
}

func (g *Gateway) nextRequestID() string {
	g.bufMu.Lock()
	g.reqSeq++
	seq := g.reqSeq
	g.bufMu.Unlock()
	return fmt.Sprintf("aireq-%d-%d", g.now().UnixNano(), seq)
}

// InvalidateWalletCache forces immediate re-read of wallet balance for (workspace, owner).
func (g *Gateway) InvalidateWalletCache(workspace, owner string) {
	if g == nil || g.Limiter == nil {
		return
	}
	g.Limiter.InvalidateWallet(workspace, owner)
}

// Start runs the asynchronous token usage flush worker until ctx cancels, then performs a final flush.
func (g *Gateway) Start(ctx context.Context) {
	if g == nil {
		return
	}
	ticker := time.NewTicker(defaultFlushEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			flushCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = g.Flush(flushCtx)
			cancel()
			return
		case <-ticker.C:
			_ = g.Flush(ctx)
		}
	}
}

// Flush synchronously commits buffered AITokenUsageRecords to Store.
func (g *Gateway) Flush(ctx context.Context) error {
	if g == nil || g.Store == nil {
		return nil
	}
	g.flushMu.Lock()
	defer g.flushMu.Unlock()

	g.bufMu.Lock()
	if len(g.pending) == 0 {
		g.bufMu.Unlock()
		return nil
	}
	batch := g.pending
	g.pending = nil
	g.bufMu.Unlock()

	if _, err := g.Store.RecordAITokenUsageBatch(ctx, batch); err != nil {
		g.bufMu.Lock()
		g.pending = append(batch, g.pending...)
		g.bufMu.Unlock()
		return err
	}
	g.Limiter.ClearPendingSpend()
	return nil
}

func (g *Gateway) enqueueUsage(rec store.AITokenUsageRecord) {
	g.bufMu.Lock()
	g.pending = append(g.pending, rec)
	shouldFlush := len(g.pending) >= defaultFlushMaxSize
	g.bufMu.Unlock()
	if shouldFlush {
		go func() {
			flushCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = g.Flush(flushCtx)
		}()
	}
}

// AuthorizeRequest validates a kp_ai_* bearer key and model access + limits + solvency.
func (g *Gateway) AuthorizeRequest(ctx context.Context, rawToken, modelName string) (*AuthResult, *GatewayError) {
	key, gErr := g.authenticateKey(ctx, rawToken)
	if gErr != nil {
		return nil, gErr
	}
	modelName = strings.TrimSpace(modelName)
	if modelName == "" {
		return nil, newGatewayError(http.StatusBadRequest, "MODEL_REQUIRED", "model is required", "")
	}
	if len(key.AllowedModels) > 0 && !slices.Contains(key.AllowedModels, modelName) {
		return nil, newGatewayError(http.StatusForbidden, "MODEL_FORBIDDEN",
			fmt.Sprintf("AI key %s is not permitted to access model %q", key.KeyID, modelName), "")
	}
	mod, err := g.Store.GetAIModel(ctx, modelName)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, newGatewayError(http.StatusNotFound, "MODEL_NOT_FOUND", fmt.Sprintf("model %q not found", modelName), "")
		}
		return nil, newGatewayError(http.StatusServiceUnavailable, "STORE_ERROR", err.Error(), "")
	}
	if !mod.Enabled {
		return nil, newGatewayError(http.StatusServiceUnavailable, "MODEL_DISABLED", fmt.Sprintf("model %q is disabled", modelName), "")
	}
	if mod.OwnerWorkspace != "" && mod.OwnerWorkspace != key.Workspace {
		return nil, newGatewayError(http.StatusForbidden, "MODEL_FORBIDDEN",
			fmt.Sprintf("model %q belongs to workspace %q", modelName, mod.OwnerWorkspace), "")
	}
	if gErr := g.Limiter.CheckAdmission(ctx, g.Store, key, mod, g.now()); gErr != nil {
		return nil, gErr
	}
	return &AuthResult{
		Key:         key,
		Model:       mod,
		Workspace:   key.Workspace,
		WalletOwner: key.WalletOwner,
	}, nil
}

func (g *Gateway) authenticateKey(ctx context.Context, rawToken string) (*store.AIAPIKeyRecord, *GatewayError) {
	tok := strings.TrimSpace(rawToken)
	if tok == "" || !strings.HasPrefix(tok, store.AIKeyPrefix) {
		return nil, newGatewayError(http.StatusUnauthorized, "UNAUTHENTICATED", "missing or invalid AI API key (expected kp_ai_...)", "")
	}
	k, err := g.Store.LookupAIAPIKeyByHash(ctx, auth.HashToken(tok))
	if err != nil {
		return nil, newGatewayError(http.StatusUnauthorized, "INVALID_API_KEY", "unknown AI API key", "")
	}
	if k.Revoked {
		return nil, newGatewayError(http.StatusUnauthorized, "API_KEY_REVOKED", "AI API key has been revoked", "")
	}
	if k.ExpiresAt != nil && g.now().After(*k.ExpiresAt) {
		return nil, newGatewayError(http.StatusUnauthorized, "API_KEY_EXPIRED", "AI API key has expired", "")
	}
	return k, nil
}

// Handler returns the OpenAI-compatible router meant to be mounted under /ai/v1.
func (g *Gateway) Handler() http.Handler {
	r := chi.NewRouter()
	r.Get("/models", g.handleListModels)
	r.Post("/chat/completions", func(w http.ResponseWriter, req *http.Request) {
		g.handleProxy(w, req, "chat/completions")
	})
	r.Post("/completions", func(w http.ResponseWriter, req *http.Request) {
		g.handleProxy(w, req, "completions")
	})
	r.Post("/embeddings", func(w http.ResponseWriter, req *http.Request) {
		g.handleProxy(w, req, "embeddings")
	})
	r.Post("/responses", func(w http.ResponseWriter, req *http.Request) {
		g.handleProxy(w, req, "responses")
	})
	return r
}

func extractAIToken(r *http.Request) string {
	if authz := strings.TrimSpace(r.Header.Get("Authorization")); len(authz) > 7 && strings.EqualFold(authz[:7], "Bearer ") {
		return strings.TrimSpace(authz[7:])
	}
	if apiKey := strings.TrimSpace(r.Header.Get("X-Api-Key")); apiKey != "" {
		return apiKey
	}
	return ""
}

func (g *Gateway) handleListModels(w http.ResponseWriter, r *http.Request) {
	key, gErr := g.authenticateKey(r.Context(), extractAIToken(r))
	if gErr != nil {
		writeGatewayErr(w, gErr)
		return
	}
	mods, err := g.Store.ListAIModels(r.Context(), key.Workspace, true)
	if err != nil {
		writeGatewayErr(w, newGatewayError(http.StatusServiceUnavailable, "STORE_ERROR", err.Error(), ""))
		return
	}
	type openAIModel struct {
		ID      string `json:"id"`
		Object  string `json:"object"`
		Created int64  `json:"created"`
		OwnedBy string `json:"owned_by"`
	}
	items := make([]openAIModel, 0, len(mods))
	for _, m := range mods {
		if len(key.AllowedModels) > 0 && !slices.Contains(key.AllowedModels, m.Name) {
			continue
		}
		ownedBy := m.OwnerWorkspace
		if ownedBy == "" {
			ownedBy = "kubeport"
		}
		items = append(items, openAIModel{
			ID:      m.Name,
			Object:  "model",
			Created: m.CreatedAt.Unix(),
			OwnedBy: ownedBy,
		})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"object": "list",
		"data":   items,
	})
}

func (g *Gateway) handleProxy(w http.ResponseWriter, r *http.Request, suffix string) {
	defer func() { _ = r.Body.Close() }()
	rawBody, err := io.ReadAll(io.LimitReader(r.Body, maxRequestBytes+1))
	if err != nil {
		writeGatewayErr(w, newGatewayError(http.StatusBadRequest, "INVALID_BODY", err.Error(), ""))
		return
	}
	if len(rawBody) > maxRequestBytes {
		writeGatewayErr(w, newGatewayError(http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "request body exceeds 16 MiB", ""))
		return
	}
	modelName, stream, promptText, forwardBody, err := ParseRequestMeta(rawBody)
	if err != nil {
		writeGatewayErr(w, newGatewayError(http.StatusBadRequest, "INVALID_JSON", err.Error(), ""))
		return
	}
	authRes, gErr := g.AuthorizeRequest(r.Context(), extractAIToken(r), modelName)
	if gErr != nil {
		writeGatewayErr(w, gErr)
		return
	}

	candidates := g.Router.SelectBackends(authRes.Model, g.now())
	if len(candidates) == 0 {
		writeGatewayErr(w, newGatewayError(http.StatusServiceUnavailable, "NO_BACKEND_AVAILABLE",
			fmt.Sprintf("model %q has no enabled backends", authRes.Model.Name), ""))
		return
	}

	reqID := g.nextRequestID()
	startAt := g.now()

	var (
		chosenBackend store.AIModelBackend
		resp          *http.Response
		lastErr       error
	)
	for i, cand := range candidates {
		payload := RewriteModel(forwardBody, cand.UpstreamModel)
		upstreamURL := buildUpstreamURL(cand.BaseURL, suffix)
		upReq, reqErr := http.NewRequestWithContext(r.Context(), http.MethodPost, upstreamURL, bytes.NewReader(payload))
		if reqErr != nil {
			lastErr = reqErr
			continue
		}
		upReq.Header.Set("Content-Type", "application/json")
		upReq.Header.Set("X-Kubeport-Request-ID", reqID)
		upReq.Header.Set("X-Kubeport-Workspace", authRes.Workspace)
		if cand.APIKey != "" {
			upReq.Header.Set("Authorization", "Bearer "+cand.APIKey)
		}
		if stream {
			upReq.Header.Set("Accept", "text/event-stream")
		}

		tryStart := g.now()
		res, doErr := g.HTTPClient.Do(upReq)
		if doErr != nil {
			lastErr = doErr
			g.Router.RecordOutcome(cand.ID, g.now().Sub(tryStart).Milliseconds(), true, g.now())
			continue
		}
		if shouldFailoverStatus(res.StatusCode) && i < len(candidates)-1 {
			_ = res.Body.Close()
			lastErr = fmt.Errorf("upstream status %d", res.StatusCode)
			g.Router.RecordOutcome(cand.ID, g.now().Sub(tryStart).Milliseconds(), true, g.now())
			continue
		}
		chosenBackend = cand
		resp = res
		break
	}
	if resp == nil {
		msg := "all AI upstream backends failed"
		if lastErr != nil {
			msg = lastErr.Error()
		}
		writeGatewayErr(w, newGatewayError(http.StatusBadGateway, "UPSTREAM_UNAVAILABLE", msg, ""))
		return
	}
	defer func() { _ = resp.Body.Close() }()

	ct := resp.Header.Get("Content-Type")
	isSSE := stream && resp.StatusCode < 400 && strings.Contains(strings.ToLower(ct), "text/event-stream")

	var (
		usage     pricing.TokenUsage
		estimated bool
		ttftMS    int64
	)

	w.Header().Set("X-Kubeport-Request-ID", reqID)
	w.Header().Set("X-Kubeport-Backend-ID", chosenBackend.ID)

	if isSSE {
		if ct != "" {
			w.Header().Set("Content-Type", ct)
		} else {
			w.Header().Set("Content-Type", "text/event-stream")
		}
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(resp.StatusCode)

		u, hasUsage, streamedText, streamErr := StreamSSEAndCapture(w, resp.Body, func() {
			ttftMS = g.now().Sub(startAt).Milliseconds()
		})
		usage = u
		if !hasUsage {
			estimated = true
			usage.PromptTokens = EstimateTokens(promptText)
			usage.CompletionTokens = EstimateTokens(streamedText)
			usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
		}
		if streamErr != nil && !hasUsage && usage.CompletionTokens == 0 {
			usage.CompletionTokens = EstimateTokens(streamedText)
			usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
		}
	} else {
		respBytes, readErr := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
		if readErr != nil {
			g.Router.RecordOutcome(chosenBackend.ID, g.now().Sub(startAt).Milliseconds(), true, g.now())
			writeGatewayErr(w, newGatewayError(http.StatusBadGateway, "UPSTREAM_READ_FAILED", readErr.Error(), ""))
			return
		}
		if resp.StatusCode < 400 {
			if u, ok := ExtractUsageFromJSON(respBytes); ok {
				usage = u
			} else {
				estimated = true
				usage.PromptTokens = EstimateTokens(promptText)
				usage.CompletionTokens = EstimateTokens(string(respBytes))
				usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
			}
		}
		if ct != "" {
			w.Header().Set("Content-Type", ct)
		} else {
			w.Header().Set("Content-Type", "application/json")
		}
		w.Header().Set("X-Kubeport-Prompt-Tokens", strconv.FormatInt(usage.PromptTokens, 10))
		w.Header().Set("X-Kubeport-Completion-Tokens", strconv.FormatInt(usage.CompletionTokens, 10))
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(respBytes)
	}

	latencyMS := g.now().Sub(startAt).Milliseconds()
	g.Router.RecordOutcome(chosenBackend.ID, latencyMS, resp.StatusCode >= 500, g.now())

	cost6dp := "0.000000"
	if resp.StatusCode < 400 {
		if c, err := RateModelTokens(authRes.Model, usage); err == nil {
			cost6dp = c
		}
	}
	g.Limiter.RecordTokens(authRes.Key.KeyID, usage.TotalTokens, cost6dp, g.now())
	g.enqueueUsage(store.AITokenUsageRecord{
		RequestID:         reqID,
		Workspace:         authRes.Workspace,
		WalletOwner:       authRes.WalletOwner,
		KeyID:             authRes.Key.KeyID,
		Model:             authRes.Model.Name,
		BackendID:         chosenBackend.ID,
		Cluster:           chosenBackend.Cluster,
		BillingMode:       authRes.Model.BillingMode,
		Endpoint:          suffix,
		Stream:            stream,
		PromptTokens:      usage.PromptTokens,
		CachedInputTokens: usage.CachedInputTokens,
		CompletionTokens:  usage.CompletionTokens,
		ReasoningTokens:   usage.ReasoningTokens,
		TotalTokens:       usage.TotalTokens,
		Estimated:         estimated,
		CostAmount:        cost6dp,
		Currency:          authRes.Model.Currency,
		StatusCode:        resp.StatusCode,
		LatencyMS:         latencyMS,
		TTFTMS:            ttftMS,
		CreatedAt:         startAt,
	})
}

// RateModelTokens computes the exact 6dp token charge for mod and usage.
// Dedicated and free models always return "0.000000" to prevent double billing against GPU-hours.
func RateModelTokens(mod *store.AIModelRecord, usage pricing.TokenUsage) (string, error) {
	if mod == nil || mod.BillingMode == store.AIBillingModeDedicated || mod.BillingMode == store.AIBillingModeFree {
		return "0.000000", nil
	}
	cost, _, err := pricing.RateTokens(usage, pricing.TokenRates{
		InputPer1M:       mod.InputPricePer1M,
		CachedInputPer1M: mod.CachedInputPricePer1M,
		OutputPer1M:      mod.OutputPricePer1M,
		ReasoningPer1M:   mod.ReasoningPricePer1M,
	})
	return cost, err
}

func buildUpstreamURL(baseURL, suffix string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if strings.HasSuffix(trimmed, "/v1") {
		return trimmed + "/" + suffix
	}
	return trimmed + "/v1/" + suffix
}

func shouldFailoverStatus(code int) bool {
	return code == http.StatusTooManyRequests ||
		code == http.StatusBadGateway ||
		code == http.StatusServiceUnavailable ||
		code == http.StatusGatewayTimeout
}

func writeGatewayErr(w http.ResponseWriter, gErr *GatewayError) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(gErr.Status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"code":    gErr.Code,
		"message": gErr.Message,
		"hint":    gErr.Hint,
		"error": map[string]any{
			"message": gErr.Message,
			"type":    strings.ToLower(gErr.Code),
			"code":    gErr.Code,
		},
	})
}
