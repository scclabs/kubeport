# rl module

**Owner scope:** Reinforcement learning. Couples a rollout role, an environment role and a trainer role, with weight sync over a shared volume, NCCL or HTTP.

## Boundary rules

- This module may import `apis/`, `pkg/` and the standard library. It may **not**
  import another `modules/*` package or `hub/`; `make lint` enforces this with
  `depguard` and will fail the build.
- Anything two modules both need belongs in `apis/` (typed contract) or `pkg/`
  (stateless helper), never in a sibling module.
- Owns the API group `rl.scclabs.dev/v1alpha1`, kinds: RLJob.
- Deepcopy code is generated: never hand-edit `zz_generated.deepcopy.go`.

## Layout

```
modules/rl/
  controller/   reconcilers; one file per kind + a Register(manager)
  pkg/          module-internal helpers (not importable elsewhere by policy)
  AGENTS.md     this file
```

## Dependencies

apis/rl, apis/sandbox (env role), apis/storage; verl / OpenRLHF

## Tests

- Unit tests next to the code: `go test ./modules/rl/...`.
- Integration tests use `pkg/testenv` (envtest) and are gated behind the
  `integration` build tag. Run `make manifests` first — envtest loads the CRDs
  the chart ships, so the chart and the tests can never drift.
- Reconciler tests assert on status conditions, not on log output.

## Change protocol

1. Change `apis/rl/v1alpha1` first, then `make generate manifests`.
2. Implement or fix the reconciler, then `go test ./modules/rl/...`.
3. `make lint` — a boundary violation is a build failure, not a style nit.
4. Update this file if the module gains a kind or an external dependency.
