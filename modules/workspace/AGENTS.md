# workspace module

**Owner scope:** Physical Tenancy. A Workspace is the physical isolation unit: it owns a namespace, a Kueue queue tree, quota, and network isolation.

## Boundary rules

- This module may import `apis/`, `pkg/` and the standard library. It may **not**
  import another `modules/*` package or `apiserver/`; `make lint` enforces this with
  `depguard` and will fail the build.
- Anything two modules both need belongs in `apis/` (typed contract) or `pkg/`
  (stateless helper), never in a sibling module.
- Owns the API group `workspace.scclabs.dev/v1alpha1`, kinds: Workspace, ResourcePool, InstanceType.
- Deepcopy code is generated: never hand-edit `zz_generated.deepcopy.go`.

## Layout

```
modules/workspace/
  controller/   reconcilers; one file per kind + hardware_probe.go + register.go
  pkg/          module-internal helpers (not importable elsewhere by policy)
  AGENTS.md     this file
```

## Dependencies

apis/workspace, apis/devbox (optional cascade of Workspace.spec.suspend to DevBoxes); Kueue ClusterQueue/LocalQueue/ResourceFlavor (API version resolved at runtime against the cluster, see `tenancy.ResolveVersions`); the namespace it creates

## Contract

- Owns `Workspace`, `ResourcePool`, `InstanceType` (and its `WorkspaceQuota`,
  `WorkspaceNetworkSpec`, taint and toleration structs).
- `Workspace` is the single physical isolation unit:
  it carries `computeQuotas`, `spotQuota`, and optional custom `subQueues` which
  `WorkspaceReconciler` projects directly into Kueue `ClusterQueue` / `LocalQueue`
  pairs (`ondemand`, `spot`, plus sub-queues, reflected in `status.queues`), attached to
  the cluster's internal `root-gpu-pool` Kueue `Cohort` reconciled by `CohortProjectionReconciler`.
- Emits the workspace namespace, `WorkspaceNamespace(workspace)`. Every namespaced
  object in the platform lives there, and the rest of the tree addresses it
  through that function rather than formatting a name.
- Emits a per-workspace `ResourceQuota` (`pods` + `requests.storage`; `spec.quota.maxDedicatedGateways`
  caps dedicated `SSHGateway`/`HTTPGateway` resources and is enforced by `modules/gateway`
  since gateways are cluster-scoped), a default cross-workspace east-west isolation
  `NetworkPolicy` (`kp-ws-baseline-ingress`, unless `spec.network.isolateCrossWorkspace=false`),
  and the `workspace.scclabs.dev/name` label that metering and the console select on.
- `Workspace.spec.network` declares workspace-level outbound egress mode (`AllowAll` default,
  `Allowlist`, `Blocklist`, `DenyAll`), gateway client-IP CIDRs, and `gatewayAccessMode`
  (`Shared` | `Dedicated`), which `modules/gateway` watches and compiles onto Cilium /
  NetworkPolicy and gateway ACL planes.
- `NodeHardwareProbeReconciler` (`hardware_probe.go`) watches `Node`s to synthesize/prune
  auto-probed homogeneous `elastic-*` `ResourcePool`s and sliced `InstanceType`s (and
  ensures the platform `PriorityClass`es: `kp-infer-high`, `kp-devbox`, `kp-train`,
  `kp-tidal-batch`, `kp-spot-opportunistic`); `ResourcePoolReconciler` observes matching
  nodes, computes `status.hotSpareGPU` & per-node `nodeSlots`, and syncs pool taints /
  Tidal availability windows onto member `Node`s.
- Reads/writes outside its own kinds: `Node`s (pool membership, `auto-pool` labels, and
  dedicated pool taints), pods in workspace namespaces (pool utilisation and idle-node
  checks), and `PriorityClass`es (`scheduling.k8s.io/v1`).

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
