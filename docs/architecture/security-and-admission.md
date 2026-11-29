# Security & Authorization Model

`kp-apiserver` enforces defense-in-depth with fail-closed defaults:

1. **Authentication (`apiserver/auth`)**:
   - Refuses to start unless `--keys-file`, `--trusted-jwks-url`, or `--allow-anonymous` is explicitly provided.
   - Extracts optional `namespaces` (or legacy `workspaces`) scope claims onto `identity.Principal`.
2. **Fail-Closed Namespace Authorization (`apiserver/namespace_scope.go`)**:
   - If a principal carries explicit namespace restrictions (including empty `[]`), any cross-namespace request returns `403`.
   - Cluster-scoped writes and cluster-wide listings require unrestricted (`*` / nil) principal scope.
   - Namespaced requests verify that the target Kubernetes `Namespace` exists before forwarding mutations.
3. **Sensitive Resource Exclusion (`apiserver/discovery.go` & `charts/kp-cluster`)**:
   - Core v1 allowlist is strictly `{Namespace, Pod, Service, PersistentVolumeClaim, Event}` (read-only `Event`).
   - Discovery skips `rbac.authorization.k8s.io`, `admissionregistration.k8s.io`, `authentication.k8s.io`, `authorization.k8s.io`, `certificates.k8s.io`, `coordination.k8s.io`, and `apiregistration.k8s.io`.
   - Helm ClusterRole never grants `secrets` or `rbac.authorization.k8s.io`.
4. **Raw Pod Guard (`--allow-raw-pods`)**:
   - Direct `Pod` create, patch, and apply mutations are denied by default (`--allow-raw-pods=false`) so workloads are submitted via higher-level CRDs. Pod deletion, `:logs`, and `:exec` remain enabled for troubleshooting.
