# KubePort (`kp-apiserver` & `kpctl`)

**KubePort** is a lightweight, zero-database, stateless Kubernetes REST API gateway (`kp-apiserver`), embedded OpenAPI 3.1 Inspector (`/` & `/docs`), and AI-friendly CLI / MCP server (`kpctl`).

Rather than hardcoding or vendoring cluster operators, `kp-apiserver` **dynamically discovers** installed CRDs and OpenAPI v3 schemas from `kube-apiserver`, pairs them with essential core resources (`Namespace`, `Pod`, `Service`, `PersistentVolumeClaim`, read-only `Event`), enforces fail-closed namespace/workspace authorization and raw-Pod protections, and exposes a clean `/v1/namespaces/{namespace}/{collection}` REST contract.

## Architecture Overview

- **`kp-apiserver` (`cmd/kp-apiserver`, `apiserver/`)**:
  - Uses `k8s.io/client-go` (`discovery`, `dynamic`, `openapi`, `typed`) — zero `controller-runtime` or operator dependencies.
  - Dynamically discovers CRDs and OpenAPI v3 schemas (30s TTL + refresh on unknown kind/collection), automatically skipping sensitive core resources (`Secret`, `Node`, etc.) and security groups (`rbac.authorization.k8s.io`, `admissionregistration.k8s.io`, etc.).
  - Enforces `--allow-raw-pods=false` by default (preventing direct Pod creation/mutation while allowing Delete, `:logs`, and `:exec`).
  - Supports static API keys (`--keys-file`), Trusted JWKS Bearer JWTs (`--trusted-jwks-url`, `--trusted-jwt-issuer`), Ed25519 STS token minting (`POST /v1/sts/token` + `/.well-known/jwks.json`), and `/v1/auth/verify` edge forward-auth.
- **`kpctl` (`cmd/kpctl`, `cli/`)**:
  - Universal resource commands (`get`, `describe`, `delete`, `apply`, `logs`, `exec`, `kinds`, `schema`) driven dynamically by `/v1/kinds` and `/v1/openapi.json`.
  - First-class `-n`/`--namespace` targeting (`KP_NAMESPACE`), retaining `--workspace` / `KP_WORKSPACE` compatibility aliases.
  - Built-in STDIO MCP Server (`kpctl mcp serve`) exposing `kp_kinds`, `kp_schema`, `kp_list`, `kp_get`, `kp_apply`, `kp_delete`, `kp_action`, `kp_logs`, and `kp_exec`.
