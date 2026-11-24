# devbox module

**Owner scope:** Development machines. Overlay system disks with persistent upper dirs, idle shutdown, volume mounts and SSH access.

## Boundary rules

- This module may import `apis/`, `pkg/` and the standard library. It may **not**
  import another `modules/*` package or `apiserver/`; `make lint` enforces this with
  `depguard` and will fail the build.
- Anything two modules both need belongs in `apis/` (typed contract) or `pkg/`
  (stateless helper), never in a sibling module.
- Owns the API group `devbox.scclabs.dev/v1alpha1`, kind: DevBox.
- Deepcopy code is generated: never hand-edit `zz_generated.deepcopy.go`.

## Layout

```
modules/devbox/
  controller/   reconcilers; one file per kind + a Register(manager)
  pkg/          module-internal helpers (not importable elsewhere by policy)
  AGENTS.md     this file
```

## Dependencies

apis/devbox, apis/storage, apis/workspace; core Pod, Service, PersistentVolumeClaim, ConfigMap; overlayfs

## Contract

- Owns `DevBox`, `DevBoxVolume`.
- Emits the box's Pod and its headless/cluster Service (`devboxpack.Service`) whenever running.
- Emits the system-disk claim mounted at `DevBoxUpperDirSubPath` (`upper/`).
  That subpath is the contract: it is what makes pause and resume keep the
  filesystem changes above the image, and moving it silently loses every box's
  state on the next restart.
- Supports direct object storage mounting via GeeseFS native sidecars (`initContainers`
  with `restartPolicy: Always`, `Bidirectional` → `HostToContainer` mount propagation)
  for `kind: objectMount` referencing a workspace `storage.scclabs.dev/v1alpha1`
  `ObjectMount` CR. `cloudDisk` is not supported in `DevBox` and is rejected by
  both CRD validation and `devboxpack.ValidateVolumes`.
- Consumes `DevBoxAuthorizedKeysSecret` (emitted and updated by `modules/workspace`
  from workspace `SSHKey`s and `WorkspaceMember.sshPublicKeys`), mounting it into
  the Pod so a key added to the tenant reaches boxes without coupling `devbox` to `SSHKey`.
- Consumes `ImagePullSecretName` by constant, and mounts
  `DevBoxDockerConfigSecret` plus an owned rootless BuildKit / `nerdctl`
  ConfigMap (`<devbox>-container-build`) and ephemeral build cache volume only
  when `spec.enableContainerBuild` is true; it never creates registry
  credentials.
- Reads outside its own kinds: pods, the system-disk claim, Services, workspace
  `ObjectMount` CRs and their credential Secrets (`access-key` / `secret-key`),
  and the tenant namespace — which it waits for rather than latching Failed,
  because the Workspace controller may create it moments after the box.

## Tests

- Unit tests next to the code: `go test ./modules/devbox/...`.
- Integration tests use `pkg/testenv` (envtest) and are gated behind the
  `integration` build tag. Run `make manifests` first — envtest loads the CRDs
  the chart ships, so the chart and the tests can never drift.
- Reconciler tests assert on status conditions, not on log output.
- `pkg/` is the pure layer: no network calls, no cluster reads or writes.
  Anything that talks to the API server belongs in `controller/`. A pure helper
  there without a unit test is unfinished — being testable without a cluster is
  the reason it lives apart from the reconciler at all.

## Change protocol

1. Change `apis/devbox/v1alpha1` first, then `make generate manifests`.
2. Implement or fix the reconciler, then `go test ./modules/devbox/...`.
3. `make lint` — a boundary violation is a build failure, not a style nit.
4. Update this file if the module gains a kind or an external dependency.
