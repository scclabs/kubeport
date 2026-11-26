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

package api

import (
	"context"
	"fmt"
	"math/big"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/scclabs/kubeport/kubeport-cloud/pkg/aigateway"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/auth"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/pricing"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/store"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/wallet"
)

func (s *Server) aiGateway() *aigateway.Gateway {
	if s.AIGateway == nil {
		s.AIGateway = aigateway.New(s.Store)
	}
	return s.AIGateway
}

func redactAIModel(m store.AIModelRecord) store.AIModelRecord {
	if len(m.Backends) > 0 {
		backends := make([]store.AIModelBackend, len(m.Backends))
		for i, b := range m.Backends {
			if b.APIKey != "" {
				b.HasAPIKey = true
				b.APIKey = ""
			}
			backends[i] = b
		}
		m.Backends = backends
	}
	return m
}

func redactAIModels(mods []store.AIModelRecord) []store.AIModelRecord {
	out := make([]store.AIModelRecord, len(mods))
	for i, m := range mods {
		out[i] = redactAIModel(m)
	}
	return out
}

func validateOptionalDecimal(field, raw string) error {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	r, err := wallet.Parse(s)
	if err != nil {
		return newAPIError(http.StatusBadRequest, "INVALID_ARGUMENT", fmt.Sprintf("invalid %s: %v", field, err), "")
	}
	if r.Sign() < 0 {
		return newAPIError(http.StatusBadRequest, "INVALID_ARGUMENT", fmt.Sprintf("%s must be non-negative", field), "")
	}
	return nil
}

type listAIModelsInput struct {
	Workspace   string `query:"workspace" doc:"Optional workspace visibility filter"`
	EnabledOnly bool   `query:"enabledOnly" doc:"Return only enabled models"`
}

type listAIModelsOutput struct {
	Body struct {
		Items []store.AIModelRecord `json:"items"`
		Total int                   `json:"total"`
	}
}

type aiModelNameInput struct {
	Name string `path:"name" minLength:"1"`
}

type upsertAIModelInput struct {
	Body struct {
		Name                  string                 `json:"name" minLength:"1"`
		DisplayName           string                 `json:"displayName,omitempty"`
		OwnerWorkspace        string                 `json:"ownerWorkspace,omitempty"`
		BillingMode           string                 `json:"billingMode,omitempty" enum:"token,dedicated,free,"`
		RoutingStrategy       string                 `json:"routingStrategy,omitempty" enum:"weighted,priority,least-latency,"`
		Backends              []store.AIModelBackend `json:"backends"`
		InputPricePer1M       string                 `json:"inputPricePer1M,omitempty"`
		CachedInputPricePer1M string                 `json:"cachedInputPricePer1M,omitempty"`
		OutputPricePer1M      string                 `json:"outputPricePer1M,omitempty"`
		ReasoningPricePer1M   string                 `json:"reasoningPricePer1M,omitempty"`
		Currency              string                 `json:"currency,omitempty"`
		MaxContextTokens      int32                  `json:"maxContextTokens,omitempty"`
		Enabled               *bool                  `json:"enabled,omitempty"`
	}
}

type aiModelOutput struct {
	Body store.AIModelRecord
}

type deleteAIModelOutput struct {
	Body struct {
		Deleted bool   `json:"deleted"`
		Name    string `json:"name"`
	}
}

type listAIKeysInput struct {
	Workspace string `path:"workspace" minLength:"1"`
}

type listAIKeysOutput struct {
	Body struct {
		Items []store.AIAPIKeyRecord `json:"items"`
		Total int                    `json:"total"`
	}
}

type createAIKeyInput struct {
	Workspace string `path:"workspace" minLength:"1"`
	Body      struct {
		Name          string   `json:"name,omitempty"`
		WalletOwner   string   `json:"walletOwner,omitempty"`
		AllowedModels []string `json:"allowedModels,omitempty"`
		RPMLimit      int64    `json:"rpmLimit,omitempty"`
		TPMLimit      int64    `json:"tpmLimit,omitempty"`
		MonthlyBudget string   `json:"monthlyBudget,omitempty"`
		ExpiresAt     string   `json:"expiresAt,omitempty" doc:"Optional RFC3339 expiration timestamp"`
	}
}

