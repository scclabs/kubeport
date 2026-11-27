# kubeport-cloud — Agent Guide

`kubeport-cloud` is the independent multi-cluster commercial, IAM, billing, and Web Console
control plane built on top of single-cluster `kubeport`.
Module path: `github.com/scclabs/kubeport/kubeport-cloud` (nested Go module under `kubeport`).

## Architectural Isolation Rules

1. **Strict upward-only CRD contract dependency.**
   `kubeport-cloud` may import `github.com/scclabs/kubeport/apis/...` (for shared CRD structs such as
   `InstanceType` and `ResourcePool`) and **MUST NOT** import root `modules/*`, `apiserver/`, or root `pkg/*`.
   All runtime interaction with downstream Kubernetes clusters goes strictly over HTTP/HTTPS REST against
   each cluster's stateless `kp-apiserver`.
2. **Never mirror Kubernetes workload state into PostgreSQL.**
   Only commercial and federated state lives in PG (`clusters`, `users`, `api_keys`, `wallets`,
   `wallet_transactions`, `pricing_rules`, `pool_orders`, `outbox_events`, `metering_cursors`,
   `raw_usage_records`, `billing_charges`, `workspace_suspensions`, `ai_models`, `ai_api_keys`,
   `ai_token_usage`, `ai_token_settlements`). Live `DevBox`, `TrainJob`, `InferService`,
   `ResourcePool`, and `Workspace` objects remain SSOT inside each cluster's Kubernetes API
   server and are served through `pkg/api`'s pass-through reverse proxy (`proxyHandler`).

## Technology & Coding Conventions

- **API Framework**: `chi/v5` + `github.com/danielgtaylor/huma/v2` (`humachi`).
  - OpenAPI 3.1 schema is served at `/v1/openapi.json`; `/docs` serves the offline self-contained Explorer
    (`pkg/api/docs.html` — zero external CDNs).
  - `/api/v1/*` routes transparently rewrite to `/v1/*` at the outer `http.Handler` wrapper so CLI/SDK
    callers and the React console share one Huma routing table.
  - Errors MUST use `APIError` (`{code, message, hint, retryable}`) via custom `huma.NewError`.
- **Exact Money Math**: Always represent balances, unit prices, deltas, and refunds as decimal strings
  and compute via `pkg/wallet` (`math/big.Rat`). **Never** use `float64` in financial calculations.
- **Transactional Outbox & Idempotency**: Every balance mutation uses `EntryID`, and every order purchase,
  renewal, or release enqueues a durable row in `outbox_events` in the same DB transaction so retries reuse
  deterministic `Idempotency-Key` headers against downstream `kp-apiserver`.
- **Product UX Invariants (`web/`)**:
  - **Wallet inside Workspace**: Manage main wallet balances, credit/debit/set actions, member sub-wallet
    transfers (`:transfer`), and ledgers inside `Workspace` (`views/Workspace.tsx`); do not resurrect a
    standalone `#/billing` top-level sidebar entry.
  - **Resource Pools & GPU Quota Orders**: `ResourcePools` (`#/resourcepools`) is visible to all roles so
    members can inspect pools, view live `sellableNodes`/capacity, purchase GPU-only logical quota
    reservations (`spec.gpu > 0`, patched onto `Workspace.spec.computeQuotas`), and manage `:renew` /
    `:cancel`. Raw Kubernetes `ResourcePool` creation/mutation remains restricted to `platform_admin`.
  - Keep `web/test/definitions.test.ts` green (all 31 CRD schemas translated in `fieldLabels.ts`).

## Daily Verification Commands

```bash
make fmt vet test-go   # Go module formatting, vetting, and unit/E2E API tests
make test-web          # TypeScript check (`tsc --noEmit`) + `bun test` in web/
make build             # Builds web/dist and bin/kp-cloud
```

## AI Gateway & Token Billing

See [`docs/ai-gateway.md`](docs/ai-gateway.md) for the embedded OpenAI-compatible `/ai/v1/*` data plane, `kp_ai_*` API keys, exact rational Token rating, and async wallet settlement. Commercial Token records and per-request billing always stay in `kubeport-cloud` (PostgreSQL), never in Kubernetes `UsageRecord` CRDs (`modules/metering`).
