# catalog module

**Owner scope:** Model and dataset catalog. Records provenance, resolves artifact sources (HuggingFace, S3, shared volume, OCI) and pins versions.

## Boundary rules

- This module may import `apis/`, `pkg/` and the standard library. It may **not**
  import another `modules/*` package or `apiserver/`; `make lint` enforces this with
  `depguard` and will fail the build.
- Anything two modules both need belongs in `apis/` (typed contract) or `pkg/`
  (stateless helper), never in a sibling module.
- Owns the API group `catalog.scclabs.dev/v1alpha1`, kinds: Model, ModelVersion, Dataset, DatasetVersion.
- Deepcopy code is generated: never hand-edit `zz_generated.deepcopy.go`.

## Layout

```
modules/catalog/
  controller/   reconcilers; one file per kind + a Register(manager)
  pkg/          module-internal helpers (not importable elsewhere by policy)
  AGENTS.md     this file
```

## Dependencies

apis/catalog, apis/storage; OCI registries

## Contract

- Owns `Model`, `ModelVersion`, `Dataset`, `DatasetVersion`.
- Emits `status.materializedPath` — where a version's weights or data actually
  live on the workspace's shared volume — alongside `spec.mountPath`, where a
  workload expects to find them. Dev box, train and infer all resolve a version
  through that pair rather than constructing a path themselves.
- Emits `status.resolvedRevision` and `status.sizeBytes`, so a run that pinned a
  floating reference records what it actually read.
- Emits `status.latestVersion` and `status.versionCount` on the family object,
  which is what the console lists and what a bare model name dereferences to.
- Reads outside its own kinds: shared-volume claims and the pods that
  materialize a version.

## Tests

- Unit tests next to the code: `go test ./modules/catalog/...`.
- Integration tests use `pkg/testenv` (envtest) and are gated behind the
  `integration` build tag. Run `make manifests` first — envtest loads the CRDs
  the chart ships, so the chart and the tests can never drift.
- Reconciler tests assert on status conditions, not on log output.
- `pkg/` is the pure layer: no network calls, no cluster reads or writes.
  Anything that talks to the API server belongs in `controller/`. A pure helper
  there without a unit test is unfinished — being testable without a cluster is
  the reason it lives apart from the reconciler at all.

## Change protocol

1. Change `apis/catalog/v1alpha1` first, then `make generate manifests`.
2. Implement or fix the reconciler, then `go test ./modules/catalog/...`.
3. `make lint` — a boundary violation is a build failure, not a style nit.
4. Update this file if the module gains a kind or an external dependency.