type createAIKeyOutput struct {
	Body struct {
		store.AIAPIKeyRecord
		Token string `json:"token"`
	}
}

type revokeAIKeyInput struct {
	Workspace string `path:"workspace" minLength:"1"`
	KeyID     string `path:"keyId" minLength:"1"`
}

type revokeAIKeyOutput struct {
	Body struct {
		Revoked   bool   `json:"revoked"`
		Workspace string `json:"workspace"`
		KeyID     string `json:"keyId"`
	}
}

type workspaceAIUsageInput struct {
	Workspace   string `path:"workspace" minLength:"1"`
	WalletOwner string `query:"walletOwner"`
	KeyID       string `query:"keyId"`
	Model       string `query:"model"`
	From        string `query:"from"`
	To          string `query:"to"`
	Limit       int    `query:"limit"`
}

type globalAIUsageInput struct {
	Workspace   string `query:"workspace"`
	WalletOwner string `query:"walletOwner"`
	KeyID       string `query:"keyId"`
	Model       string `query:"model"`
	From        string `query:"from"`
	To          string `query:"to"`
	Limit       int    `query:"limit"`
}

type aiUsageSummary struct {
	TotalRequests     int    `json:"totalRequests"`
	PromptTokens      int64  `json:"promptTokens"`
	CachedInputTokens int64  `json:"cachedInputTokens"`
	CompletionTokens  int64  `json:"completionTokens"`
	ReasoningTokens   int64  `json:"reasoningTokens"`
	TotalTokens       int64  `json:"totalTokens"`
	TotalCost         string `json:"totalCost"`
	Currency          string `json:"currency"`
}

type aiUsageOutput struct {
	Body struct {
		Workspace   string                     `json:"workspace,omitempty"`
		Summary     aiUsageSummary             `json:"summary"`
		Items       []store.AITokenUsageRecord `json:"items"`
		Settlements []store.AITokenSettlement  `json:"settlements,omitempty"`
		Total       int                        `json:"total"`
	}
}

type ingestAIUsageItem struct {
	RequestID         string    `json:"requestId,omitempty"`
	Workspace         string    `json:"workspace"`
	WalletOwner       string    `json:"walletOwner,omitempty"`
	KeyID             string    `json:"keyId,omitempty"`
	Model             string    `json:"model"`
	BackendID         string    `json:"backendId,omitempty"`
	Cluster           string    `json:"cluster,omitempty"`
	BillingMode       string    `json:"billingMode,omitempty"`
	Endpoint          string    `json:"endpoint,omitempty"`
	Stream            bool      `json:"stream,omitempty"`
	PromptTokens      int64     `json:"promptTokens,omitempty"`
	CachedInputTokens int64     `json:"cachedInputTokens,omitempty"`
	CompletionTokens  int64     `json:"completionTokens,omitempty"`
	ReasoningTokens   int64     `json:"reasoningTokens,omitempty"`
	TotalTokens       int64     `json:"totalTokens,omitempty"`
	Estimated         bool      `json:"estimated,omitempty"`
	CostAmount        string    `json:"costAmount,omitempty"`
	Currency          string    `json:"currency,omitempty"`
	StatusCode        int       `json:"statusCode,omitempty"`
	LatencyMS         int64     `json:"latencyMs,omitempty"`
	TTFTMS            int64     `json:"ttftMs,omitempty"`
	CreatedAt         time.Time `json:"createdAt,omitempty"`
}

type ingestAIUsageInput struct {
	Body struct {
		Records []ingestAIUsageItem `json:"records"`
	}
}

type ingestAIUsageOutput struct {
	Body struct {
		Submitted int `json:"submitted"`
		Ingested  int `json:"ingested"`
	}
}

type settleAIBillingInput struct {
	Body struct {
		Force bool `json:"force,omitempty"`
	}
}

type settleAIBillingOutput struct {
	Body struct {
		Settlements []store.AITokenSettlement `json:"settlements"`
		Total       int                       `json:"total"`
	}
}

type extAuthzInput struct {
	Authorization string `header:"Authorization"`
	XApiKey       string `header:"X-Api-Key"`
	XAIModel      string `header:"X-AI-Model"`
	Body          struct {
		Token string `json:"token,omitempty"`
		Model string `json:"model,omitempty"`
	}
}

