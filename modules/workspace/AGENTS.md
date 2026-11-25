# workspace module

**Owner scope:** Tenancy. A Workspace is the isolation unit: it owns a namespace, a Kueue queue tree, quota and the membership list.

## Boundary rules

- This module may import `apis/`, `pkg/` and the standard library. It may **not**
  import another `modules/*` package or `apiserver/`; `make lint` enforces this with
  `depguard` and will fail the build.
- Anything two modules both need belongs in `apis/` (typed contract) or `pkg/`
  (stateless helper), never in a sibling module.
- Owns the API group `workspace.scclabs.dev/v1alpha1`, kinds: Workspace, ResourcePool, Queue, InstanceType, SSHKey, WorkspaceWallet, WalletTransaction, ResourcePoolOrder.
- Deepcopy code is generated: never hand-edit `zz_generated.deepcopy.go`.

## Layout

```
modules/workspace/
  controller/   reconcilers; one file per kind + hardware_probe.go + register.go
  pkg/          module-internal helpers (not importable elsewhere by policy)
  AGENTS.md     this file
```

## SSH keys

`SSHKey` is a user's public key registered once (through `kpctl sshkey add`,
which hits `kp-apiserver`) and injected everywhere that person works. The flow is:

1. `SSHKeyReconciler` parses the line (`pkg/tenancy.ParseSSHKey`) and publishes
   `status.fingerprint` in OpenSSH `SHA256:` form plus a `Parsed` condition. A
   key sshd would silently ignore is rejected here, not at login time.
2. `WorkspaceReconciler.ensureAuthorizedKeys` lists the workspace's SSHKeys and
   builds `authorized_keys` from `tenancy.KeyLines(ws, keys)`, which merges each
   member's inline `spec.members[].sshPublicKeys` with every registered key.

A key whose `spec.owner` is not (or no longer) a `WorkspaceMember.Name` is
dropped, so removing a member revokes their SSH access at the next reconcile
with no second step. The output is the same secret (`DevBoxAuthorizedKeysSecret`)
DevBox already mounts, which is why the module does not need to know this
kind exists.

## Dependencies

apis/workspace, apis/devbox (optional cascade of Workspace.spec.suspend to DevBoxes); Kueue ClusterQueue/LocalQueue/ResourceFlavor (API version resolved at runtime against the cluster, see `tenancy.ResolveVersions`); the namespace it creates

## Contract

- Owns `Workspace`, `ResourcePool`, `Queue`, `InstanceType` (and its taint and
  toleration types), `SSHKey`, `WorkspaceMember`, `WorkspaceQuota`,
  `WorkspaceWallet`, `WalletTransaction`, `ResourcePoolOrder`.
- `Workspace` is the single isolation unit (merging former Tenant and Workspace):
  it carries optional `spec.cohort` (materialized into Kueue `ClusterQueue.spec.cohort`
  as `kp-cohort-<cohort>` for cross-workspace idle GPU borrowing) and optional
  `spec.externalLabels` for upstream platform metadata.
- Emits the workspace namespace, `WorkspaceNamespace(workspace)`. Every namespaced
  object in the platform lives there, and the rest of the tree addresses it
  through that function rather than formatting a name.
- Emits the rules for `ImpersonationGroup(workspace)` (`kp:workspace:<workspace>`): a
  ClusterRole and its binding. The API gateway impersonates this group, so these rules
  are what make an impersonated request authorized inside the cluster — a
  missing verb here shows up as a 403 from the gateway, not as a failed apply here.
- Emits a per-workspace `ResourceQuota` (`pods` + `requests.storage`; `spec.quota.maxDedicatedGateways`
  caps billable dedicated `SSHGateway`/`HTTPGateway` resources and is enforced by `modules/gateway`
  since gateways are cluster-scoped), a default cross-workspace east-west isolation
  `NetworkPolicy` (`kp-ws-baseline-ingress`, unless `spec.network.isolateCrossWorkspace=false`),
  and the `workspace.scclabs.dev/name` and `workspace.scclabs.dev/cohort` labels that
  metering and the console select on.
