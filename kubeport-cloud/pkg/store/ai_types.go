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

package store

import "time"

// AI Gateway billing and routing modes.
const (
	AIBillingModeToken     = "token"
	AIBillingModeDedicated = "dedicated"
	AIBillingModeFree      = "free"

	AIRoutingWeighted     = "weighted"
	AIRoutingPriority     = "priority"
	AIRoutingLeastLatency = "least-latency"

	AIKeyPrefix = "kp_ai_"
)

// AIModelBackend describes one upstream serving backend (InferService, cluster gateway, or external LLM API).
type AIModelBackend struct {
	ID            string `json:"id"`
	Provider      string `json:"provider,omitempty"`      // cluster | inferservice | openai | anthropic
	BaseURL       string `json:"baseUrl"`                 // e.g. http://qwen.team-a.svc:8000 or https://api.openai.com
	Cluster       string `json:"cluster,omitempty"`       // optional cluster label
	Namespace     string `json:"namespace,omitempty"`     // optional workspace namespace
	ServiceName   string `json:"serviceName,omitempty"`   // optional InferService/Service name
	UpstreamModel string `json:"upstreamModel,omitempty"` // optional upstream model override
	APIKey        string `json:"apiKey,omitempty"`        // optional upstream bearer key (redacted on API responses)
	HasAPIKey     bool   `json:"hasApiKey,omitempty"`     // true when upstream apiKey is configured
	Weight        int32  `json:"weight,omitempty"`        // relative weight within same Priority tier
	Priority      int32  `json:"priority,omitempty"`      // lower comes first (0 primary, 1+ fallback)
	Enabled       bool   `json:"enabled"`
}

// AIModelRecord configures one routed AI model, its backends, and 1M-token prices.
type AIModelRecord struct {
	Name                  string           `json:"name"`
	DisplayName           string           `json:"displayName,omitempty"`
	OwnerWorkspace        string           `json:"ownerWorkspace,omitempty"` // non-empty scopes dedicated model to that workspace
	BillingMode           string           `json:"billingMode"`              // token | dedicated | free
	RoutingStrategy       string           `json:"routingStrategy"`          // weighted | priority | least-latency
	Backends              []AIModelBackend `json:"backends"`
	InputPricePer1M       string           `json:"inputPricePer1M,omitempty"`
	CachedInputPricePer1M string           `json:"cachedInputPricePer1M,omitempty"`
	OutputPricePer1M      string           `json:"outputPricePer1M,omitempty"`
	ReasoningPricePer1M   string           `json:"reasoningPricePer1M,omitempty"`
	Currency              string           `json:"currency"`
	MaxContextTokens      int32            `json:"maxContextTokens,omitempty"`
	Enabled               bool             `json:"enabled"`
	CreatedAt             time.Time        `json:"createdAt"`
	UpdatedAt             time.Time        `json:"updatedAt"`
}

// AIAPIKeyRecord is a workspace-scoped credential (`kp_ai_...`) for AI Gateway calls.
type AIAPIKeyRecord struct {
	KeyID         string     `json:"keyId"`
	Name          string     `json:"name,omitempty"`
	Prefix        string     `json:"prefix"`
	TokenHash     string     `json:"-"`
	Workspace     string     `json:"workspace"`
	WalletOwner   string     `json:"walletOwner,omitempty"` // empty -> workspace main wallet; username -> member sub-wallet
	CreatedBy     string     `json:"createdBy,omitempty"`
	AllowedModels []string   `json:"allowedModels,omitempty"`
	RPMLimit      int64      `json:"rpmLimit,omitempty"`
	TPMLimit      int64      `json:"tpmLimit,omitempty"`
	MonthlyBudget string     `json:"monthlyBudget,omitempty"`
	ExpiresAt     *time.Time `json:"expiresAt,omitempty"`
	Revoked       bool       `json:"revoked,omitempty"`
	CreatedAt     time.Time  `json:"createdAt"`
	UpdatedAt     time.Time  `json:"updatedAt"`
}

// AITokenUsageRecord stores one immutable LLM request's token consumption and 6dp cost.
type AITokenUsageRecord struct {
	RequestID         string    `json:"requestId"`
	Workspace         string    `json:"workspace"`
	WalletOwner       string    `json:"walletOwner,omitempty"`
	KeyID             string    `json:"keyId,omitempty"`
	Model             string    `json:"model"`
	BackendID         string    `json:"backendId,omitempty"`
	Cluster           string    `json:"cluster,omitempty"`
	BillingMode       string    `json:"billingMode"`
	Endpoint          string    `json:"endpoint,omitempty"`
	Stream            bool      `json:"stream,omitempty"`
	PromptTokens      int64     `json:"promptTokens"`
	CachedInputTokens int64     `json:"cachedInputTokens"`
	CompletionTokens  int64     `json:"completionTokens"`
	ReasoningTokens   int64     `json:"reasoningTokens"`
	TotalTokens       int64     `json:"totalTokens"`
	Estimated         bool      `json:"estimated,omitempty"`
	CostAmount        string    `json:"costAmount"` // 6 decimal places, e.g. "0.001250"
	Currency          string    `json:"currency"`
	StatusCode        int       `json:"statusCode"`
	LatencyMS         int64     `json:"latencyMs"`
	TTFTMS            int64     `json:"ttftMs,omitempty"`
	SettlementBatchID string    `json:"settlementBatchId,omitempty"`
	CreatedAt         time.Time `json:"createdAt"`
}

// AITokenSettlement records one batched wallet debit covering settled token usage rows.
type AITokenSettlement struct {
	BatchID           string    `json:"batchId"`
	Workspace         string    `json:"workspace"`
	WalletOwner       string    `json:"walletOwner,omitempty"`
	Currency          string    `json:"currency"`
	RequestCount      int       `json:"requestCount"`
	PromptTokens      int64     `json:"promptTokens"`
	CachedInputTokens int64     `json:"cachedInputTokens"`
	CompletionTokens  int64     `json:"completionTokens"`
	ReasoningTokens   int64     `json:"reasoningTokens"`
	TotalTokens       int64     `json:"totalTokens"`
	Amount            string    `json:"amount"` // 2dp wallet debit amount
	WalletTxID        string    `json:"walletTxId,omitempty"`
	SettledAt         time.Time `json:"settledAt"`
}

// AITokenUsageFilter scopes usage queries.
type AITokenUsageFilter struct {
	Workspace   string
	WalletOwner string
	KeyID       string
	Model       string
	From        *time.Time
	To          *time.Time
	Limit       int
}