type extAuthzOutput struct {
	Body struct {
		Allowed       bool   `json:"allowed"`
		Workspace     string `json:"workspace"`
		WalletOwner   string `json:"walletOwner,omitempty"`
		KeyID         string `json:"keyId"`
		Model         string `json:"model"`
		BillingMode   string `json:"billingMode"`
		UpstreamModel string `json:"upstreamModel,omitempty"`
	}
}

func (s *Server) registerAIGatewayRoutes(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "listAIModels",
		Method:      http.MethodGet,
		Path:        "/v1/ai/models",
		Summary:     "List AI Gateway models and token pricing visible to the caller",
		Tags:        []string{"AI Gateway"},
	}, func(ctx context.Context, in *listAIModelsInput) (*listAIModelsOutput, error) {
		p, err := requireAuth(ctx)
		if err != nil {
			return nil, err
		}
		ws := strings.TrimSpace(in.Workspace)
		if ws != "" {
			if err := p.Authorize(ws); err != nil {
				return nil, newAPIError(http.StatusForbidden, "PERMISSION_DENIED", err.Error(), "")
			}
		}
		mods, err := s.Store.ListAIModels(ctx, ws, in.EnabledOnly)
		if err != nil {
			return nil, mapStoreError(err)
		}
		if ws == "" && !p.PlatformAdmin {
			filtered := mods[:0]
			for _, m := range mods {
				if m.OwnerWorkspace == "" || slices.Contains(p.Workspaces, m.OwnerWorkspace) {
					filtered = append(filtered, m)
				}
			}
			mods = filtered
		}
		mods = redactAIModels(mods)
		return &listAIModelsOutput{Body: struct {
			Items []store.AIModelRecord `json:"items"`
			Total int                   `json:"total"`
		}{Items: mods, Total: len(mods)}}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "upsertAIModel",
		Method:      http.MethodPost,
		Path:        "/v1/ai/models",
		Summary:     "Create or update an AI Gateway model configuration and token rates (platform_admin)",
		Tags:        []string{"AI Gateway"},
	}, func(ctx context.Context, in *upsertAIModelInput) (*aiModelOutput, error) {
		if _, err := requireAdmin(ctx); err != nil {
			return nil, err
		}
		name := strings.TrimSpace(in.Body.Name)
		if name == "" {
			return nil, newAPIError(http.StatusBadRequest, "INVALID_ARGUMENT", "model name is required", "")
		}
		for _, pair := range [][2]string{
			{"inputPricePer1M", in.Body.InputPricePer1M},
			{"cachedInputPricePer1M", in.Body.CachedInputPricePer1M},
			{"outputPricePer1M", in.Body.OutputPricePer1M},
			{"reasoningPricePer1M", in.Body.ReasoningPricePer1M},
		} {
			if err := validateOptionalDecimal(pair[0], pair[1]); err != nil {
				return nil, err
			}
		}
		if len(in.Body.Backends) == 0 {
			return nil, newAPIError(http.StatusBadRequest, "INVALID_ARGUMENT", "at least one backend is required", "")
		}
		for i, b := range in.Body.Backends {
			if strings.TrimSpace(b.BaseURL) == "" {
				return nil, newAPIError(http.StatusBadRequest, "INVALID_ARGUMENT", fmt.Sprintf("backends[%d].baseUrl is required", i), "")
			}
		}
		enabled := true
		if in.Body.Enabled != nil {
			enabled = *in.Body.Enabled
		}
		mod, err := s.Store.UpsertAIModel(ctx, store.AIModelRecord{
			Name:                  name,
			DisplayName:           strings.TrimSpace(in.Body.DisplayName),
			OwnerWorkspace:        strings.TrimSpace(in.Body.OwnerWorkspace),
			BillingMode:           strings.TrimSpace(in.Body.BillingMode),
			RoutingStrategy:       strings.TrimSpace(in.Body.RoutingStrategy),
			Backends:              in.Body.Backends,
			InputPricePer1M:       strings.TrimSpace(in.Body.InputPricePer1M),
			CachedInputPricePer1M: strings.TrimSpace(in.Body.CachedInputPricePer1M),
			OutputPricePer1M:      strings.TrimSpace(in.Body.OutputPricePer1M),
			ReasoningPricePer1M:   strings.TrimSpace(in.Body.ReasoningPricePer1M),
			Currency:              firstNonEmpty(in.Body.Currency, "CNY"),
			MaxContextTokens:      in.Body.MaxContextTokens,
			Enabled:               enabled,
		})
		if err != nil {
			return nil, mapStoreError(err)
		}
		return &aiModelOutput{Body: redactAIModel(*mod)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "getAIModel",
		Method:      http.MethodGet,
		Path:        "/v1/ai/models/{name}",
		Summary:     "Read a single AI Gateway model configuration",
		Tags:        []string{"AI Gateway"},
	}, func(ctx context.Context, in *aiModelNameInput) (*aiModelOutput, error) {
		p, err := requireAuth(ctx)
		if err != nil {
			return nil, err
		}
		mod, err := s.Store.GetAIModel(ctx, strings.TrimSpace(in.Name))
		if err != nil {
			return nil, mapStoreError(err)
		}
		if mod.OwnerWorkspace != "" {
			if err := p.Authorize(mod.OwnerWorkspace); err != nil {
				return nil, newAPIError(http.StatusForbidden, "PERMISSION_DENIED", err.Error(), "")
			}
		}
		return &aiModelOutput{Body: redactAIModel(*mod)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "deleteAIModel",
		Method:      http.MethodDelete,
		Path:        "/v1/ai/models/{name}",
		Summary:     "Delete an AI Gateway model configuration (platform_admin)",
		Tags:        []string{"AI Gateway"},
	}, func(ctx context.Context, in *aiModelNameInput) (*deleteAIModelOutput, error) {
		if _, err := requireAdmin(ctx); err != nil {
			return nil, err
		}
		name := strings.TrimSpace(in.Name)
		if err := s.Store.DeleteAIModel(ctx, name); err != nil {
			return nil, mapStoreError(err)
		}
		out := &deleteAIModelOutput{}
		out.Body.Deleted = true
		out.Body.Name = name
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "listWorkspaceAIKeys",
		Method:      http.MethodGet,
		Path:        "/v1/workspaces/{workspace}/ai/keys",
		Summary:     "List AI Gateway API keys issued for a workspace",
		Tags:        []string{"AI Gateway"},
	}, func(ctx context.Context, in *listAIKeysInput) (*listAIKeysOutput, error) {
		if _, err := requireWorkspace(ctx, in.Workspace); err != nil {
			return nil, err
		}
		items, err := s.Store.ListAIAPIKeys(ctx, in.Workspace)
		if err != nil {
			return nil, mapStoreError(err)
		}
		return &listAIKeysOutput{Body: struct {
			Items []store.AIAPIKeyRecord `json:"items"`
			Total int                    `json:"total"`
		}{Items: items, Total: len(items)}}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "createWorkspaceAIKey",
		Method:      http.MethodPost,
		Path:        "/v1/workspaces/{workspace}/ai/keys",
		Summary:     "Issue a workspace-scoped OpenAI AI Gateway API key (kp_ai_...)",
		Tags:        []string{"AI Gateway"},
	}, func(ctx context.Context, in *createAIKeyInput) (*createAIKeyOutput, error) {
		p, err := requireWorkspace(ctx, in.Workspace)
		if err != nil {
			return nil, err
		}
		owner := strings.TrimSpace(in.Body.WalletOwner)
		if owner != "" && !p.PlatformAdmin && owner != p.Username {
			return nil, newAPIError(http.StatusForbidden, "PERMISSION_DENIED", "only platform_admin may bind keys to another member sub-wallet", "")
		}
		if err := validateOptionalDecimal("monthlyBudget", in.Body.MonthlyBudget); err != nil {
			return nil, err
		}
		expiresAt, err := parseOptionalTime(in.Body.ExpiresAt)
		if err != nil {
			return nil, newAPIError(http.StatusBadRequest, "INVALID_ARGUMENT", "invalid expiresAt timestamp (use RFC3339)", "")
		}
		plain, hash, err := auth.RandomToken(store.AIKeyPrefix)
		if err != nil {
			return nil, newAPIError(http.StatusInternalServerError, "INTERNAL_ERROR", err.Error(), "")
		}
		keyID := "aikey-" + hash[:12]
		prefix := plain[:min(14, len(plain))]
		now := time.Now().UTC()
		rec := store.AIAPIKeyRecord{
			KeyID:         keyID,
			Name:          firstNonEmpty(in.Body.Name, keyID),
			Prefix:        prefix,
			TokenHash:     hash,
			Workspace:     in.Workspace,
			WalletOwner:   owner,
			CreatedBy:     p.Username,
			AllowedModels: slices.Clone(in.Body.AllowedModels),
			RPMLimit:      in.Body.RPMLimit,
			TPMLimit:      in.Body.TPMLimit,
			MonthlyBudget: strings.TrimSpace(in.Body.MonthlyBudget),
			ExpiresAt:     expiresAt,
			CreatedAt:     now,
			UpdatedAt:     now,
		}
		if err := s.Store.CreateAIAPIKey(ctx, rec); err != nil {
			return nil, mapStoreError(err)
		}
		out := &createAIKeyOutput{}
		out.Body.AIAPIKeyRecord = rec
		out.Body.Token = plain
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "revokeWorkspaceAIKey",
		Method:      http.MethodPost,
		Path:        "/v1/workspaces/{workspace}/ai/keys/{keyId}:revoke",
		Summary:     "Revoke an AI Gateway API key",
		Tags:        []string{"AI Gateway"},
	}, func(ctx context.Context, in *revokeAIKeyInput) (*revokeAIKeyOutput, error) {
		if _, err := requireWorkspace(ctx, in.Workspace); err != nil {
			return nil, err
		}
		if err := s.Store.RevokeAIAPIKey(ctx, in.Workspace, in.KeyID); err != nil {
			return nil, mapStoreError(err)
		}
		out := &revokeAIKeyOutput{}
		out.Body.Revoked = true
		out.Body.Workspace = in.Workspace
		out.Body.KeyID = in.KeyID
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "getWorkspaceAIUsage",
		Method:      http.MethodGet,
		Path:        "/v1/workspaces/{workspace}/ai/usage",
		Summary:     "Query AI Gateway token usage and settlement history for a workspace",
		Tags:        []string{"AI Gateway"},
	}, func(ctx context.Context, in *workspaceAIUsageInput) (*aiUsageOutput, error) {
		if _, err := requireWorkspace(ctx, in.Workspace); err != nil {
			return nil, err
		}
		return s.queryAIUsage(ctx, in.Workspace, in.WalletOwner, in.KeyID, in.Model, in.From, in.To, in.Limit)
	})

	huma.Register(api, huma.Operation{
		OperationID: "listGlobalAIUsage",
		Method:      http.MethodGet,
		Path:        "/v1/ai/usage",
		Summary:     "Query AI Gateway token usage across workspaces (platform_admin)",
		Tags:        []string{"AI Gateway"},
	}, func(ctx context.Context, in *globalAIUsageInput) (*aiUsageOutput, error) {
		if _, err := requireAdmin(ctx); err != nil {
			return nil, err
		}
		return s.queryAIUsage(ctx, in.Workspace, in.WalletOwner, in.KeyID, in.Model, in.From, in.To, in.Limit)
	})

	huma.Register(api, huma.Operation{
		OperationID: "ingestAIUsage",
		Method:      http.MethodPost,
		Path:        "/v1/ai/usage:ingest",
		Summary:     "Ingest AI token usage records from external gateways or collectors (platform_admin)",
		Tags:        []string{"AI Gateway"},
	}, func(ctx context.Context, in *ingestAIUsageInput) (*ingestAIUsageOutput, error) {
		if _, err := requireAdmin(ctx); err != nil {
			return nil, err
		}
		if len(in.Body.Records) == 0 {
			return nil, newAPIError(http.StatusBadRequest, "INVALID_ARGUMENT", "records must not be empty", "")
		}
		now := time.Now().UTC()
		recs := make([]store.AITokenUsageRecord, 0, len(in.Body.Records))
		for i, item := range in.Body.Records {
			ws := strings.TrimSpace(item.Workspace)
			modName := strings.TrimSpace(item.Model)
			if ws == "" || modName == "" {
				return nil, newAPIError(http.StatusBadRequest, "INVALID_ARGUMENT", fmt.Sprintf("records[%d]: workspace and model are required", i), "")
			}
			reqID := firstNonEmpty(item.RequestID, randomEntryID("aiing"))
			billingMode := strings.TrimSpace(item.BillingMode)
			currency := strings.TrimSpace(item.Currency)
			cost := strings.TrimSpace(item.CostAmount)

			var mod *store.AIModelRecord
			if m, err := s.Store.GetAIModel(ctx, modName); err == nil {
				mod = m
				if billingMode == "" {
					billingMode = m.BillingMode
				}
				if currency == "" {
					currency = m.Currency
				}
			}
			if cost == "" {
				if mod == nil {
					return nil, newAPIError(http.StatusBadRequest, "INVALID_ARGUMENT", fmt.Sprintf("records[%d]: costAmount is required when model %q is unknown", i, modName), "")
				}
				rated, err := aigateway.RateModelTokens(mod, pricing.TokenUsage{
					PromptTokens:      item.PromptTokens,
					CachedInputTokens: item.CachedInputTokens,
					CompletionTokens:  item.CompletionTokens,
					ReasoningTokens:   item.ReasoningTokens,
					TotalTokens:       item.TotalTokens,
				})
				if err != nil {
					return nil, newAPIError(http.StatusBadRequest, "INVALID_ARGUMENT", fmt.Sprintf("records[%d]: rate tokens: %v", i, err), "")
				}
				cost = rated
			} else if err := validateOptionalDecimal("costAmount", cost); err != nil {
				return nil, err
			}
			totalTokens := item.TotalTokens
			if totalTokens == 0 {
				totalTokens = item.PromptTokens + item.CompletionTokens
			}
			statusCode := item.StatusCode
			if statusCode == 0 {
				statusCode = http.StatusOK
			}
			createdAt := item.CreatedAt
			if createdAt.IsZero() {
				createdAt = now
			}
			recs = append(recs, store.AITokenUsageRecord{
				RequestID:         reqID,
				Workspace:         ws,
				WalletOwner:       strings.TrimSpace(item.WalletOwner),
				KeyID:             strings.TrimSpace(item.KeyID),
				Model:             modName,
				BackendID:         strings.TrimSpace(item.BackendID),
				Cluster:           strings.TrimSpace(item.Cluster),
				BillingMode:       firstNonEmpty(billingMode, store.AIBillingModeToken),
				Endpoint:          firstNonEmpty(item.Endpoint, "chat/completions"),
				Stream:            item.Stream,
				PromptTokens:      item.PromptTokens,
				CachedInputTokens: item.CachedInputTokens,
				CompletionTokens:  item.CompletionTokens,
				ReasoningTokens:   item.ReasoningTokens,
				TotalTokens:       totalTokens,
				Estimated:         item.Estimated,
				CostAmount:        cost,
				Currency:          strings.ToUpper(firstNonEmpty(currency, "CNY")),
				StatusCode:        statusCode,
				LatencyMS:         item.LatencyMS,
				TTFTMS:            item.TTFTMS,
				CreatedAt:         createdAt,
			})
		}
		ingested, err := s.Store.RecordAITokenUsageBatch(ctx, recs)
		if err != nil {
			return nil, mapStoreError(err)
		}
		out := &ingestAIUsageOutput{}
		out.Body.Submitted = len(recs)
		out.Body.Ingested = ingested
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "settleAIBilling",
		Method:      http.MethodPost,
		Path:        "/v1/ai/billing:settle",
		Summary:     "Settle pending AI token charges against workspace wallets (platform_admin)",
		Tags:        []string{"AI Gateway"},
	}, func(ctx context.Context, in *settleAIBillingInput) (*settleAIBillingOutput, error) {
		if _, err := requireAdmin(ctx); err != nil {
			return nil, err
		}
		if err := s.aiGateway().Flush(ctx); err != nil {
			return nil, mapStoreError(err)
		}
		settlements, err := s.Store.SettlePendingTokenUsage(ctx, in.Body.Force, time.Now().UTC())
		if err != nil {
			return nil, mapStoreError(err)
		}
		for _, st := range settlements {
			s.aiGateway().InvalidateWalletCache(st.Workspace, st.WalletOwner)
			if st.WalletOwner == "" {
				if w, wErr := s.Store.GetWallet(ctx, st.Workspace, ""); wErr == nil {
					s.syncWorkspaceWalletSuspension(ctx, st.Workspace, w)
				}
			}
		}
		out := &settleAIBillingOutput{}
		out.Body.Settlements = settlements
		out.Body.Total = len(settlements)
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "aiExtAuthz",
		Method:      http.MethodPost,
		Path:        "/v1/ai/ext-authz",
		Summary:     "External authorization check for Envoy AI Gateway kp_ai_* credentials",
		Tags:        []string{"AI Gateway"},
	}, func(ctx context.Context, in *extAuthzInput) (*extAuthzOutput, error) {
		rawTok := strings.TrimSpace(in.Body.Token)
		if rawTok == "" && len(in.Authorization) > 7 && strings.EqualFold(in.Authorization[:7], "Bearer ") {
			rawTok = strings.TrimSpace(in.Authorization[7:])
		}
		if rawTok == "" {
			rawTok = strings.TrimSpace(in.XApiKey)
		}
		modelName := firstNonEmpty(in.Body.Model, in.XAIModel)
		authRes, gErr := s.aiGateway().AuthorizeRequest(ctx, rawTok, modelName)
		if gErr != nil {
			return nil, newAPIError(gErr.Status, gErr.Code, gErr.Message, gErr.Hint)
		}
		upstreamModel := ""
		for _, b := range authRes.Model.Backends {
			if b.Enabled {
				upstreamModel = b.UpstreamModel
				break
			}
		}
		out := &extAuthzOutput{}
		out.Body.Allowed = true
		out.Body.Workspace = authRes.Workspace
		out.Body.WalletOwner = authRes.WalletOwner
		out.Body.KeyID = authRes.Key.KeyID
		out.Body.Model = authRes.Model.Name
		out.Body.BillingMode = authRes.Model.BillingMode
		out.Body.UpstreamModel = upstreamModel
		return out, nil
	})
}

