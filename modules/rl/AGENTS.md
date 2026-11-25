# rl module

**Owner scope:** Reinforcement learning. Couples a rollout role, an environment role and a trainer role, with weight sync over a shared volume, NCCL or HTTP.

## Boundary rules

- This module may import `apis/`, `pkg/` and the standard library. It may **not**
  import another `modules/*` package or `apiserver/`; `make lint` enforces this with
  `depguard` and will fail the build.
- Anything two modules both need belongs in `apis/` (typed contract) or `pkg/`
  (stateless helper), never in a sibling module.
- Owns the API group `rl.scclabs.dev/v1alpha1`, kinds: RLJob.
- Deepcopy code is generated: never hand-edit `zz_generated.deepcopy.go`.

## Layout

```
modules/rl/
  controller/   rljob_controller.go — three role pools, one phase, three conditions
                register.go         — registers controller on manager
  pkg/rlpack/                       — pure layer: names, pods, weight-sync contract
  AGENTS.md     this file
```

## How it fits together

- **Three independent role pools, one job:**
  - *rollout* — N replica pods behind a service named `<job>-rollout`; restarts
    must not be caused by a weight update.
  - *trainer* — M node pods, `RestartPolicy: Never`, host network when `nodes > 1`
    (NCCL/RDMA).
  - *environment* — one **SandboxClaim**, owned by the RLJob. The rl module
    never touches the sandbox behind it: `apis/sandbox` is the contract, the
    sandbox module is the implementation. This is the boundary, not a shortcut.
- **Weight sync is a contract, not a mechanism.** Every role gets the same
  `KP_RL_*` environment (`rlpack.WeightSyncEnv`). `shared-volume` is the
  reference implementation; `nccl` and `http` are accepted and advertised to the
  trainer through `KP_RL_WEIGHT_SYNC`. An unsupported mode fails the job before
  any pod is created — a silent downgrade would train against stale weights.
- **Status is sampled, not evented:** RL steps and checkpoints advance inside
  pods, so the reconciler requeues every 20 s and reports three conditions
  (RolloutReady / TrainerReady / EnvironmentReady) rather than one.
- **Runtime budget & QoS:** `spec.maxRuntimeSeconds` stops the job as `Succeeded`
  (checkpoints are valid); `spec.suspend` pauses it without deleting it; `spec.preemptible`
  enables Spot `kp-spot-opportunistic` priority via `kubeutil.ApplyWorkloadQoS`.

## Dependencies

apis/rl, apis/sandbox (env role), apis/storage; verl / OpenRLHF

## Contract

- Owns `RLJob`.
- Emits one `SandboxClaim` per environment role. `apis/sandbox` is a contract
  here, not a module import: the claim is created through the API, and the
  sandbox module escalates it to a pod.
- Emits the rollout and trainer pods with their Services, and the role topology
  from `spec.rollout` / `spec.environment` / `spec.trainer` that the console
  renders. A role is a typed field, not a convention in a pod name.
- Emits `status.phase` and the per-role readiness the trainer waits on, so a
  restart of one role does not mark the job Running while another is still
  starting.
- Reads outside its own kinds: pods, Services, and the claims it owns.

## Tests

- Unit tests next to the code: `go test ./modules/rl/...`.
- Integration tests use `pkg/testenv` (envtest) and are gated behind the
  `integration` build tag. Run `make manifests` first — envtest loads the CRDs
  the chart ships, so the chart and the tests can never drift.
- Reconciler tests assert on status conditions, not on log output.
- `pkg/` is the pure layer: no network calls, no cluster reads or writes.
  Anything that talks to the API server belongs in `controller/`. A pure helper
  there without a unit test is unfinished — being testable without a cluster is
  the reason it lives apart from the reconciler at all.

## Change protocol

1. Change `apis/rl/v1alpha1` first, then `make generate manifests`.
2. Implement or fix the reconciler, then `go test ./modules/rl/...`.
3. `make lint` — a boundary violation is a build failure, not a style nit.
4. Update this file if the module gains a kind or an external dependency.
