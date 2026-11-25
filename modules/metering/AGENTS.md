# metering module

**Owner scope:** Metering. Samples physical resource usage into UsageRecords for single-cluster accounting and downstream billing.

## Boundary rules

- This module may import `apis/`, `pkg/` and the standard library. It may **not**
  import another `modules/*` package or `apiserver/`; `make lint` enforces this with
  `depguard` and will fail the build.
- Anything two modules both need belongs in `apis/` (typed contract) or `pkg/`
  (stateless helper), never in a sibling module.
- Owns the API group `metering.scclabs.dev/v1alpha1`, kind: `UsageRecord`. Pricing rules,
  rating, wallets, and invoicing live in `kubeport-cloud`.
- Deepcopy code is generated: never hand-edit `zz_generated.deepcopy.go`.

## Layout

```
modules/metering/
  controller/   metering_controller.go, pod_meter.go + register.go
    collector.go  the producer: samples the cluster on a ticker into UsageRecords
    observe.go    cluster object → billable interval (pod, PVC, SandboxClaim, HTTPGateway, SSHGateway)
  pkg/          module-internal helpers (not importable elsewhere by policy)
    meteringpack/ interval arithmetic, windowing, record naming
  AGENTS.md     this file
```

## The collector is the only producer

Nothing outside this module writes a UsageRecord, and nothing inside it except
`controller/collector.go`. `UsageRecordReconciler` validates physical usage records
and sets `status.phase` (`Recorded` | `Invalid`). `MeteringCollecting` on `Workspace`
status is how an operator sees collector health.

The windowing rule is documented on `Collector.Sample`: hour-aligned UTC
periods, one record named for (cluster, kind, subject, metric, period start),
freeze at the boundary, quantity only ever raised while open. Nothing is kept in
process memory between passes — a restart recomputes open periods from the
workloads' own timestamps, so it is a no-op and two collectors agree.

The collector reads cluster state generically, because it may not import
`modules/devbox` or `modules/train`:

| Source | How it is found | Metric |
| --- | --- | --- |
| Pods | `workspace.scclabs.dev/name` + `kubeport.scclabs.dev/workload-kind` labels | gpu-hour, cpu-hour |
| PVCs | `workspace.scclabs.dev/name` label, `Bound` phase | storage-gib-hour |
| SandboxClaims | `apis/sandbox` typed list, `spec.workspace` | sandbox-second |
| Dedicated Gateways | `apis/gateway` typed list (`HTTPGateway`/`SSHGateway` with `tenancyMode=Dedicated`, `phase=Running`) | gateway-hour |

A label convention that changes upstream surfaces here as a mis-attributed
record, not a compile error. Changing one is a two-module change.

## Dependencies

apis/metering, apis/workspace, apis/sandbox (SandboxClaim, read only),
apis/gateway (HTTPGateway & SSHGateway, read only),
apis/wellknown; core Pods and PersistentVolumeClaims by label. No metrics-server
and no Kueue quota: usage is derived from what the objects themselves state, so
the bill does not depend on a monitoring stack being up.

## Contract

- Owns `UsageRecord`.
- Emits physical `UsageRecord` rows labelled with `WorkloadLabels` and `billingMode`,
  so a row attributes to a workspace, pool, flavor and workload kind without pricing logic
  or joins inside the cluster.
- Attribution is by label, not by import. What arrives from `apis/` here is the
  label vocabulary and the claim status fields it reads — never another module's
  controller or business logic.

## Tests

- Unit tests next to the code: `go test ./modules/metering/...`.
- Integration tests use `pkg/testenv` (envtest) and are gated behind the
  `integration` build tag. Run `make manifests` first — envtest loads the CRDs
  the chart ships, so the chart and the tests can never drift.
- Reconciler tests assert on status conditions, not on log output.
- `pkg/` is the pure layer: no network calls, no cluster reads or writes.
  Anything that talks to the API server belongs in `controller/`. A pure helper
  there without a unit test is unfinished — being testable without a cluster is
  the reason it lives apart from the reconciler at all.

## Change protocol

1. Change `apis/metering/v1alpha1` first, then `make generate manifests`.
2. Implement or fix the reconciler, then `go test ./modules/metering/...`.
3. `make lint` — a boundary violation is a build failure, not a style nit.
4. Update this file if the module gains a kind or an external dependency.
