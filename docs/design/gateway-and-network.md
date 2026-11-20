# 网络与对外服务网关模块设计文档（`modules/gateway` & `cmd/kp-fileagent`）

- **API Group / Version**：`gateway.scclabs.dev/v1alpha1`
- **前身子项目来源与补齐定位**：整合自原 SSH 网关项目 `https://github.com/wutz/sshgateway`（[api/v1alpha1](https://pkg.go.dev/github.com/wutz/sshgateway/api/v1alpha1)、[pkg/sshgateway](https://pkg.go.dev/github.com/wutz/sshgateway/pkg/sshgateway)）与在线文件服务项目 `https://github.com/wutz/fileserver`，并专项补齐合仓前规划清单中的 **HTTP 对外服务（Ingress / [Gateway API](https://gateway-api.sigs.k8s.io/)）统一架构设计**
- **产品参考模型**：[算力牛开发机连接管理](https://docs.neogpu.com/ai-studio/dev-instance/)、[弹性开发机 Web 应用预览](https://docs.neogpu.com/ai-studio/dev-instance/create-from-elastic-pool.html)、[推理服务内外网访问控制](https://docs.neogpu.com/ai-studio/inference/)
- **底层生态协同**：[Kubernetes Gateway API (`Gateway` / `HTTPRoute`)](https://gateway-api.sigs.k8s.io/reference/api-types/httproute/)、[Cilium BGP Control Plane](https://docs.cilium.io/en/stable/network/bgp-control-plane/bgp-control-plane/)、`sshpiperd`
- **模块定位**：核心配套底座模块（随 `kp-operator-core` 或 `kp-all-in-one` 运行），统一收敛算力集群南北向流量入口：SSH 远程开发路由、HTTP/HTTPS 推理与预览路由、以及跨集群安全的在线文件流传输。

## 1. 算力集群南北向网络全貌

AI 算力集群对外暴露南北向流量共涉及三类协议诉求。传统方案为每台开发机或推理实例单独分配 Kubernetes `NodePort` 或独立公网 IP，容易耗尽节点端口池（默认仅 2768 个端口）并扩大外部暴露面。`kubeport` 将南北向访问统一收口至三类网关机制：

```mermaid
graph TD
    subgraph "外部客户端 / 开发者 / 业务调用方"
        IDE["本地终端 / VS Code Remote-SSH"]
        Browser["浏览器 (Web 应用预览 / TensorBoard / 推理 GUI)"]
        APICaller["外部业务系统 / OpenAI SDK (API Key 鉴权)"]
        CLI["kpctl storage ls/cp 或 控制台文件管理"]
    end

    subgraph "集群南北向网关矩阵"
        SSHGW["SSHGateway (kp-ssh-gateway)<br/>单端口用户名路由 (sshpiper) 或 受控端口池"]
        HTTPGW["Ingress / Gateway API (HTTPRoute)<br/>TLS 终止 + 子域名路由 + 鉴权校验"]
        K8sProxy["K8s APIServer Service Proxy<br/>(经 Direct 或 mTLS Tunnel 携带 Impersonation)"]
    end

    subgraph "租户命名空间 {workspace}"
        DB["DevBox / AICoder Pod<br/>(:2222 sshd + :7860/:6006 Web 端口)"]
        IS["InferService Pod<br/>(:8000 OpenAI API / Web UI)"]
        FA["kp-fileagent Pod (:8080)<br/>挂载租户 SharedVolume"]
    end

    IDE -->|SSH 公钥认证| SSHGW --> DB
    Browser -->|HTTPS + 平台登录态校验| HTTPGW --> DB
    Browser -->|HTTPS + 平台登录态校验| HTTPGW --> IS
    APICaller -->|HTTPS + API Key 校验| HTTPGW --> IS
    CLI -->|Tar 流零公网暴露| K8sProxy --> FA
```

## 2. SSH 对外服务架构设计（导入自 `wutz/sshgateway`）

### 2.1 双模式 SSH 路由架构

结合原 [wutz/sshgateway](https://pkg.go.dev/github.com/wutz/sshgateway/pkg/sshgateway) 的 `sshpiperd` 路由设计与当前 `apis/gateway/v1alpha1` 端口池实现，模块支持两种互补连接模式：

1. **单端口用户名路由模式（源自 `wutz/sshgateway` 企业级零端口膨胀方案）**：
   - 网关对外仅暴露单一固定负载均衡地址与端口（如 `:22` 或 `:2222`，可通过 [Cilium BGP](https://docs.cilium.io/en/stable/network/bgp-control-plane/bgp-control-plane/) 向机房路由器宣告高可用 VIP）；
   - 数据面运行 `sshpiperd`（动态读取控制器纯函数生成的 `sshpiperd.yaml` 路由配置），以登录用户名作为路由标识转发至目标命名空间的后端 `Service`；
   - **端到端密钥校验**：网关在接纳连接时规范化校验公钥（要求 RSA 密钥长度不低于 `2048` 位且仅接受标准无附加指令的公钥条目），并通过 `known_hosts_data` 严格绑定后端容器 Ed25519 主机指纹。
2. **确定性端口池映射模式（当前 `gatewaypack.AllocatePort` 实现）**：
   - `SSHGateway.spec.portRange` 定义受控外部端口区间（默认 `30000-40000`）；
   - 每条 `SSHRoute` 由纯函数 `AllocatePort` 确定性选取区间内首个空闲端口，并将连接坐标回填至 `status.host` 与 `status.port`；
   - 客户端工具 `kpctl devbox ssh` 直接读取实例状态中的主机与端口发起连接，无需手动拼接底层 Service 地址。

### 2.2 CRD 模型契约（`SSHGateway` 与 `SSHRoute`）

- **`SSHGateway`（Cluster-Scoped，短名称 `sshgw`）**：声明集群级入口 `host`、`listenPort`、`portRange`、`hostKeySecretRef`、`authorizedKeysSecretRef` 及关联文件传输配置 `fileTransfer`（控制最大上传体积 `maxUploadSizeMiB` 与 Ingress 注解），在 `status` 中报告 `activeConnections` 与 `allocatedPorts`。
- **`SSHRoute`（Namespaced，短名称 `sshrt`）**：声明 `workspace`、`targetKind`（支持 `devbox` | `aicoder` | `infer` | `train` | `pod` | `service`）、`targetName`、`targetPort`、`protocol`（`tcp` | `http` | `https`）、`hostname` 与 `authMode`（`public-key` | `token` | `none`），在 `status` 中输出解析就绪的 `host`、`port` 与 `url`。

## 3. HTTP 对外服务架构设计（补齐 Ingress / Gateway API 双栈规范）

针对合仓前规划清单中待完善的**“HTTP 对外服务：Ingress / GatewayAPI”**，设计统一的七层南北向路由适配层，同时兼容现代 [Kubernetes Gateway API](https://gateway-api.sigs.k8s.io/) 与存量集群标准 `Ingress`：

### 3.1 Ingress 与 Gateway API 选型对照

| 网关协议标准 | 核心技术优势 | 适用部署环境 |
| :--- | :--- | :--- |
| **[Kubernetes Gateway API (`gateway.networking.k8s.io/v1`)](https://gateway-api.sigs.k8s.io/)** | 基础设施运维集中管理集群 `Gateway` 与泛域名 TLS 证书，控制器仅在租户命名空间生成 [`HTTPRoute`](https://gateway-api.sigs.k8s.io/reference/api-types/httproute/)；原生支持按权重百分比分流（`backendRefs[].weight`），天然适配 `InferService` 金丝雀灰度与 [llm-d](https://llm-d.ai/docs/architecture) 推理路由 | **新建智算集群推荐首选**（如 Cilium Gateway API、Envoy Gateway） |
| **Kubernetes `Ingress` (`networking.k8s.io/v1`)** | 存量企业 Kubernetes 集群覆盖最广（如 Ingress-NGINX、Traefik），零额外 CRD 前置安装门槛（`charts/kp-hub` 已内置标准模板） | **存量通用集群兼容方案** |

### 3.2 三大 HTTP 业务暴露场景规范

1. **推理服务外网 API 暴露（API Key 保护）**
   - 对齐[算力牛推理服务访问规范](https://docs.neogpu.com/ai-studio/inference/)，对外暴露 HTTPS 路由并在网关层校验请求携带的平台或租户级 API Key，校验通过后转发至后端 `InferService` ClusterIP Service（兼容 OpenAI `/v1/chat/completions` 接口）；
   - 当 `InferService.spec.rollout.strategy == "Canary"` 时，将 `canaryTrafficPercent` 直接映射为 `HTTPRoute` 双后端 `weight` 比例（或在 Ingress 模式下映射为灰度权重注解），实现平滑可控的无损模型版本升级。
2. **开发机 Web 应用预览与 TensorBoard（平台账号会话保护）**
   - 对标[算力牛 Web 应用预览](https://docs.neogpu.com/ai-studio/dev-instance/create-from-elastic-pool.html)，当用户在 `DevBox.spec.extraPorts` 中声明待调试端口（如 Gradio `7860`、TensorBoard `6006`，容器内服务需监听 `0.0.0.0`）时，网关动态分配受控子域名 HTTPS 路由并回写 `DevBox.status.accessURLs`；
   - 预览路由强制校验当前浏览器用户的平台登录态与所属 `Workspace` 成员资格，未登录外部请求一律拦截，避免临时实验界面未设口令导致数据泄露。
3. **`kp-hub` 聚合控制台与 API 统一入口**
   - 由 `charts/kp-hub` 提供标准 TLS `Ingress`（开发集群默认约定暴露在 `:7443` HTTPS 端口），统一承载 REST / ConnectRPC 接口、WebSocket 实时日志与终端流以及内嵌式 Web 控制台。

## 4. 在线文件传输服务设计（导入并重构自 `wutz/fileserver`）

原独立子项目 `wutz/fileserver` 合仓后演进为每租户命名空间按需运行的轻量代理 `cmd/kp-fileagent`（Helm 模板见 `charts/kp-cluster/templates/fileagent.yaml`）：

1. **租户级物理挂载隔离**：每个租户命名空间独立部署 `kp-fileagent` Pod 与固定名称 `kp-fileagent:8080` Service，仅挂载该租户获准使用的存储卷，`pkg/volumeio` 在读写前严格规范化相对路径防止越界访问。
2. **共享卷自动发现**：内置 `30s` 周期巡检协程自动发现集群新增 `SharedVolume` 并注册至 `/volumes/{volume}` 端点（`/ls`、`/cat`、`/put`），新增存储卷无需重启代理 Pod。
3. **复用 Kubernetes 原生鉴权与零公网端口暴露**：`kp-fileagent` 不创建任何公网 Ingress；外部 `kpctl storage ls / cp` 与控制台文件管理器通过 Kubernetes APIServer Service Proxy 转发请求并携带用户 Impersonation 身份头，由算力集群本地 RBAC 统一完成权限裁决，并以无写超时的 `application/x-tar` 流式通道支持超大容量模型与数据集目录传输。
