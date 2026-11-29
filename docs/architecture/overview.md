# KubePort Architecture Overview

`kubeport` provides a thin, stateless HTTP control plane (`kp-apiserver`) and CLI/MCP client (`kpctl`) on top of any Kubernetes cluster, completely decoupled from individual workload or infrastructure operators.

## Three-Layer Topology

1. **Client & Agent Layer (`kpctl`, MCP, Inspector)**:
   - `kpctl` CLI and `kpctl mcp serve` query `/v1/kinds` and `/v1/openapi.json` to operate on any installed CRD or core kind (`Pod`, `Service`, `PersistentVolumeClaim`, `Namespace`, `Event`) without hardcoded operator SDKs.
   - Built-in single-page OpenAPI 3.1 Inspector (`/` and `/docs`) runs directly inside `kp-apiserver`.
2. **Stateless Gateway (`kp-apiserver`)**:
   - AuthN: Fail-closed static API keys (`--keys-file`), Trusted JWKS Bearer JWTs (`--trusted-jwks-url` / `--trusted-jwt-issuer`), or explicit `--allow-anonymous`.
   - AuthZ: Namespace scoping from caller claims (`identity.Principal.AllowedNamespaces()`), denying disallowed or non-existent namespaces fail-closed.
   - Dynamic Discovery: 30s-TTL + refresh-on-miss Kubernetes Discovery & OpenAPI v3 catalog filtering out `Secret`, `Node`, RBAC, admission webhook, and certificate resources.
   - Generic Actions & Telemetry: Server-Side Apply (`/v1/namespaces/{ns}/apply`), `:suspend` / `:unsuspend` / `:scale`, and 2-hop `ownerReferences` + label-based Pod resolution for `:logs` and `:exec`.
3. **Standalone Cluster Execution Plane (Separate Repositories)**:
   - Cluster operators ([`workspace`](https://github.com/wutz/workspace), [`devpilot`](https://github.com/wutz/devpilot), [`sshgateway`](https://github.com/wutz/sshgateway), [`fileserver`](https://github.com/wutz/fileserver), [`kubemeter`](https://github.com/wutz/kubemeter), [`trainpilot`](https://github.com/wutz/trainpilot), [`imagebuild`](https://github.com/wutz/imagebuild), [`modeldock`](https://github.com/wutz/modeldock), [`inferpilot`](https://github.com/wutz/inferpilot), [`volumetrash`](https://github.com/wutz/volumetrash)) reconcile independently on cluster CRDs (`*.wutz.dev/v1alpha1`) and upstream components ([Kueue](https://github.com/kubernetes-sigs/kueue), [LeaderWorkerSet](https://github.com/kubernetes-sigs/lws), [Gateway API](https://github.com/kubernetes-sigs/gateway-api), [`llm-d`](https://github.com/llm-d/llm-d)). See [Subprojects & Open-Source Ecosystem](./ecosystem.md) for the full dependency map and repository links.
