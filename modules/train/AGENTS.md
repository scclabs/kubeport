# train module

**Owner scope:** Distributed training. DDP/MPI/Ray/Torchrun jobs on kube-scheduler + Kueue PodGroup admission, plus sweeps and benchmark suites.

## Boundary rules

- This module may import `apis/`, `pkg/` and the standard library. It may **not**
  import another `modules/*` package or `apiserver/`; `make lint` enforces this with
  `depguard` and will fail the build.
- Anything two modules both need belongs in `apis/` (typed contract) or `pkg/`
  (stateless helper), never in a sibling module.
- Owns the API group `train.scclabs.dev/v1alpha1`, kinds: TrainJob, TrainJobGroup, BenchmarkSuite.
- Deepcopy code is generated: never hand-edit `zz_generated.deepcopy.go`.

## Layout

```
modules/train/
  controller/   reconcilers; one file per kind + a Register(manager)
  pkg/          module-internal helpers (not importable elsewhere by policy)
  AGENTS.md     this file
```

## Dependencies

apis/train, apis/workspace; Kueue (LocalQueue, PodGroup label and annotation, and the group Workload, which it deletes on job delete and retry so Kueue releases the group); kube-scheduler

## Contract

- Owns kinds `TrainJob`, `TrainJobGroup`, `BenchmarkSuite`. `BenchmarkResult`,
  `TrainCheckpoint` and `TrainVolume` are spec/status types, not kinds.
- Emits the master `Service` every rank resolves as its rendezvous point, and
  one pod per rank. The service name is the contract; ranks find each other
  through it, not through environment variables this module also sets.
- `TrainJobGroup` fans a sweep out into member `TrainJob`s and reads back only
  their status. The two never share a control path, which is why a member can
  fail without wedging the group.
- `BenchmarkSuite` drives the thousand-card stress run and reports one
  `BenchmarkResult` per measured point, which is what makes "千卡压测" a status
  field rather than a log to read.
- Both `TrainJob` and `BenchmarkSuite` honour `spec.preemptible`: `kubeutil.ApplyWorkloadQoS`
  routes preemptible jobs onto `kp-spot-opportunistic` priority with the `spot`
  billing label, and `trainpack.IsPodPreempted` records `QUOTA_PREEMPTED` without
  poisoning `status.suspectedBadNodes` (whereas hardware/runtime failures exclude
  bad nodes via affinity across retries).
- Reads outside its own kinds: worker pods and the master Service.

## Tests

- Unit tests next to the code: `go test ./modules/train/...`.
- Integration tests use `pkg/testenv` (envtest) and are gated behind the
  `integration` build tag. Run `make manifests` first — envtest loads the CRDs
  the chart ships, so the chart and the tests can never drift.
- Reconciler tests assert on status conditions, not on log output.
- `pkg/` is the pure layer: no network calls, no cluster reads or writes.
  Anything that talks to the API server belongs in `controller/`. A pure helper
  there without a unit test is unfinished — being testable without a cluster is
  the reason it lives apart from the reconciler at all.

## Change protocol

1. Change `apis/train/v1alpha1` first, then `make generate manifests`.
2. Implement or fix the reconciler, then `go test ./modules/train/...`.
3. `make lint` — a boundary violation is a build failure, not a style nit.
4. Update this file if the module gains a kind or an external dependency.
