# AI Gateway & Token-Level Metering / Billing (`kubeport-cloud`)

`kubeport-cloud` embeds an OpenAI-compatible AI Gateway (`/ai/v1/*`) paired with exact rational Token rating, RPM/TPM/budget rate limiting, asynchronous batched wallet settlement, and Web Console management (`#/aigateway`). Per-request Token records are stored in PostgreSQL (`ai_token_usage`, `ai_token_settlements`), keeping cluster-level Kubernetes `UsageRecord` CRDs strictly scoped to low-frequency physical resources.

## Architecture Overview

1. **Data Plane (`/ai/v1/*`, `/api/ai/v1/*`)**:
   - Endpoints: `GET /ai/v1/models`, `POST /ai/v1/chat/completions`, `POST /ai/v1/completions`, `POST /ai/v1/embeddings`, `POST /ai/v1/responses`.
   - Authentication: workspace-scoped `kp_ai_*` API keys (`Authorization: Bearer kp_ai_...` or `X-Api-Key`), optionally bound to a member sub-wallet (`walletOwner`), model allowlist (`allowedModels`), RPM/TPM sliding windows, and monthly spending caps (`monthlyBudget`).
   - Solvency Check without DB Locks: pre-flight admission checks workspace/sub-wallet solvency through a 2-second TTL cache (immediately invalidated on wallet mutations/transfers/settlements).
   - Multi-Backend Routing & Failover: supports `weighted`, `priority` tiers, and `least-latency` (integer EWMA latency) with automatic health cooldown (3 failures -> 10s cooldown) and retryable status failover (`429`, `502`, `503`, `504`).
   - Streaming & Fallback Metering: injects `stream_options.include_usage: true` on SSE requests, parses OpenAI Chat & Responses `usage` JSON/SSE frames without buffering full SSE streams, tracks TTFT/latency, and falls back to CJK-aware byte/char estimation (`estimated: true`) when an upstream drops or omits usage.

2. **Exact Token Rating & Asynchronous Wallet Settlement**:
   - `pkg/pricing/token.go`: multi-tier rating (`inputPricePer1M`, `cachedInputPricePer1M`, `outputPricePer1M`, `reasoningPricePer1M`) using exact `math/big.Rat` rational arithmetic to 6 decimal places (`"0.001250"`).
   - **No Double-Billing**: models configured with `billingMode: "dedicated"` or `"free"` always rate `"0.000000"` so dedicated GPU rentals (`gpu-hour`) are never double-charged per token.
   - **Sub-Cent Batched Settlement**: the background `Reconciler.ReconcileAITokenBilling` pass (and `POST /v1/ai/billing:settle`) aggregates unsettled positive rows until the total reaches at least `0.01` (or `force=true`), debits the wallet transactionally with idempotency key `ai-tokens:<batchId>`, marks rows settled, invalidates the gateway wallet cache, and triggers workspace suspension if the main workspace wallet hits zero.

3. **Control Plane & Cluster Integration (`/v1/ai/*`)**:
   - Model catalog & rate cards: `GET/POST /v1/ai/models`, `GET/DELETE /v1/ai/models/{name}` (upstream backend `apiKey` values are redacted to `hasApiKey: true` on all responses).
   - Workspace keys: `GET/POST /v1/workspaces/{workspace}/ai/keys`, `POST /v1/workspaces/{workspace}/ai/keys/{keyId}:revoke`.
   - Usage & settlements: `GET /v1/workspaces/{workspace}/ai/usage`, `GET /v1/ai/usage`.
   - External cluster Envoy AI Gateway hooks:
     - `POST /v1/ai/ext-authz`: validates `kp_ai_*` key, model ACL, RPM/TPM, monthly budget, and wallet solvency, returning resolved `upstreamModel` and `billingMode`.
     - `POST /v1/ai/usage:ingest`: idempotent batch ingestion (`requestId`) for cluster-side gateways/collectors, auto-rating with `RateModelTokens` when `costAmount` is omitted.
