# infer module

**Owner scope:** Inference. Reconciles `InferService` on standalone Pods or `LeaderWorkerSet`, with `ControllerRevision`-backed staged rollouts (`RollingUpdate`, dual-Service `Canary`, `ManualBatch`), `:promote`/`:rollback`, declarative Pod isolation (`spec.isolatedPods`), KEDA/HPA autoscaling + Cron scale-to-zero, GeeseFS native-sidecar `objectMount`, `Catalog Model` version auto-resolution, and optional `llm-d` GAIE `InferencePool` + EPP + Prefill/Decode disaggregation.

## Boundary rules

- This module may import `apis/`, `pkg/` and the standard library. It may **not**
  import another `modules/*` package or `apiserver/`; `make lint` enforces this with
  `depguard` and will fail the build.
- Anything two modules both need belongs in `apis/` (typed contract) or `pkg/`
  (stateless helper), never in a sibling module.
- Owns the API group `infer.scclabs.dev/v1alpha1`, kinds: InferService.
- Deepcopy code is generated: never hand-edit `zz_generated.deepcopy.go`.

## Layout

```
modules/infer/
  controller/   reconcilers; one file per kind + a Register(manager)
  pkg/          module-internal helpers (not importable elsewhere by policy)
  AGENTS.md     this file
```

## Dependencies

apis/infer, apis/catalog, apis/storage, apis/workspace; optional CRDs via `RESTMapper`: LeaderWorkerSet (`leaderworkerset.x-k8s.io/v1`), KEDA ScaledObject (`keda.sh/v1alpha1`), GAIE InferencePool (`inference.networking.k8s.io/v1` | `inference.networking.x-k8s.io/v1alpha2`)

## Contract

- Owns `InferService` (`InferVolume` is an embedded spec struct).
- Emits serving pods (`Pod` or `LeaderWorkerSet`), `ControllerRevision` snapshots, `Service` (plus `{svc}-stable` / `{svc}-canary` during active Canary rollouts), optional KEDA `ScaledObject` or `autoscaling/v2` `HorizontalPodAutoscaler`, and optional GAIE `InferencePool` + EPP `Deployment`/`Service`.
- Supports `/scale` subresource, `command`, multi-`ports` (with Prometheus scrape annotations), customizable `probes`, `allowPreemptible` (Spot opt-in), `spec.model` auto-resolution to `Model.status.latestVersion`, GeeseFS sidecars (`objectMount`), and declarative `spec.isolatedPods` (`kubeport.scclabs.dev/serving=false`).
- Evaluates `spec.schedule` (`scaleDownCron` / `scaleUpCron` / `timezone`) via `inferpack.ShouldScaleDown` (or via KEDA `cron` trigger when KEDA owns autoscaling).
- Supports `distributed.mode`: `standard` | `disaggregated` (Prefill/Decode pools + `llm-d` routing sidecar) | `wide-ep` (`ExpertParallelSize`/`DataParallelSize`).
- Gracefully degrades on standard Pod/Service if optional LWS, KEDA, or GAIE CRDs are absent.

## Tests

- Unit tests next to the code: `go test ./modules/infer/...`.
- Integration tests use `pkg/testenv` (envtest) and are gated behind the
  `integration` build tag. Run `make manifests` first — envtest loads the CRDs
  the chart ships, so the chart and the tests can never drift.
- Reconciler tests assert on status conditions, not on log output.
- `pkg/` is the pure layer: no network calls, no cluster reads or writes.
  Anything that talks to the API server belongs in `controller/`. A pure helper
  there without a unit test is unfinished — being testable without a cluster is
  the reason it lives apart from the reconciler at all.

## Change protocol

1. Change `apis/infer/v1alpha1` first, then `make generate manifests`.
2. Implement or fix the reconciler, then `go test ./modules/infer/...`.
3. `make lint` — a boundary violation is a build failure, not a style nit.
4. Update this file if the module gains a kind or an external dependency.
