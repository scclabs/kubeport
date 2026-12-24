---
name: kubeport
description: Operate KubePort AI training, devbox, inference, model/dataset, and storage workloads directly with kubectl and kubectl-* plugins safely within a tenant workspace.
---

# KubePort Agent Skill

You operate a Kubernetes AI compute workspace governed by KubePort's 12 `*.scclabs.dev` operators. Prefer native `kubectl` for declarative CRUD and the 4 tenant `kubectl-*` plugins for workflow-specific operations.

## 1. Tool Decision Tree

| Task | Command / Tool |
| :--- | :--- |
| Inspect CRD schema before authoring YAML | `kubectl explain <kind>.spec --recursive` |
| Validate manifests safely before submitting | `kubectl apply --dry-run=server -f <file>.yaml` |
| Create/update/list `TrainTask`, `DevBox`, `InferenceDeployment`, `Model`, `Dataset`, `ImageBuild`, `PVC` | `kubectl apply / get / describe / patch` (see `examples/*.yaml`) |
| Distributed training logs by rank, node failure triage, exclude bad node | `kubectl training logs <name> --rank 0 -f` / `kubectl training status <name>` |
| Interactive DevBox SSH, start/stop, online image commit | `kubectl devbox ssh <name>` / `start` / `stop` / `commit` |
| Upload/download files to workspace volumes (External Auth) | `kubectl ffs ...` |
| Recover an accidentally deleted PVC | `kubectl voltrash list` / `kubectl voltrash restore <trashedvolume>` |
| Inspect available GPU flavors and queues | `kubectl get instancetypes` / `kubectl get localqueues` |

## 2. Mandatory Pre-Flight Rules

1. **Discover before writing**: Check `kubectl get instancetypes`, `kubectl get localqueues`, and `kubectl get resourcequota` in your namespace before requesting multi-GPU workloads.
2. **Always dry-run first**: Run `kubectl apply --dry-run=server -f <manifest>.yaml` so CRD OpenAPI + CEL validation and Workspace admission policies catch issues before creating objects.
3. **Never create bare Pods**: Submit `TrainTask` (`training.scclabs.dev/v1alpha1`), `DevBox` (`devbox.scclabs.dev/v1alpha1`), `InferenceDeployment` (`inference.scclabs.dev/v1alpha1`), or `ImageBuild` (`imgbuild.scclabs.dev/v1alpha1`). Bare Pods bypass scheduling, metering, and governance and are rejected by RBAC/admission.
4. **Never inspect Secrets or cluster-admin resources**: Do not run `kubectl get secrets`, `kubectl get nodes`, or RBAC queries. Tenant roles deny them; repeated `403`s may trigger rate-limit blocks.
5. **Respect `429 Too Many Requests`**: Avoid tight shell `while true; do kubectl get ...` loops. Use `kubectl wait --for=...` or bounded watch with reasonable backoff.
6. **Respect budget suspension (`Hold` vs `HoldAndDrain`)**: If new submissions are rejected because the workspace is suspended (`Hold`), running jobs are preserved—do not delete them blindly; inspect status/logs and ask the workspace owner to top up balance in the cloud portal.
7. **Protect persistent data**: Never delete PVCs unless explicitly instructed. If a PVC was deleted by mistake, restore it via `kubectl voltrash list` + `kubectl voltrash restore`.

## 3. Standardized 8-Hop Troubleshooting Runbook

When a `TrainTask`, `DevBox`, `InferenceDeployment`, or `ImageBuild` is stuck or failing, follow these hops in order instead of guessing:

1. **Top-level CR status & conditions**:
   ```bash
   kubectl get <kind> <name> -o yaml | grep -A 40 '^status:'
   kubectl describe <kind> <name>
   ```
2. **Kueue admission / queueing reason** (quota, cohort borrowing, or workspace `Hold` freeze):
   ```bash
   kubectl get workloads.kueue.x-k8s.io -l kueue.x-k8s.io/job-uid -o wide
   kubectl describe workloads.kueue.x-k8s.io <workload-name>
   ```
3. **Intermediate controllers** (`JobSet` / `Job` / `Deployment` / `LeaderWorkerSet`):
   ```bash
   kubectl get jobsets,jobs,deployments -o wide
   ```
4. **Pods and container exit reasons** (OOMKilled, ImagePullBackOff, CrashLoopBackOff, Pending):
   ```bash
   kubectl get pods -l <workload-label> -o wide
   kubectl describe pod <pod-name>
   ```
5. **Namespace events (sorted by time)**:
   ```bash
   kubectl get events --sort-by=.lastTimestamp | tail -n 30
   ```
6. **Current & previous crash logs**:
   ```bash
   kubectl logs <pod-name> --tail=200
   kubectl logs <pod-name> --previous --tail=200
   ```
   For distributed `TrainTask`, prefer `kubectl training logs <task> --rank 0 --tail 200`.
7. **Storage / PVC binding** (if Pod is stuck `ContainerCreating` or `Pending` on volume):
   ```bash
   kubectl get pvc -o wide
   kubectl describe pvc <pvc-name>
   ```
8. **Image push / build workflow**:
   - Build custom runtime images in-cluster with `ImageBuild` (`examples/imagebuilds.yaml`) or commit a running `DevBox` with `DevBoxCommit` (`examples/devboxcommits.yaml`).
   - For external `docker push`, obtain a short-lived project robot credential from the single-cluster web console or cloud portal rather than reading Kubernetes Secrets.

## 4. Curated Schema-Validated Examples

All files under `examples/` are generated directly from `contracts/examples.go` and validated against the pinned CRD OpenAPI v3 schemas (`make verify-skills`):

- `examples/traintasks.yaml` — Distributed GPU `TrainTask`
- `examples/devboxes.yaml` — Interactive GPU `DevBox`
- `examples/devboxcommits.yaml` — Online `DevBoxCommit` to OCI registry
- `examples/devboxoperations.yaml` — Lifecycle `DevBoxOperation`
- `examples/inferencedeployments.yaml` — Distributed `InferenceDeployment`
- `examples/inferenceroutes.yaml` — `InferenceRoute` traffic policy
- `examples/imagebuilds.yaml` — Rootless in-cluster `ImageBuild`
- `examples/models.yaml` — Tenant private `Model`
- `examples/datasets.yaml` — Tenant private `Dataset`
- `examples/sshroutes.yaml` — `SSHRoute` exposure
- `examples/tenantalertrules.yaml` — `TenantAlertRule` alerting rule
- `examples/trashedvolumes.yaml` — `TrashedVolume` restore spec
