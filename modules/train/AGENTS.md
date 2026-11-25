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
  field rather than a log to read. A step that reports no number did not pass,
  it merely finished: it is recorded with `passed: false`.
- A step's `scalingEfficiency` is its metric over the first step's, and it is
  reported **only** for a metric whose scaling law this module owns —
  `bus-bandwidth`, which nccl-tests already normalises by rank, so 1 means the
  fabric lost nothing. A metric a payload reported in its own marker is left
  unset: whether it should stay flat or climb with workers is the payload's to
  state, and guessing it from the name would publish one field meaning two
  things. `trainpack.ScalingEfficiency` is the whole rule.
- The number itself is the one thing this module reads *out of* a log, and it
  reads it as input. The payload is a third-party binary — nccl-tests, or
  whatever the image runs — with no status field to write and no API to call, so
  its own output is the only channel it has. `TrainJobReconciler` reads it on the
  pass that first computes `Succeeded`, because a terminal job is never
  reconciled again and a number left behind in a log is a number nobody will
  ever read: termination message first, then the log tail of up to three ranks in
  rank order, recorded in `status.metrics`. Two things count as a report —
  nccl-tests' `Avg bus bandwidth` footer, and `{"metric":{...}}` on its own line
  for every other payload; `trainpack.MeasureMetric` is the whole parser. "Status,
  not logs" governs what this module *reports*, not what it may read.
- Both `TrainJob` and `BenchmarkSuite` honour `spec.preemptible`: `kubeutil.ApplyWorkloadQoS`
  routes preemptible jobs onto `kp-spot-opportunistic` priority with the `spot`
  billing label, and `trainpack.IsPodPreempted` records `QUOTA_PREEMPTED` without
  poisoning `status.suspectedBadNodes` (whereas hardware/runtime failures exclude
  bad nodes via affinity across retries).
- Reads outside its own kinds: worker pods, the master Service, and worker pod
  logs (the measurement channel above).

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
