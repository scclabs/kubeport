# sandbox module

**Owner scope:** High-density isolated sandboxes. A warm pool of gVisor/Kata pods, claimed with a TTL, exec'd and file-transferred into.

## Boundary rules

- This module may import `apis/`, `pkg/` and the standard library. It may **not**
  import another `modules/*` package or `apiserver/`; `make lint` enforces this with
  `depguard` and will fail the build.
- Anything two modules both need belongs in `apis/` (typed contract) or `pkg/`
  (stateless helper), never in a sibling module.
- Owns the API group `sandbox.scclabs.dev/v1alpha1`, kinds: SandboxPool, Sandbox, SandboxClaim.
- Deepcopy code is generated: never hand-edit `zz_generated.deepcopy.go`.

## Layout

```
modules/sandbox/
  controller/   sandboxpool_controller.go  — sizes the pool, prunes excess
                sandbox_controller.go      — pod + egress NetworkPolicy per sandbox
                sandboxclaim_controller.go — binding, TTL reaper, release
                register.go                — registers reconcilers on manager
  pkg/sandboxpack/  pure layer: names, pod shape, NetworkPolicy, TTL arithmetic
  AGENTS.md     this file
```

## How it fits together

- **Ownership:** every Sandbox is controller-owned by its SandboxPool. Claims
  own nothing but their own status — deleting a claim releases a sandbox, it
  does not delete one.
- **Binding is a compare-and-set.** The claim patches `status.claimRef` only on
  a sandbox whose ref is empty, then reads it back to confirm it won. Speed is
  secondary to never handing two agents the same sandbox; there is no per-tenant
  boundary inside one.
- **Release deletes the sandbox**, pod included. A released sandbox's filesystem
  and network belong to the previous tenant, so a fresh one is created instead.
- **TTL lives on the claim** (`status.expiresAt`), enforced by the claim
  reconciler. `spec.released` is the early-release path; both end in `Released`.
- **Egress:** `none` drops everything (no DNS), `egress-open` allows all,
  `egress-allowlist` allows kube-dns plus `egressAllowlist` CIDRs on ports
  80/443/8080/8443/9418. NetworkPolicy matches IPs, not names, so DNS-glob
  entries are dropped and counted in the pool's `PoolReady` message.
- **Isolation:** `spec.runtimeClassName` → pod runtime class. The pod never
  mounts a service account token and always has `/opt/kubeport/bin` first in
  `PATH` (agent installed by an init container from `sandbox-runtime`).
- **Exec / upload:** `status.execEndpoint` and `status.uploadEndpoint` are
  API-relative paths, not absolute URLs. `kp-apiserver` prefixes its own origin.

## Dependencies

apis/sandbox, apis/workspace; gVisor / Kata runtime classes

## Contract

- Owns `SandboxPool`, `Sandbox`, `SandboxClaim`.
- Emits a pod plus a `NetworkPolicy` per sandbox. The egress policy is part of
  the sandbox, not something a caller remembers to add — `none`, `open` and
  `allowlist` are three shapes of the same owned object.
- `SandboxPool` keeps warm sandboxes ready and `SandboxClaim` binds one, so a
  claim is a status change on an existing pod rather than a pod start. That is
  where the sub-second claim time comes from, and why the pool's warm count is
  the number to watch, not the pod age.
- Emits `status.phase` per sandbox and the pool's warm/ready counts that the
  console's hot-pool panel renders.
- Reads outside its own kinds: pods (readiness) and the policies it owns.

## Tests

- Unit tests next to the code: `go test ./modules/sandbox/...`.
- Integration tests use `pkg/testenv` (envtest) and are gated behind the
  `integration` build tag. Run `make manifests` first — envtest loads the CRDs
  the chart ships, so the chart and the tests can never drift.
- Reconciler tests assert on status conditions, not on log output.
- `pkg/` is the pure layer: no network calls, no cluster reads or writes.
  Anything that talks to the API server belongs in `controller/`. A pure helper
  there without a unit test is unfinished — being testable without a cluster is
  the reason it lives apart from the reconciler at all.

## Change protocol

1. Change `apis/sandbox/v1alpha1` first, then `make generate manifests`.
2. Implement or fix the reconciler, then `go test ./modules/sandbox/...`.
3. `make lint` — a boundary violation is a build failure, not a style nit.
4. Update this file if the module gains a kind or an external dependency.
