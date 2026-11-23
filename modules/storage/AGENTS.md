# storage module

**Owner scope:** Storage. Binds parallel filesystems (Lustre/GPFS/NFS), cloud disks, object buckets and read-only public datasets into workloads.

## Boundary rules

- This module may import `apis/`, `pkg/` and the standard library. It may **not**
  import another `modules/*` package or `apiserver/`; `make lint` enforces this with
  `depguard` and will fail the build.
- Anything two modules both need belongs in `apis/` (typed contract) or `pkg/`
  (stateless helper), never in a sibling module.
- Owns the API group `storage.scclabs.dev/v1alpha1`, kinds: SharedVolume, CloudDisk, ObjectMount, PublicData.
- Deepcopy code is generated: never hand-edit `zz_generated.deepcopy.go`.

## Layout

```
modules/storage/
  controller/   reconcilers; one file per kind + a Register(manager)
  pkg/          module-internal helpers (not importable elsewhere by policy)
  AGENTS.md     this file
```

## Dependencies

apis/storage; CSI drivers; pkg/crane for cross-region copies

## Contract

- Owns `SharedVolume`, `CloudDisk`, `ObjectMount`, `PublicData`.
- Emits the `PersistentVolumeClaim` behind each `SharedVolume` and `CloudDisk`.
  Others mount the claim, never the storage class: which class backs a volume is
  this module's business and can change without touching its consumers.
- Emits the pods that populate a `PublicData` set.
- Consumes `ObjectMount.spec.credentialSecretRef` and never writes it.
  Credentials stay the tenant's, so a bug here cannot leak them.
- Reads outside its own kinds: claims (bind state), StorageClasses, pods
  (population progress).

## Tests

- Unit tests next to the code: `go test ./modules/storage/...`.
- Integration tests use `pkg/testenv` (envtest) and are gated behind the
  `integration` build tag. Run `make manifests` first — envtest loads the CRDs
  the chart ships, so the chart and the tests can never drift.
- Reconciler tests assert on status conditions, not on log output.
- `pkg/` is the pure layer: no network calls, no cluster reads or writes.
  Anything that talks to the API server belongs in `controller/`. A pure helper
  there without a unit test is unfinished — being testable without a cluster is
  the reason it lives apart from the reconciler at all.

## Change protocol

1. Change `apis/storage/v1alpha1` first, then `make generate manifests`.
2. Implement or fix the reconciler, then `go test ./modules/storage/...`.
3. `make lint` — a boundary violation is a build failure, not a style nit.
4. Update this file if the module gains a kind or an external dependency.
