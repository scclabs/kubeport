# 网络与对外服务网关模块详细架构设计（`modules/gateway` & `cmd/kp-fileagent`）

- **API Group / Version**：`gateway.scclabs.dev/v1alpha1`
- **前身子项目与原始设计来源**：全量合入 [wutz/sshgateway/api/v1alpha1](https://pkg.go.dev/github.com/wutz/sshgateway/api/v1alpha1) 与 [wutz/sshgateway/pkg/sshgateway](https://pkg.go.dev/github.com/wutz/sshgateway/pkg/sshgateway)（`v0.4.0`）完整三层路由与双跳主机密钥钉死架构、合入 `wutz/fileserver` 在线文件流式传输引擎，并补齐七层 [Kubernetes Gateway API (`HTTPRoute`)](https://gateway-api.sigs.k8s.io/reference/api-types/httproute/) 南北向统一暴露规范
- **底层生态协同**：[Gateway API](https://gateway-api.sigs.k8s.io/)、[Cilium](https://docs.cilium.io/en/stable/) / [Cilium BGP Control Plane](https://docs.cilium.io/en/stable/network/bgp-control-plane/bgp-control-plane/)、`sshpiperd`（`ghcr.io/tg123/sshpiperd:full-v1.6.1`）
- **模块定位**：核心配套底座模块（随 `kp-operator-core` 或 `kp-all-in-one` 运行），统一收敛算力集群南北向四层 SSH 接入、七层 HTTP/HTTPS 推理与交互调试预览暴露，以及持久化卷流式文件管理。

## 1. 原始架构继承与南北向三通道拓扑

在合仓初版原型中，`modules/gateway` 曾被简化为按端口偏移计数的占位控制器，遗失了原 [wutz/sshgateway](https://pkg.go.dev/github.com/wutz/sshgateway/api/v1alpha1) 对标 Kubernetes Gateway API 的核心安全与路由设计。本规范将原 `wutz/sshgateway` 与 `wutz/fileserver` 的完整设计全量恢复并升级：

```mermaid
graph TD
    subgraph "集群外客户端与第三方系统"
        SSHCli["终端 / VS Code / Cursor Remote-SSH<br/>ssh {ws}.{box}@ssh.az1.kubeport.internal"]
        WebUser["浏览器 (Jupyter / TensorBoard / Web UI)"]
        SDK["业务调用方 (OpenAI SDK + API Key)"]
        FileAPI["kpctl storage / kp-apiserver 文件传输客户端"]
    end

    subgraph "集群南北向边缘网关层 (kubeport-system 或专属空间)"
        SSHGW["SSHGateway (Shared / Dedicated)<br/>端口池代理 · pkg/sshacl (acl.json + PROXY Protocol v1/v2)"]
        HTTPGW["HTTPGateway (Kubernetes Gateway API)<br/>TLS 终止 · SecurityPolicy / ClientTrafficPolicy"]
        APIRelay["kp-apiserver 文件代理<br/>(/v1/workspaces/{ws}/volumes/{vol}/fs/{ls,cat,put})"]
    end

    subgraph "租户隔离命名空间 ({workspace})"
        SSHR["SSHRoute (gatewayRef / allowedCIDRs / publicPort)"]
        DBSvc["DevBox Service (:2222 + ExtraPorts)"]
        HTTPR["GatewayRoute -> HTTPRoute<br/>(none | workspace-member /v1/auth/verify | sts-jwt)"]
        ISSvc["InferService Service"]
        FA["kp-fileagent (:8080, 静态 Deployment replicas: 1)"]
    end

    SSHCli --> SSHGW
    SSHGW -.按 SSHRoute 与 pkg/sshacl 匹配转发.-> SSHR --> DBSvc
    WebUser & SDK --> HTTPGW --> HTTPR
    HTTPR --> DBSvc & ISSvc
    FileAPI --> APIRelay --> FA
```

### L3 BGP 直连与 Overlay 集群网络自适应设计

针对物理机房与 [Cilium](https://docs.cilium.io/en/stable/) 部署下的底层网络拓扑，`SSHGateway` 支持切换 `spec.serviceType`：
1. **LoadBalancer（[Cilium BGP](https://docs.cilium.io/en/stable/network/bgp-control-plane/bgp-control-plane/) 或云 LB）**：结合 `externalTrafficPolicy: Local` 保留真实源 IP（专属网关亦同步收敛 `loadBalancerSourceRanges`）。
2. **NodePort / ClusterIP**：支持在无外部 LB 的环境中通过端口区间复用暴露。

## 2. 四层 SSH 网关设计（`SSHGateway` + `SSHRoute` + `pkg/sshacl`）

`gateway.scclabs.dev/v1alpha1` 的四层模块围绕集群级 `SSHGateway`（共享或可计量独占模式）与工作空间命名空间级 `SSHRoute`（端口映射 + 源 IP ACL）协同运行：

| Kind | 作用域 | 核心 Spec 字段（对齐 `apis/gateway/v1alpha1/types.go`） | 核心 Status 与控制机制 |
| :--- | :--- | :--- | :--- |
| `SSHGateway` | **Cluster** | `tenancyMode`（`Shared\|Dedicated`）、`workspace`、`tier`、`billingMode`、`host`、`namespace`、`serviceType`（`LoadBalancer\|NodePort\|ClusterIP`）、`externalTrafficPolicy`（`Local\|Cluster`）、`loadBalancerSourceRanges[]`、`proxyProtocol`、`listenPort`、`portRange`、`externalLabels` | `phase`（`Pending\|Running\|Failed`）、`allocatedPorts`、`serviceName`、`aclConfigMap`、`effectiveSourceRanges`、`conditions`；专属网关配额由 `Workspace.spec.quota.maxDedicatedGateways` 限制，数据面同步渲染 `acl.json` ConfigMap |
| `SSHRoute` | **Namespaced** (`{workspace}`) | `workspace`、`gatewayRef`（可选；留空自动选择空间专属网关或回落共享网关）、`targetKind`（`devbox\|infer\|train\|pod\|service`）、`targetName`、`targetPort`、`protocol`（`tcp\|http\|https`）、`hostname`、`publicPort`、`authMode`（`public-key\|token\|none`）、`allowedCIDRs[]`、`deniedCIDRs[]` | `phase`、`gatewayName`、`url`、`host`、`port`、`resolvedTarget`、`effectiveClientAllowCIDRs`、`effectiveClientDenyCIDRs` |

- **源 IP 保护与 Fail-Closed ACL（`pkg/sshacl`）**：`SSHGateway` 支持配置 `externalTrafficPolicy: Local` 或 `PROXY protocol v1/v2`（防私网 SNAT 丢失源 IP），在握手阶段加载 `acl.json` 并按工作空间策略与路由级 `allowedCIDRs`/`deniedCIDRs` 执行核验（白名单无交集时默认失败关闭 Fail-Closed 拒绝放行）。
- **端口分配收口**：未显式指定 `publicPort` 时由控制器在 `SSHGateway.spec.portRange` 内原子查重并分配，回写 `status.url` / `status.port`。

## 3. 七层 HTTP/HTTPS 路由设计（仅支持 [Kubernetes Gateway API](https://gateway-api.sigs.k8s.io/)）

KubePort 全面放弃传统 Kubernetes `networking.k8s.io/v1` `Ingress`，统一通过集群级 `HTTPGateway` 与工作空间级 `GatewayRoute`（CRD 简称 `gwrt`）编排标准 [`gateway.networking.k8s.io/v1`](https://gateway-api.sigs.k8s.io/reference/api-types/httproute/) `Gateway` 与 `HTTPRoute`；并在集群安装了 [Envoy Gateway](https://gateway.envoyproxy.io/) 时通过 `RESTMapper` 自动生成 `gateway.envoyproxy.io/v1alpha1` `SecurityPolicy` 下发客户端源 IP 授权、JWKS 离线验签与外部鉴权：

| 业务场景 | 路由匹配规则与主机名模板 | 鉴权与流量治理机制 |
| :--- | :--- | :--- |
| **推理服务外部高并发访问** (`InferService`) | `https://{svc}-{ws}.{inferDomain}/v1/*` | 边缘网关通过 `SecurityPolicy`（`jwt`）本地缓存 `GET /v1/.well-known/jwks.json`，**零中心库依赖离线验签** 15 分钟 Ed25519 STS JWT；支持自动 Canary 双 Service 权重切分、可选 GAIE `InferencePool` 后端路由、A/B Header 匹配与 `RequestMirror` 影子流量，并通过 Envoy `BackendTrafficPolicy`（限流/熔断/重试/LB）及 `timeouts.request: 0s` 支撑 SSE 流式长超时 |
| **推理服务账号保护 Web UI** (`InferService`) | `https://ui-{svc}-{ws}.{inferDomain}/*` | 边缘通过 `SecurityPolicy`（`extAuth`）调用 `kp-apiserver` 的 `GET/POST /v1/auth/verify?workspace={ws}`（支持 API Key、会话令牌与 STS JWT 校验及工作空间成员权限验证），仅具备该 `Workspace` 成员角色的用户可访问 |
| **开发机交互式端口预览与 Web 终端** (`DevBox.spec.access.ports`) | `https://{port}-{devbox}-{ws}.{previewDomain}/*` | 通过 `GatewayRoute`（`authMode: sts-jwt|api-key`）配合 `SecurityPolicy` 实现客户端 IP ACL + 身份认证（`api-key` 模式经 `/v1/auth/verify` 兼容 API Key、会话令牌与 STS JWT），并支持 WebSocket 升级（支撑 JupyterLab、TensorBoard、Gradio、Code-Server 零公网裸奔预览） |

> **边缘数据面离线验签与解耦原则**：集群内 Edge SSH Gateway 与 Envoy/Gateway API 推理网关均通过定期同步缓存 `kp-apiserver` 的 `GET /.well-known/jwks.json` 在边缘完成 Ed25519 离线验签（会话/API Key 场景可按需调用轻量无状态 `/v1/auth/verify`），大带宽数据流量直达边缘不经过控制面 API Server；控制面维护重启均不影响线上推理与开发机交互。

### 3.1 共享 / 独占双模式网关与计费模型

`HTTPGateway` 与 `SSHGateway` 均支持两种部署模式（`spec.tenancyMode`）：

| 模式 | 归属与隔离 | 源 IP 访问控制机制 | 计费 (`modules/metering`) |
| :--- | :--- | :--- | :--- |
| **`Shared`（默认共享）** | 集群多工作空间共用 VIP；`HTTPGateway` 可选 `allowedWorkspaces` | HTTP 通过按路由独立下发的 Envoy `SecurityPolicy.spec.authorization` + `ClientTrafficPolicy`（`trustedProxyHops`/`proxyProtocol`）；SSH 通过 `acl.json` + `pkg/sshacl` 在握手期按工作空间/路由拦截 | 免费（不产生独立网关计费） |
| **`Dedicated`（独占）** | 强制绑定单一 `spec.workspace`；默认部署于归属工作空间命名空间，独立 Service/Gateway 名（`kp-ssh-gw-<name>`），`Gateway` `allowedRoutes` 仅允许本空间挂载，受 `Workspace.spec.quota.maxDedicatedGateways` 配额控制 | 除 L7 `SecurityPolicy` / `acl.json` 外，同步将归属工作空间入站允许 CIDR 下推到 `LoadBalancerSourceRanges`（L3/L4 建连前丢包），并可配合 `Workspace.spec.network.gatewayAccessMode=Dedicated` 彻底封堵共享网关入站 | `Collector` 按小时采集 Running 态独占网关产出 `UsageRecord`（`metric: gateway-hour`、`workloadKind: HTTPGateway|SSHGateway`、`instanceType: spec.tier`） |

### 3.2 统一网络访问控制（工作空间一等公民配置 + 单一策略多目标下发）

工作空间通过 `Workspace.spec.network` 直接配置默认网络策略（并自动与工作空间内高级 `NetworkAccessPolicy` 规则合并编译）：

1. **出站默认全通 + 双向跨工作空间默认隔离**：
   - `egressMode` 默认为 `AllowAll`（允许访问所有外部地址），支持切换为 `Allowlist`（仅允许配置 CIDR/域名）、`Blocklist`（黑名单封禁）或 `DenyAll`（完全断外网，仅同空间 + CoreDNS）；
   - `isolateCrossWorkspace` 默认 `true`：
     - **入站侧**：`WorkspaceReconciler` 维护 `kp-ws-baseline-ingress`，仅放行同空间 Pod、`kubeport-system` 控制面（`app.kubernetes.io/part-of=kubeport`）、归属本空间的独占网关 Pod，以及（非 `Dedicated` 模式下）非独占共享网关数据面；
     - **出站侧**：`NetworkAccessPolicyReconciler` 在 Cilium 集群下即使 `AllowAll` 无规则也会下发基线 `CiliumNetworkPolicy`，通过 `egressDeny` 双向阻断跨工作空间 Pod 互访以及云元数据 SSRF 地址 `169.254.169.254/32`；
   - **标准 `NetworkPolicy` 降级**：在 `status.conditions` 如实上报 `DomainsRequireCilium` / `PortBlocklistRequiresCilium` / `PartiallyEnforced`。
2. **七层 HTTP 网关真实客户端源 IP 管控**：
   - `HTTPGatewayReconciler` 在配置 `trustedProxyHops` 或 `proxyProtocol` 时自动下发 Envoy Gateway `ClientTrafficPolicy`；
   - `GatewayRouteReconciler` 合并 `Workspace.spec.network`、`NetworkAccessPolicy` 与路由自身 `allowedCIDRs`/`deniedCIDRs`（黑名单优先），投影到 `HTTPRoute` 注解与 Envoy Gateway `SecurityPolicy`。
3. **四层 SSH 网关源 IP 保留与数据面 ACL 执行（`pkg/sshacl`）**：
   - `SSHGatewayReconciler` 维护入口 `Service`（默认 `externalTrafficPolicy: Local`；独占网关自动收敛 `loadBalancerSourceRanges`）及 `acl.json` ConfigMap；
   - `SSHRouteReconciler` 支持 `spec.gatewayRef`（未填时优先自动绑定工作空间独占 SSH 网关，否则回落共享网关），并写入 `status.gatewayName` 与 `status.effectiveClient*CIDRs`；
   - `pkg/sshacl` 提供支持 PROXY protocol v1/v2 解析与原子热加载 `acl.json` 的连接级/路由级源 IP 门禁执行库。

### 3.3 AI Gateway 模型路由与 Token 级限流扩展（`GatewayRoute.spec.aiGateway`）

在保持根仓库零新增 CRD 的前提下，`GatewayRoute.spec.aiGateway` 为单一 `InferService` 或同一集群内的多后端 LLM 模型提供七层 AI 语义路由与 Token 级流控：

- **双模式自适应（`RESTMapper` 自动探测）**：
  - 当集群安装了 [Envoy AI Gateway](https://aigateway.envoyproxy.io/) CRD（`aigateway.envoyproxy.io/v1alpha1/{AIGatewayRoute,AIServiceBackend}`）时，`GatewayRouteReconciler` 自动生成/维护 `AIServiceBackend` 与 `AIGatewayRoute`（支持多模型规则与加权/优先级后端、Prompt Cache / LLM Schema 适配），并在 `status.aiGatewayMode` 回写 `envoy-ai-gateway`；
  - 若集群仅安装标准 Kubernetes Gateway API / Envoy Gateway（无 Envoy AI Gateway CRD），控制器优雅降级渲染标准 `HTTPRoute` + `BackendTrafficPolicy`（`status.aiGatewayMode: standard-fallback`，条件记录 `AIGatewayReady`），确保无侵入升级。
- **Token 级流控**：`spec.aiGateway.tokenRateLimit` 编译为 `BackendTrafficPolicy` 的 RPM（按请求计数）与 TPM（基于 `x-ai-token-cost` Token Cost 规则 + `0s` 流式长连接超时）策略。
- **物理计量 vs 商业 Token 计费边界**：集群内部 `modules/metering` 的 `UsageRecord` CRD **仅保留低频物理资源切片（如 `gpu-hour`、`gateway-hour`）**，严禁高频按请求写 etcd；商业高频按 Token 计价、OpenAI `/ai/v1/*` 统一数据面、`kp_ai_*` 密钥预算以及与钱包的批结算全部收敛于 [`scclabs/kubeport-cloud`](https://github.com/scclabs/kubeport-cloud/blob/main/docs/ai-gateway.md)。

## 4. 在线文件传输引擎（`cmd/kp-fileagent` & `pkg/volumeio`）

1. **部署形态（静态常驻 Pod）**：
   - 按 `charts/kp-cluster/templates/fileagent.yaml` 部署静态 `replicas: 1` `kp-fileagent` Deployment（挂载获准访问的卷路径），由 `kp-apiserver` 的 `/v1/workspaces/{ws}/volumes/{volume}/fs/{ls,cat,put}`（及 `/v1/volumes/{volume}/fs/{ls,cat,put}`）安全代理请求直达集群内 `kp-fileagent:8080`；
   - *演进规划*：基于空闲检测的 30 分钟缩零与按需唤醒属后续容量优化项。
2. **协议端点与 `pkg/volumeio` 安全边界（对齐 `cmd/kp-fileagent/main.go`）**：
   - `GET /volumes`：列出文件代理已挂载的卷名列表；
   - `GET /volumes/{volume}/ls?path=...`：流式返回目录项元数据（文件名、大小、`mtime`、权限位、是否为符号链接）；
   - `GET /volumes/{volume}/cat?path=...`：读取单文件或将目录流式打包为标准 Tar 流返回（`application/x-tar`）；
   - `POST|PUT /volumes/{volume}/put?path=...&overwrite=true|false`：接收上传文件流或安全解包传入 Tar 归档；底层 `pkg/volumeio/tar.go` 强制执行路径防穿越（`filepath.Clean`）、拒绝绝对路径/特殊设备节点/SUID 位、符号链接目标校验与单次压缩包大小上限，杜绝 Tar-Slip 与目录逃逸。

## 5. 分层验证矩阵

- **L0 纯函数单测**：验证 `gatewaypack`（Shared/Dedicated Service、Envoy `SecurityPolicy`/`ClientTrafficPolicy`、`CiliumNetworkPolicy` 规则与 `169.254.169.254/32` SSRF 规则）、`pkg/sshacl`（PROXY protocol + `acl.json` Fail-Closed 校验）以及 `pkg/volumeio` 对 `../` 与符号链接逃逸的拦截。
- **L1 EnvTest/Controller 单测**：验证专属网关配额 `maxDedicatedGateways` 校验、`Workspace.spec.network` 策略下发、Gateway API 路由绑定状态写回及 `kp-fileagent` API handler。
