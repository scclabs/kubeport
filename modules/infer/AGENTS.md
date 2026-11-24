# infer module

**Owner scope:** Inference. Reconciles `InferService` on standalone Pods or `LeaderWorkerSet`, with revision-hash rolling rollout and cron schedule scale-to-zero (`autoscaling` / weighted `Canary` schema fields reserved).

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

apis/infer, apis/storage, apis/workspace; LeaderWorkerSet (optional CRD)

## Contract

- Owns `InferService`, `InferVolume`.
- Emits the serving pod(s), its `Service`, and `status.url`. Clients, the gateway
  and the console all read that field; nothing else formats an endpoint.
- Evaluates `spec.schedule` (`scaleDownCron` / `scaleUpCron` / `timezone`) via
  `inferpack.ShouldScaleDown` to toggle scheduled zero-replica scaling. (`spec.autoscaling`
  `minReplicas` is honoured when scaling from 0, while external HPA/KEDA integration and
  weighted dual-Service `Canary` traffic splitting remain schema-reserved.)
- Emits a `LeaderWorkerSet` when that CRD is installed, so one model can be
  sharded across nodes. Absent the CRD the same spec serves from standalone
  pods and loses only the cross-node sharding — never serving as a whole.
- Reads outside its own kinds: pods (ready count) and the Service it owns.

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
