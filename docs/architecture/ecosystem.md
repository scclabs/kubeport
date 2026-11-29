# Subprojects & Open-Source Ecosystem

KubePort (`kp-apiserver` & `kpctl`) acts as a zero-database, stateless Kubernetes REST API gateway and CLI/MCP control plane. It stays decoupled at compile time from cluster operators and data-plane runtimes, discovering installed `*.wutz.dev` and upstream cluster CRDs dynamically via Kubernetes Discovery and OpenAPI v3.

---

## 1. Platform Control-Plane Repositories

| Repository | Scope | Purpose |
| --- | --- | --- |
| [`scclabs/kubeport`](https://github.com/scclabs/kubeport) | Single-cluster API gateway, CLI & MCP | Stateless REST server (`kp-apiserver`), embedded zero-build OpenAPI 3.1 Inspector (`/` & `/docs`), Ed25519 STS + forward-auth (`/v1/auth/verify`), universal CLI & STDIO MCP server (`kpctl`), and cluster Helm chart (`charts/kp-cluster`). |
| [`scclabs/kubeport-cloud`](https://github.com/scclabs/kubeport-cloud) | Multi-cluster commercial control plane | Multi-cluster registration & reverse proxy over `kp-apiserver`, centralized IAM & Ed25519 JWKS delegation (`--trusted-jwks-url`), workspace wallets & incremental billing, GPU quota orders (`ResourcePoolOrder`), OpenAI-compatible AI Gateway (`/ai/v1`), and React web console. |

---

## 2. Standalone Cluster Operator Subprojects (`*.wutz.dev`)

Each operator below runs independently in the Kubernetes execution plane (`allowedAPIGroups` in [charts/kp-cluster/values.yaml](../../charts/kp-cluster/values.yaml)) and is discovered dynamically at runtime by `kp-apiserver`:

| Subproject Repository | API Group / CRDs | Purpose |
| --- | --- | --- |
| [`wutz/workspace`](https://github.com/wutz/workspace) | `workspace.wutz.dev/v1alpha1` (`Workspace`, `InstanceType`, `PublicDataset`, `StorageConfig`) | Provisions isolated multi-tenant namespaces, `ResourceQuota`/`LimitRange`, `CiliumNetworkPolicy`/`NetworkPolicy` isolation, Kueue queues (`ClusterQueue`, `LocalQueue`, `ResourceFlavor`, `Cohort`), shared RWX storage, and public datasets. |
| [`wutz/devpilot`](https://github.com/wutz/devpilot) | `devpilot.wutz.dev/v1alpha1` (`DevBox`, `Environment`, `DevImage`) | Manages interactive AI container development environments with containerd snapshot persistence on stop, PVC `subPath` workspace mounts, and one-shot base image rebasing. |
| [`wutz/sshgateway`](https://github.com/wutz/sshgateway) | `sshgateway.wutz.dev/v1alpha1` (`SSHGateway`, `SSHRoute`) | Exposes SSH ingress in front of DevBoxes and training workloads via `sshpiper`, enforcing public-key authentication, source IP CIDR ACLs, and client IP preservation (`externalTrafficPolicy: Local`). |
| [`wutz/fileserver`](https://github.com/wutz/fileserver) | `fileserver.wutz.dev/v1alpha1` (`FileServer`) | Serves namespace PVCs over HTTPS/WebDAV via `dufs` on demand, supporting explicit `volumeMounts`/`subPath`, external forward-auth, and idle scale-to-zero. |
| [`wutz/kubemeter`](https://github.com/wutz/kubemeter) | `metering.wutz.dev/v1alpha1` (`ResourceMeter`, `ResourceUsage`) | Meters requested/effective CPU, memory, GPU, RDMA, and PVC usage with deterministic UTC hourly window slicing, KEP-753 in-place resize tracking, and Spot/Workspace dimensions for downstream billing. |
| [`wutz/trainpilot`](https://github.com/wutz/trainpilot) | `trainpilot.wutz.dev/v1alpha1` (`TrainTask`, `TrainTaskGroup`, `BenchmarkSuite`) | Orchestrates distributed AI training, Grid/Random hyperparameter sweeps, and multi-node NCCL benchmark suites on top of Kubeflow Trainer v2 and Kueue gang scheduling, with fault restart, node quarantine, and per-segment accounting. |
| [`wutz/imagebuild`](https://github.com/wutz/imagebuild) | `imagebuild.wutz.dev/v1alpha1` (`ImageBuild`) | Builds container images in-cluster using rootless BuildKit from Git contexts, inline `Dockerfile`s, or Dockerfile-less `baseImage` + `script` recipes and pushes to OCI registries. |
| [`wutz/modeldock`](https://github.com/wutz/modeldock) | `modeldock.wutz.dev/v1alpha1` (`ModelArtifact`, `ModelCache`, `ModelSyncJob`) | Neutral model asset registry and CAS cache pre-warmer backed by Harbor (OCI v1.1 / ModelPack), providing zero-copy read-only `subPath` model mounts shared by `devpilot`, `trainpilot`, and `inferpilot`. |
| [`wutz/inferpilot`](https://github.com/wutz/inferpilot) | `inferpilot.wutz.dev/v1alpha1` (`InferenceService`, `LoRABinding`, `RolloutChannel`, `ModelRoute`, `TokenRateLimitPolicy`) | Distributed LLM inference & MaaS operator compiling single-node `Deployment`s, multi-node `LeaderWorkerSet`s, and P/D-disaggregated pools with `llm-d` EPP routing, dynamic Multi-LoRA adapters, RL RDMA weight sync barriers, and per-user RPM/TPM rate limiting. |
| [`wutz/volumetrash`](https://github.com/wutz/volumetrash) | `volumetrash.wutz.dev` | Enforces retention and delayed garbage collection on trashed PVCs (`fileserver.wutz.dev/ignore=true`), postponing deletion while active pods still mount the volume. |

---

## 3. Direct Open-Source Libraries & Tooling (`scclabs/kubeport`)

Core open-source dependencies compiled into `kp-apiserver`, `kpctl`, or used directly to build and deploy `scclabs/kubeport`:

| Project / Module | Repository | Purpose in `kubeport` |
| --- | --- | --- |
| Kubernetes / `client-go` / `api` / `apimachinery` | [`kubernetes/kubernetes`](https://github.com/kubernetes/kubernetes) ([`client-go`](https://github.com/kubernetes/client-go)) | Core Kubernetes CRUD, Discovery + Dynamic client, Server-Side Apply, Pod log streaming, and SPDY/WebSocket `:exec` transport in `kp-apiserver`. |
| `kube-openapi` & `gnostic-models` | [`kubernetes/kube-openapi`](https://github.com/kubernetes/kube-openapi) / [`google/gnostic-models`](https://github.com/google/gnostic-models) | Parses cluster OpenAPI v3 schemas to synthesize `/v1/openapi.json` (OpenAPI 3.1) and power `kpctl schema` and the embedded Inspector. |
| `chi` | [`go-chi/chi`](https://github.com/go-chi/chi) | Lightweight composable HTTP router and middleware stack in `apiserver/server`. |
| `cobra` & `pflag` | [`spf13/cobra`](https://github.com/spf13/cobra) / [`spf13/pflag`](https://github.com/spf13/pflag) | Command hierarchy and POSIX flag parsing for `kpctl` and `kp-apiserver`. |
| `sigs.k8s.io/yaml` | [`kubernetes-sigs/yaml`](https://github.com/kubernetes-sigs/yaml) | YAML-to-JSON conversion for multi-document `kpctl apply` and `-o yaml` output rendering. |
| `spdystream` & `gorilla/websocket` | [`moby/spdystream`](https://github.com/moby/spdystream) / [`gorilla/websocket`](https://github.com/gorilla/websocket) | Multiplexed streaming transport dependencies underlying `client-go` `remotecommand` for `:exec`. |
| Model Context Protocol (MCP) | [`modelcontextprotocol/modelcontextprotocol`](https://github.com/modelcontextprotocol/modelcontextprotocol) | STDIO JSON-RPC tool contract implemented by `kpctl mcp serve` for AI coding agents. |
| Helm | [`helm/helm`](https://github.com/helm/helm) | Packaging, linting, and templating engine for `charts/kp-cluster` and standalone operator charts. |

---

## 4. Cluster Scheduling, Networking, Gateway & Runtime Open-Source Projects

Upstream Kubernetes SIG, CNCF, and specialized open-source components orchestrated by the standalone `*.wutz.dev` operators or exposed through `kp-apiserver`:

| Open-Source Project | Upstream Repository | API Group / Layer | Purpose in Ecosystem |
| --- | --- | --- | --- |
| Kubebuilder & `controller-runtime` | [`kubernetes-sigs/kubebuilder`](https://github.com/kubernetes-sigs/kubebuilder) / [`controller-runtime`](https://github.com/kubernetes-sigs/controller-runtime) | Operator SDK | Scaffolds reconcilers, webhooks, envtest suites, and CRD/RBAC manifests in all standalone `*.wutz.dev` operators (`kp-apiserver` itself has zero `controller-runtime` dependency). |
| Kueue | [`kubernetes-sigs/kueue`](https://github.com/kubernetes-sigs/kueue) | `kueue.x-k8s.io` | Quota management, fair sharing, and gang scheduling queues used by `workspace`, `devpilot`, `trainpilot`, and `inferpilot`. |
| LeaderWorkerSet (LWS) | [`kubernetes-sigs/lws`](https://github.com/kubernetes-sigs/lws) | `leaderworkerset.x-k8s.io` | Multi-host leader/worker pod group primitive used by `inferpilot` for multi-node tensor/pipeline-parallel LLM serving. |
| Kubernetes Gateway API | [`kubernetes-sigs/gateway-api`](https://github.com/kubernetes-sigs/gateway-api) | `gateway.networking.k8s.io` | North-south `Gateway` and `HTTPRoute` ingress for `charts/kp-cluster` (`api.gateway.enabled`) and `inferpilot` `ModelRoute`s. |
| Gateway API Inference Extension & `llm-d` | [`kubernetes-sigs/gateway-api-inference-extension`](https://github.com/kubernetes-sigs/gateway-api-inference-extension) / [`llm-d/llm-d`](https://github.com/llm-d/llm-d) | `inference.networking.k8s.io` | `InferencePool` and Endpoint Picker (EPP) KV-cache/LoRA-aware LLM request routing orchestrated by `inferpilot`. |
| Envoy AI Gateway & Envoy Proxy | [`envoyproxy/ai-gateway`](https://github.com/envoyproxy/ai-gateway) / [`envoyproxy/envoy`](https://github.com/envoyproxy/envoy) | North-south AI gateway | OpenAI-compatible AI Gateway, `/v1/auth/verify` forward-auth consumer, and token rate-limiting data plane. |
| Kubeflow Trainer & JobSet | [`kubeflow/trainer`](https://github.com/kubeflow/trainer) / [`kubernetes-sigs/jobset`](https://github.com/kubernetes-sigs/jobset) | `trainer.kubeflow.org`, `jobset.x-k8s.io` | Distributed training (`TrainJob`, `TrainingRuntime`) and multi-job Pod group execution engine underlying `trainpilot`. |
| Cilium | [`cilium/cilium`](https://github.com/cilium/cilium) | `cilium.io` | eBPF CNI and `CiliumNetworkPolicy` tenant L3/L4 isolation compiled by `workspace`. |
| KEDA | [`kedacore/keda`](https://github.com/kedacore/keda) | `keda.sh` | Metric-driven `ScaledObject` autoscaling (including scale-to-zero) generated by `inferpilot`. |
| vLLM / SGLang / Triton Inference Server | [`vllm-project/vllm`](https://github.com/vllm-project/vllm) / [`sgl-project/sglang`](https://github.com/sgl-project/sglang) / [`triton-inference-server/server`](https://github.com/triton-inference-server/server) | Model serving engines | High-throughput LLM and multi-model serving containers orchestrated by `inferpilot`. |
| containerd | [`containerd/containerd`](https://github.com/containerd/containerd) | Node CRI runtime | Commits rootfs filesystem snapshots when stopping `DevBox` containers in `devpilot`. |
| BuildKit | [`moby/buildkit`](https://github.com/moby/buildkit) | Image builder | Rootless daemonless container image builds run by `imagebuild`. |
| Harbor & CNCF ModelPack | [`goharbor/harbor`](https://github.com/goharbor/harbor) / [`modelpack/model-spec`](https://github.com/modelpack/model-spec) | OCI registry & spec | Stores immutable container images (`imagebuild`) and OCI v1.1 ModelPack artifacts synced/cached by `modeldock`. |
| `sshpiper` | [`tg123/sshpiper`](https://github.com/tg123/sshpiper) | SSH proxy daemon | Username & public-key SSH reverse proxy driven by `sshgateway`. |
| `dufs` | [`sigoden/dufs`](https://github.com/sigoden/dufs) | File/WebDAV server | Lightweight HTTPS file browser and transfer server driven by `fileserver`. |