- `Workspace.spec.network` declares workspace-level outbound egress mode (`AllowAll` default,
  `Allowlist`, `Blocklist`, `DenyAll`), gateway client-IP CIDRs, and `gatewayAccessMode`
  (`Shared` | `Dedicated`), which `modules/gateway` watches and compiles onto Cilium /
  NetworkPolicy and gateway ACL planes.
- `NodeHardwareProbeReconciler` (`hardware_probe.go`) watches `Node`s to synthesize/prune
  auto-probed homogeneous `elastic-*` `ResourcePool`s and sliced `InstanceType`s (and
  ensures the four platform `PriorityClass`es: `kp-infer-high`, `kp-devbox`, `kp-train`,
  `kp-spot-opportunistic`); `ResourcePoolReconciler` also syncs dedicated pool taints and
  managed-pool-taint annotations onto member `Node`s.
- Reads/writes outside its own kinds: `Node`s (pool membership, `auto-pool` labels, and
  dedicated pool taints), pods in workspace namespaces (pool utilisation), and
  `PriorityClass`es (`scheduling.k8s.io/v1`).

## Tests

- Unit tests next to the code: `go test ./modules/workspace/...`.
- Integration tests use `pkg/testenv` (envtest) and are gated behind the
  `integration` build tag. Run `make manifests` first — envtest loads the CRDs
  the chart ships, so the chart and the tests can never drift.
- Reconciler tests assert on status conditions, not on log output.
- `pkg/` is the pure layer: no network calls, no cluster reads or writes.
  Anything that talks to the API server belongs in `controller/`. A pure helper
  there without a unit test is unfinished — being testable without a cluster is
  the reason it lives apart from the reconciler at all.

## Change protocol

1. Change `apis/workspace/v1alpha1` first, then `make generate manifests`.
2. Implement or fix the reconciler, then `go test ./modules/workspace/...`.
3. `make lint` — a boundary violation is a build failure, not a style nit.
4. Update this file if the module gains a kind or an external dependency.

## Billing: wallets and paid resource groups

A workspace buys dedicated capacity with money, not with a `ResourcePool`
write. The split is the contract:

- `WorkspaceWallet` holds `spec.balance` (an exact decimal string). Only
  `kp-apiserver` writes it, and only on behalf of a platform administrator.
  `WalletReconciler` creates the workspace wallet, defaults currency/balance and
  projects `status.balance/phase/conditions` from `spec` plus the ledger.
- `WalletTransaction` is an append-only audit record. Nothing updates one.
- `ResourcePoolOrder` is the only path by which a workspace owner/admin obtains
  dedicated nodes. Its spec has **no** `nodeSelector`, `taints` or `billingMode`
  on purpose; adding one would hand a tenant the ability to claim arbitrary
  nodes or opt out of billing.

`ResourcePoolOrderReconciler` (`resourcepool_order_controller.go`) picks idle
nodes (`pkg/poolorder.SelectNodes`), labels them `kubeport.scclabs.dev/pool`,
creates a dedicated `ResourcePool` annotated
`workspace.scclabs.dev/pool-order`, adds it to the workspace allowlist, and
handles cancellation and expiry: full refund before start, prorated after,
no refund at expiry.

Money rules that must not regress:

- Every balance change is `wallet.Apply` over (`spec.balance`,
  `workspace.scclabs.dev/applied-wallet-entries`) persisted in **one**
  resourceVersion-checked update. That atomicity is the idempotency guarantee.
- Refunds freeze their amount in `workspace.scclabs.dev/refund-amount` before
  touching the wallet, so a crash between the two steps cannot pay twice.
- `pkg/wallet` and `pkg/poolorder` hold the arithmetic and node selection and
  are unit-tested there; controllers only orchestrate.