- **Decoupled Operator Ecosystem**:
  - Standalone operators ([`workspace`](https://github.com/wutz/workspace), [`devpilot`](https://github.com/wutz/devpilot), [`sshgateway`](https://github.com/wutz/sshgateway), [`fileserver`](https://github.com/wutz/fileserver), [`kubemeter`](https://github.com/wutz/kubemeter), [`trainpilot`](https://github.com/wutz/trainpilot), [`imagebuild`](https://github.com/wutz/imagebuild), [`modeldock`](https://github.com/wutz/modeldock), [`inferpilot`](https://github.com/wutz/inferpilot), [`volumetrash`](https://github.com/wutz/volumetrash)) live in separate repositories and expose standard `*.wutz.dev/v1alpha1` CRDs discovered automatically by `kp-apiserver`.
  - Multi-cluster federation, commercial IAM, billing wallets, and the React web console live in [`scclabs/kubeport-cloud`](https://github.com/scclabs/kubeport-cloud).

## Subprojects & Open-Source Ecosystem

For the complete dependency matrix across `kp-apiserver`, `kpctl`, cluster operators, and upstream data-plane projects, see [Subprojects & Open-Source Ecosystem](./docs/architecture/ecosystem.md).

| Subproject / Component | Repository | API Group / Role | Purpose |
| --- | --- | --- | --- |
| `kubeport-cloud` | [`scclabs/kubeport-cloud`](https://github.com/scclabs/kubeport-cloud) | Control Plane | Multi-cluster federation, centralized IAM/JWKS, workspace wallets, billing, AI Gateway, and web UI |
| `workspace` | [`wutz/workspace`](https://github.com/wutz/workspace) | `workspace.wutz.dev/v1alpha1` | Tenant namespaces, ResourceQuotas, Cilium/`NetworkPolicy` isolation, Kueue queues, shared storage, public datasets |
| `devpilot` | [`wutz/devpilot`](https://github.com/wutz/devpilot) | `devpilot.wutz.dev/v1alpha1` | Interactive container DevBoxes with rootfs snapshot persistence, PVC `subPath` workspaces, and base image rebase |
| `sshgateway` | [`wutz/sshgateway`](https://github.com/wutz/sshgateway) | `sshgateway.wutz.dev/v1alpha1` | Multi-tenant SSH reverse proxy over [`sshpiper`](https://github.com/tg123/sshpiper) with source IP CIDR ACLs |
| `fileserver` | [`wutz/fileserver`](https://github.com/wutz/fileserver) | `fileserver.wutz.dev/v1alpha1` | On-demand HTTPS/WebDAV volume file service over [`dufs`](https://github.com/sigoden/dufs) with external auth & scale-to-zero |
| `kubemeter` | [`wutz/kubemeter`](https://github.com/wutz/kubemeter) | `metering.wutz.dev/v1alpha1` | Deterministic UTC hourly compute/storage metering, KEP-753 effective resources, GPU/RDMA & Spot attribution |
| `trainpilot` | [`wutz/trainpilot`](https://github.com/wutz/trainpilot) | `trainpilot.wutz.dev/v1alpha1` | Distributed training, Grid/Random sweeps & NCCL benchmarks over [Kubeflow Trainer](https://github.com/kubeflow/trainer) & [Kueue](https://github.com/kubernetes-sigs/kueue) |
| `imagebuild` | [`wutz/imagebuild`](https://github.com/wutz/imagebuild) | `imagebuild.wutz.dev/v1alpha1` | Rootless [BuildKit](https://github.com/moby/buildkit) image builds from Git, inline `Dockerfile`, or `baseImage` + `script` |
| `modeldock` | [`wutz/modeldock`](https://github.com/wutz/modeldock) | `modeldock.wutz.dev/v1alpha1` | [Harbor](https://github.com/goharbor/harbor) / [ModelPack](https://github.com/modelpack/model-spec) model artifact registry & CAS cache mounts |
| `inferpilot` | [`wutz/inferpilot`](https://github.com/wutz/inferpilot) | `inferpilot.wutz.dev/v1alpha1` | Distributed LLM serving & MaaS rate limiting over [`llm-d`](https://github.com/llm-d/llm-d), [LWS](https://github.com/kubernetes-sigs/lws), [KEDA](https://github.com/kedacore/keda), and [vLLM](https://github.com/vllm-project/vllm) |
| `volumetrash` | [`wutz/volumetrash`](https://github.com/wutz/volumetrash) | `volumetrash.wutz.dev` | Retention-based delayed PVC trash cleanup while respecting active pod mounts |

Core open-source foundations used directly by `kp-apiserver`, `kpctl`, and the cluster stack include [Kubernetes (`client-go`, `kube-openapi`)](https://github.com/kubernetes/client-go), [`go-chi/chi`](https://github.com/go-chi/chi), [`spf13/cobra`](https://github.com/spf13/cobra), [MCP](https://github.com/modelcontextprotocol/modelcontextprotocol), [Helm](https://github.com/helm/helm), [Kueue](https://github.com/kubernetes-sigs/kueue), [Kubernetes Gateway API](https://github.com/kubernetes-sigs/gateway-api), [Gateway API Inference Extension](https://github.com/kubernetes-sigs/gateway-api-inference-extension), [Envoy AI Gateway](https://github.com/envoyproxy/ai-gateway), [Cilium](https://github.com/cilium/cilium), and [Kubebuilder / `controller-runtime`](https://github.com/kubernetes-sigs/controller-runtime) (in standalone operators only).

## Quick Start

```bash
# Verify, build kpctl & kp-apiserver, run unit/boundary tests, and lint
make verify build test lint

# Render and validate the Helm chart
helm lint charts/kp-cluster
helm template kp charts/kp-cluster >/dev/null
```

Deploy `kp-apiserver` via Helm:

```bash
helm install kp charts/kp-cluster -n kubeport-system --create-namespace \
  --set api.clusterName=local \
  --set api.keysSecret=kp-api-keys
```

Drive the cluster with `kpctl`:

```bash
kpctl auth login --server https://api.example.com --api-key kp_sk_...
kpctl kinds
kpctl schema DevBox
kpctl apply -f devbox.yaml -n team-a --wait
kpctl get pods -n team-a
kpctl logs devbox/my-box -n team-a --tail 100
kpctl exec pod/worker-0 -n team-a -- nvidia-smi
```

## Documentation

- [Documentation Index](./docs/README.md)
- [Architecture Overview](./docs/architecture/overview.md)
- [Subprojects & Open-Source Ecosystem](./docs/architecture/ecosystem.md)
- [Security & Admission](./docs/architecture/security-and-admission.md)
- [API Integration Reference](./docs/deployment/api-integration-reference.md)
- [Agent Development Guide](./AGENTS.md)
