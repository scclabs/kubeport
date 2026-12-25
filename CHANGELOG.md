# Changelog

All notable changes to `kubeport` are documented in this file.
The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [v0.10.0] - 2026-12-25

### Added
- **Agent-Native Platform Hardening, Official Skill & APF (#272)**:
  - Bundled official `skills/kubeport/` Agent Skill with auto-synced YAML examples (`make sync-skills`) across all 12 operator domains.
  - Enabled tenant Kubernetes API Priority & Fairness (`FlowSchema` + `PriorityLevelConfiguration`) by default (`apf.enabled=true`) using `ByUser` shuffle sharding.
- **Stateless Harbor v2 Image Center & Scoped Push Robots (#265)**:
  - Added `/v1/images/public`, `/v1/namespaces/{ns}/image-quota`, `/v1/namespaces/{ns}/image-repositories`, and `/v1/namespaces/{ns}/image-robots` backed by a non-admin Harbor System Robot with length-prefixed collision-free robot naming (`kp-<len>-<ns>-<short>`).
- **CLI Key Provisioning, Multi-Key STS Rotation, Metrics & Helm Schema (#273)**:
  - Added `kp-apiserver keygen` subcommand to mint `kp_sk_<id>_<secret>` API keys and SHA-256 `keys.yaml` entries without storing plaintext secrets.
  - Added zero-downtime multi-key Ed25519 PKCS#8 PEM bundle support for STS token signing and JWKS verification (`/.well-known/jwks.json`).
  - Added Prometheus `/metrics` endpoint (dedicated `--metrics-addr` port or cluster-admin on main port), `PodDisruptionBudget`, and `NetworkPolicy` templates, plus `charts/kubeport/values.schema.json`.
  - Added native React OpenAPI 3.1 Schema Explorer (`#/docs`, `/docs`) with `ETag` / `304 Not Modified` caching and `?installed=true` live cluster projection.
  - Added full automated E2E test suite (`test/e2e/` and `web/test/e2e_live_gateway.test.ts`) covering positive workflows, zero-trust negative boundaries, concurrency/MVCC, upstream chaos/disconnect recovery, `SIGTERM`/`SIGKILL` restart recovery, and live Kubernetes cluster isolation.
- **ML/AI Console UX & Full 12-Operator Alignment (#267, #268)**:
  - Tailored web console workflows for ML/AI engineers across `DevBox`, `TrainTask`, `InferenceDeployment`, `ModelDock`, `DataDock`, `ImageBuild`, `FileServer`, `Metering`, and `Observability`.

### Changed
- **Subproject Ecosystem Modernization (#264, #266, #270, #271)**:
  - Migrated `infersvc` (`infer.scclabs.dev`) to `inference` `0.7.0` (`inference.scclabs.dev`) and `modelhub` (`modelhub.scclabs.dev`) to `modeldock` `0.4.0` (`modeldock.scclabs.dev`), locking 35 `*.scclabs.dev` CRDs across L1–L4 operators (all 12 enabled by default in `charts/kubeport`).
- **Architectural Simplification & High-Scale Performance (#269, #272, #273)**:
  - Retired `cmd/kpctl` (`cli/`) and `/v1/extauthz` in favor of native `kubectl` + `kubectl-*` operator plugins and direct CRD passthrough.
  - Consolidated Go packages from 15 to 10 (`pkg/domain` pure zero-I/O compilers; flat `apiserver` handlers) and replaced legacy `inspector.html` (`unsafe-inline` script bypass) with strict `script-src 'self'` CSP.
  - Introduced event-driven O(1) Informer secondary indexes (`Workspace` governance `spec.suspend`/`spec.suspendPolicy`, resource counts, owner graphs), split unary vs watch HTTP/2 transports in `k8sproxy`, immediate HTTP header flush on idle Watch / `:logs` streams, and `sync.Pool` streaming buffers.

### Security & Fixed
- Enforced exact resource-level Informer allowlisting (`ShouldCacheResource`) and 1:1 least-privilege `ClusterRole` + namespace-scoped `Role`s (`kubeport-system` `configmaps`; `workspace-accounts`/`workspace-managers` `serviceaccounts`), with zero cluster-wide `secrets`, `nodes`, `configmaps`, or `serviceaccounts` access (#262, #273).
- Hardened write-once `kubeport.scclabs.dev/created-by` audit immutability across `POST`, `PUT`, Merge-Patch, JSON-Patch `~1`, and Server-Side Apply, pre-auth IP invalid-credential rate limiting (`--caller-ip-qps`), 64 KiB control-plane DTO caps (`413`), 1 MiB `:exec` output truncation, strict `ownerReferences` Pod traversal, and non-admin `nodeName` redaction in `:diagnose` (#273).

## [v0.9.0] - 2026-12-06

### Changed
- Synced umbrella Helm chart `0.9.0` with 34 `*.scclabs.dev` CRDs, aligned `metering` usage projections, and updated ecosystem deployment documentation (#260).
