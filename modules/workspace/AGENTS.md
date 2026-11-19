# workspace module

**Owner scope:** Tenancy. A Workspace is the isolation unit: it owns a namespace, a Kueue queue tree, quota and the membership list.

## Boundary rules

- This module may import `apis/`, `pkg/` and the standard library. It may **not**
  import another `modules/*` package or `hub/`; `make lint` enforces this with
  `depguard` and will fail the build.
- Anything two modules both need belongs in `apis/` (typed contract) or `pkg/`
  (stateless helper), never in a sibling module.
- Owns the API group `workspace.scclabs.dev/v1alpha1`, kinds: Workspace, ResourcePool, Queue, InstanceType, SSHKey.
- Deepcopy code is generated: never hand-edit `zz_generated.deepcopy.go`.

## Layout

```
modules/workspace/
  controller/   reconcilers; one file per kind + a Register(manager)
  pkg/          module-internal helpers (not importable elsewhere by policy)
  AGENTS.md     this file
```

## SSH keys

`SSHKey` is a user's public key registered once (through `kpctl sshkey add`,
which hits the hub) and injected everywhere that person works. The flow is:

1. `SSHKeyReconciler` parses the line (`pkg/tenancy.ParseSSHKey`) and publishes
   `status.fingerprint` in OpenSSH `SHA256:` form plus a `Parsed` condition. A
   key sshd would silently ignore is rejected here, not at login time.
2. `WorkspaceReconciler.ensureAuthorizedKeys` lists the workspace's SSHKeys and
   builds `authorized_keys` from `tenancy.KeyLines(ws, keys)`, which merges each
   member's inline `spec.members[].sshPublicKeys` with every registered key.

A key whose `spec.owner` is not (or no longer) a `WorkspaceMember.Name` is
dropped, so removing a member revokes their SSH access at the next reconcile
with no second step. The output is the same secret (`DevBoxAuthorizedKeysSecret`)
DevBox and AICoder already mount, which is why neither module needs to know this
kind exists.

## Dependencies

apis/workspace, apis/cluster; Kueue ClusterQueue/LocalQueue; the namespace it creates

## Tests

- Unit tests next to the code: `go test ./modules/workspace/...`.
- Integration tests use `pkg/testenv` (envtest) and are gated behind the
  `integration` build tag. Run `make manifests` first — envtest loads the CRDs
  the chart ships, so the chart and the tests can never drift.
- Reconciler tests assert on status conditions, not on log output.

## Change protocol

1. Change `apis/workspace/v1alpha1` first, then `make generate manifests`.
2. Implement or fix the reconciler, then `go test ./modules/workspace/...`.
3. `make lint` — a boundary violation is a build failure, not a style nit.
4. Update this file if the module gains a kind or an external dependency.
