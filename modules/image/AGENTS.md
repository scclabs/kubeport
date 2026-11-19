# image module

**Owner scope:** Image dock. Curates the cluster image catalog, provisions Harbor projects/robots/quota, and runs build, snapshot, import and commit pipelines.

## Boundary rules

- This module may import `apis/`, `pkg/` and the standard library. It may **not**
  import another `modules/*` package or `hub/`; `make lint` enforces this with
  `depguard` and will fail the build.
- Anything two modules both need belongs in `apis/` (typed contract) or `pkg/`
  (stateless helper), never in a sibling module.
- Owns the API group `image.scclabs.dev/v1alpha1`, kinds: ClusterImage, ImageRegistry, ImageRepository, ImageBuild.
- Deepcopy code is generated: never hand-edit `zz_generated.deepcopy.go`.

## Layout

```
modules/image/
  controller/   reconcilers; one file per kind + a Register(manager)
  pkg/          module-internal helpers (not importable elsewhere by policy)
  AGENTS.md     this file
```

## Dependencies

apis/image, apis/devbox (commit source); pkg/harbor; BuildKit

## Tests

- Unit tests next to the code: `go test ./modules/image/...`.
- Integration tests use `pkg/testenv` (envtest) and are gated behind the
  `integration` build tag. Run `make manifests` first — envtest loads the CRDs
  the chart ships, so the chart and the tests can never drift.
- Reconciler tests assert on status conditions, not on log output.

## Change protocol

1. Change `apis/image/v1alpha1` first, then `make generate manifests`.
2. Implement or fix the reconciler, then `go test ./modules/image/...`.
3. `make lint` — a boundary violation is a build failure, not a style nit.
4. Update this file if the module gains a kind or an external dependency.
