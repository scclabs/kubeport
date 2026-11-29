# Logs, Exec & Diagnostics

`kpctl` and `kp-apiserver` support diagnostics on both raw `Pod`s and higher-level CRDs (`DevBox`, `TrainTask`, `InferenceService`, etc.):

- **Logs**:
  ```bash
  kpctl logs pod/worker-0 -n team-a --tail 200 --previous
  kpctl logs devbox/my-box -n team-a --follow
  ```
- **Non-interactive Exec**:
  ```bash
  kpctl exec pod/worker-0 -n team-a -- nvidia-smi
  kpctl exec trainjob/run-1 -n team-a --rank 0 -- ps aux
  ```
- **Server Resolution**: `kp-apiserver` automatically traverses up to 2 levels of Kubernetes `ownerReferences` and standard rank/job labels to locate target Pods cleanly.
