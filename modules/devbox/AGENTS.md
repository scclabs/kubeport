# devbox module

**Owner scope:** Interactive development containers (`DevBox`) with persistent OverlayFS root disks (`kp-devbox-init`), built-in SSH access (`sshhost`), and standard Kubernetes PVC mounts.

## Boundary rules

- This module is **standalone Control Plane / Runtime agnostic**: it may ONLY import `apis/devbox`, `apis/wellknown`, `pkg/*`, `k8s.io/...`, `sigs.k8s.io/controller-runtime/...`, and Go stdlib.
- It must **never** import `apis/workspace`, `apis/storage`, `apis/gateway`, `apis/image`, another `modules/*`, or `apiserver/`.
- Platform abstractions (ResourcePool, InstanceType, Workspace pool access, SharedVolume, PublicData, Kueue labels, workspace authorized_keys & imagePullSecrets) are compiled down into standalone `DevBoxSpec` + `metadata.labels`/`spec.podLabels` by `apiserver/devbox_translate.go` or supplied directly by standalone Kubernetes users.

## Layout

```
modules/devbox/
  controller/   DevBoxReconciler (Pod, Service, HostKey Secret, SystemDisk PVC)
  pkg/
    devboxpack/ pure builders (Pod, Service, SystemDiskPVC, AuthorizedKeysData, PodSpecHash)
    initroot/   PID-1 OverlayFS assembly, submount migration, pivot_root, opaque xattr snapshot, supervisor
    sshhost/    built-in ed25519 SSH server with per-login authorized_keys reload
  AGENTS.md     this file
```

## Storage & RootFS layout

- `<devbox>-system` PVC (`ReadWriteOnce`, default `100Gi`) is mounted at `/mnt/.kp-rootdisk` and holds:
  - `upper/` — writable OverlayFS delta (packages, `/root`, `/home`, `/etc`, etc.; snapshotted on commit).
  - `work/` — OverlayFS kernel workdir.
  - `merged/` — live OverlayFS root swapped to `/` via `pivot_root`.
  - `.meta/` — `base-image.json`, `generation.json`, `opaque-dirs.json` (mounted read-only by `image-helper` on snapshot).
  - `workspace/` — mounted directly at `/workspace` (when `rootDisk.persistWorkspace != false` and no user PVC overrides `/workspace`) so user code stays out of `upper/` and survives image rebases.
- `/tmp` and `/var/tmp` use ephemeral `emptyDir`s; `/dev/shm` uses a memory-backed `emptyDir` sized via `resources.shmRatio` (default `0.5`, floor `64Mi`).
- `volumes[]` mounts standard Kubernetes PVCs only (`claimName`, `mountPath`, `subPath`, `readOnly`).

## Dependencies

`apis/devbox`, `apis/wellknown`, `pkg/kubeutil`, Kubernetes core Pod/Service/Secret/PVC + optional `storage.k8s.io/v1` `VolumeAttachment`.
