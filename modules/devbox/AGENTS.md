# devbox module

**Owner scope:** Interactive development containers (`DevBox`) with flat platform-native scheduling/placement, zero-config smart defaults, persistent OverlayFS root disks (`kp-devbox-init`), built-in SSH access (`sshhost`), and unified platform/PVC volume mounts.

## Boundary rules

- This module may import `apis/`, `pkg/`, `k8s.io/...`, `sigs.k8s.io/controller-runtime/...`, and Go stdlib. It may **not** import another `modules/*` package or `apiserver/`; `make lint` (`depguard`) and `go test ./test/boundary/...` enforce this and fail the build on violations.
- Anything shared across modules belongs in `apis/` (typed contract / `wellknown` constants) or `pkg/` (stateless helpers such as `pkg/kubeutil`), never in a sibling module.
- Owns the API group `devbox.scclabs.dev/v1alpha1`, kind: `DevBox`.
- Deepcopy code and CRD manifests are generated: never hand-edit `zz_generated.deepcopy.go` or generated CRDs under `charts/kp-cluster/crds/`.

## Layout

```text
modules/devbox/
  controller/
    register.go               manager registration + RBAC/watches (Workspace, PVC, ResourcePool, InstanceType)
    devbox_controller.go      reconciler: smart defaults, queue/volume validation, PVC/Pod/Service sync, idle suspend
  pkg/
    devboxpack/               pure builders (SelectDefaultImage, SelectCompatiblePool, SelectDefaultInstanceType, ResolveVolumeMount, Pod, Service, SystemDiskPVC, PodSpecHash)
    initroot/                 kp-devbox-init PID-1 wrapper: OverlayFS rootfs over system disk + bind-mount fallback
    sshhost/                  built-in Go SSH server (:22) + activity heartbeat (/run/kubeport/ssh-activity) + authorized_keys hot-reload
  AGENTS.md                   this file
```

## Dependencies

`apis/devbox`, `apis/image`, `apis/workspace`, `apis/wellknown`, `pkg/kubeutil`, Kubernetes core `Pod`/`Service`/`Secret`/`PersistentVolumeClaim` + `storage.k8s.io/v1` `VolumeAttachment`.

## Contract

- **Direct platform-native spec (no translation layer):** `DevBoxSpec` shares the same flat placement contract as `TrainJob` and `InferService` (`workspace`, `image`, `resourcePool`, `instanceType`, `queue`, `priority`, `volumes[]`). Resolved effective values are always surfaced in `status.activeImage`, `status.resourcePool`, `status.instanceType`, and `status.queue`, alongside placement labels (`workspace.scclabs.dev/{name,resource-pool,instance-type}`) and Kueue queue labels on owned `Pod`s.
- **Smart zero-config defaults:** When optional fields are omitted at creation time:
  - `image` defaults to the cluster default/recommended `ClusterImage`;
  - `instanceType` defaults via `devboxpack.SelectDefaultInstanceType` (smallest compatible CPU flavor);
  - `resourcePool` defaults via `devboxpack.SelectCompatiblePool` using workspace allowlists;
  - `queue` defaults to `wellknown.QueueOnDemand` (`"ondemand"`); `wellknown.QueueSpot` (`"spot"`) is rejected via `kubeutil.ValidateQueueAdmission`.
- **Native PVC volume mounts (`volumes[]`):** Each `DevBoxVolume` (`{claimName, mountPath?, subPath?, readOnly?}`) directly references a `PersistentVolumeClaim` in `db.Namespace` (`CloudDisk` `kp-clouddisk-*`, projected `SharedVolume` `kp-sharedvolume-*`, `PublicData` `kp-publicdata-*`, or user PVCs). Direct mounting of `<devbox>-system` is rejected; `kp-publicdata-*` forces `readOnly: true`; missing `kp-sharedvolume-*`/`kp-publicdata-*` PVCs wait in `Pending` (`VolumeNotFound`); and platform projection annotations (`storage.scclabs.dev/subpath-prefix`, `storage.scclabs.dev/read-only`, `storage.scclabs.dev/default-mount-path`) stamped by `modules/storage` are enforced automatically.
- **Persistent system disk (`spec.systemDisk`, default `100GiB`, or `InstanceType.spec.systemDiskGiB`):** Groups `sizeGiB`, `storageClassName` (defaults to `KP_DEVBOX_SYSTEM_DISK_STORAGE_CLASS` when omitted, immutable once set via CEL), `persistWorkspace`, and `retentionDaysAfterStop` (`0` disables auto-release) on the ReadWriteOnce `<devbox>-system` PVC (grow-only, monotonic size CEL rule) mounted at `/mnt/.kp-rootdisk`:
  - `upper/` — writable OverlayFS upperdir exported on `ImageBuild` `Snapshot` (`:commitImage`);
  - `work/` — OverlayFS workdir;
  - `etc-ssh/` — host keys persisted across container restarts;
  - `workspace/` — mounted directly at `/workspace` (unless `systemDisk.persistWorkspace: false` or a user volume mounts `/workspace`) so user code stays out of `upper/` and survives image changes.
- **Access & lifecycle (`spec.access`, `spec.lifecycle`):**
  - `spec.access.ssh` (`{enabled?, publicKeys?}`) configures built-in SSH on port `22` (`sshhost`) and hot-reloads `<devbox>-hostkey` without pod restarts;
  - `spec.access.ports[]` (`[{name, port, protocol?: HTTP|GRPC}]`) exposes named ports on the DevBox Service (`appProtocol`: `http` / `kubernetes.io/h2c`) and populates structured URLs in `status.endpoints.{ssh,ports}` (alongside `status.sshHost`/`status.sshPort`);
  - `spec.lifecycle` (`{idleShutdownMinutes?, maxRuntimeHours?}`) drives automatic suspension (`IdleTimeout` / `MaxRuntimeExceeded`) and transitions through `Stopping` → `Paused` with `status.{startedAt,stoppedAt,scheduledReleaseTime}`, deleting expired boxes when `systemDisk.retentionDaysAfterStop > 0`;
  - `status.{startingStep,message,rebaseCount}` report granular startup progress and completed annotation-triggered rebases, while `spec.env` blocks reserved `KP_*` / `KUBEPORT_*` overrides via CEL and controller validation.
