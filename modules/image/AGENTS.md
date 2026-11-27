# image module

**Owner scope:** Image dock. Curates the cluster image catalog, provisions Harbor projects/robots/quota, and runs build, snapshot, import, commit, and base-image script (`BaseImageScript`) pipelines.

## Boundary rules

- This module may import `apis/`, `pkg/` and the standard library. It may **not**
  import another `modules/*` package or `apiserver/`; `make lint` enforces this with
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

## Contract

- Owns `ClusterImage`, `ImageRegistry`, `ImageRepository`, `ImageBuild`.
- Emits `ImagePullSecretName` into every tenant namespace: the docker config
  workloads mount, so no workload carries registry credentials of its own and a
  rotation is one Secret update rather than a redeploy everywhere.
- Emits `BuildNamespace(workspace)` (`{workspace}-build`), where BuildKit builds
  run. It is a namespace apart from the tenant's deliberately: a build executes
  a user-supplied Dockerfile and must not be able to read tenant volumes.
  Snapshot and commit builds are the exception and run in the tenant namespace
  (`BuildPodNamespace`): they read a tenant PVC, and Kubernetes can only mount a
  claim from a pod in its own namespace. They are also pinned to the node
  holding that volume, since a ReadWriteOnce disk cannot be attached twice.
- Emits registry pull secrets (`wellknown.ImagePullSecretName`) in workspace and build
  namespaces, and the prewarm DaemonSet on the nodes whose labels select an image.
- Reads outside its own kinds: Nodes (prewarm placement), pods (build progress),
  Secrets (registry credentials it provisions).

## Tests

- Unit tests next to the code: `go test ./modules/image/...`.
- Integration tests use `pkg/testenv` (envtest) and are gated behind the
  `integration` build tag. Run `make manifests` first — envtest loads the CRDs
  the chart ships, so the chart and the tests can never drift.
- Reconciler tests assert on status conditions, not on log output.
- `pkg/` is the pure layer: no network calls, no cluster reads or writes.
  Anything that talks to the API server belongs in `controller/`. A pure helper
  there without a unit test is unfinished — being testable without a cluster is
  the reason it lives apart from the reconciler at all.

## Change protocol

1. Change `apis/image/v1alpha1` first, then `make generate manifests`.
2. Implement or fix the reconciler, then `go test ./modules/image/...`.
3. `make lint` — a boundary violation is a build failure, not a style nit.
4. Update this file if the module gains a kind or an external dependency.