func (s *Server) queryAIUsage(
	ctx context.Context,
	workspace, owner, keyID, model, fromStr, toStr string,
	limit int,
) (*aiUsageOutput, error) {
	from, err := parseOptionalTime(fromStr)
	if err != nil {
		return nil, newAPIError(http.StatusBadRequest, "INVALID_ARGUMENT", "invalid from timestamp (use RFC3339)", "")
	}
	to, err := parseOptionalTime(toStr)
	if err != nil {
		return nil, newAPIError(http.StatusBadRequest, "INVALID_ARGUMENT", "invalid to timestamp (use RFC3339)", "")
	}
	if limit <= 0 {
		limit = 200
	}
	ws := strings.TrimSpace(workspace)
	recs, err := s.Store.ListAITokenUsage(ctx, store.AITokenUsageFilter{
		Workspace:   ws,
		WalletOwner: strings.TrimSpace(owner),
		KeyID:       strings.TrimSpace(keyID),
		Model:       strings.TrimSpace(model),
		From:        from,
		To:          to,
		Limit:       limit,
	})
	if err != nil {
		return nil, mapStoreError(err)
	}
	settlements, err := s.Store.ListAITokenSettlements(ctx, ws, 50)
	if err != nil {
		return nil, mapStoreError(err)
	}

	var sum aiUsageSummary
	sum.TotalRequests = len(recs)
	costRat := new(big.Rat)
	for _, r := range recs {
		sum.PromptTokens += r.PromptTokens
		sum.CachedInputTokens += r.CachedInputTokens
		sum.CompletionTokens += r.CompletionTokens
		sum.ReasoningTokens += r.ReasoningTokens
		sum.TotalTokens += r.TotalTokens
		if sum.Currency == "" && r.Currency != "" {
			sum.Currency = r.Currency
		}
		if r.CostAmount != "" {
			if parsed, pErr := wallet.Parse(r.CostAmount); pErr == nil {
				costRat.Add(costRat, parsed)
			}
		}
	}
	if sum.Currency == "" {
		sum.Currency = "CNY"
	}
	sum.TotalCost = pricing.FormatRat6(costRat)

	out := &aiUsageOutput{}
	out.Body.Workspace = ws
	out.Body.Summary = sum
	out.Body.Items = recs
	out.Body.Settlements = settlements
	out.Body.Total = len(recs)
	return out, nil
}
