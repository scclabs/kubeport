# 网络与对外服务网关模块设计文档（`modules/gateway` & `cmd/kp-fileagent`）

- **API Group / Version**：`gateway.scclabs.dev/v1alpha1`
- **前身子项目来源与补齐定位**：导入自原 SSH 网关项目 `wutz/sshgateway`（[api/v1alpha1](https://pkg.go.dev/github.com/wutz/sshgateway/api/v1alpha1)、[pkg/sshgateway](https://pkg.go.dev/github.com/wutz/sshgateway/pkg/sshgateway)）与在线文件传输项目 `wutz/fileserver`，并专项补齐合仓前规划清单中的 **HTTP 对外服务（Ingress / [Gateway API](https://gateway-api.sigs.k8s.io/)）双栈架构设计**
- **底层生态协同**：[Kubernetes Gateway API (`Gateway` / `HTTPRoute`)](https://gateway-api.sigs.k8s.io/reference/api-types/httproute/)、[Cilium BGP Control Plane](https://docs.cilium.io/en/stable/network/bgp-control-plane/bgp-control-plane/)、`sshpiperd`
- **模块定位**：核心配套底座模块（随 `kp-operator-core` 或 `kp-all-in-one` 运行），从南北向端口收敛与统一鉴权平面第一性原理出发，治理四层 SSH 远程接入、七层 HTTP/HTTPS 服务暴露与零公网暴露的流式文件传输。

## 1. 第一性原理分析：为什么不能用裸 `NodePort` 暴露 AI 工作负载？

算力集群对外南北向通信可归结为三类协议流：交互式远程开发流（SSH TCP）、在线推理与调试界面流（HTTP/HTTPS/WebSocket），以及离线数据卷文件读写流。

若直接为每台开发机或推理服务分配 Kubernetes `NodePort` 或独立负载均衡器 IP，会立即触碰三个底层系统瓶颈：
1. **端口空间耗尽与防火墙爆炸**：默认 `NodePort` 区间仅 `30000-32767`（2768 个端口），千人规模研发集群叠加多调试端口将迅速耗尽端口池，且机房边界防火墙难以动态维护数千条高危入站规则。
2. **协议多路复用特征差异**：HTTP/TLS 天然支持基于 `SNI` / `Host` 头在单一 `:443` 端口无限多路复用子域名；SSH 协议虽无 TLS SNI，但在协议握手阶段携带明文 `username` 字段，同样可通过 SSH 反向代理（`sshpiperd`）在单一 `:22` 端口按用户名精确路由至任意后端容器！
3. **鉴权平面收敛**：推理 API 调用、Web 调试界面与文件管理若各自实现一套账号校验，极易产生未授权访问漏洞。所有外部流量必须在边缘网关或 APIServer 代理层统一完成身份核验，后端业务容器只专注计算。

```mermaid
graph TD
    subgraph "外部访问端"
        IDE["终端 / IDE Remote-SSH"]
        Browser["浏览器 (调试界面 / TensorBoard / 推理 UI)"]
        APICaller["外部业务服务 / SDK (Bearer Token)"]
        CLI["kpctl storage ls/cp 或 控制台文件传输"]
    end

    subgraph "集群南北向统一入口层"
        SSHGW["SSHGateway (kp-ssh-gateway)<br/>单端口用户名路由 (sshpiperd) 或 受控端口池"]
        HTTPGW["Gateway API (HTTPRoute) / Ingress<br/>TLS 终止 + Host 路由 + 边缘认证与灰度权重"]
        K8sProxy["K8s APIServer Service Proxy<br/>(携带 Impersonation 身份头)"]
    end

    subgraph "租户隔离命名空间 {workspace}"
        DB["DevBox / AICoder Pod<br/>(:2222 sshd + :7860/:6006 调试端口)"]
        IS["InferService Pod<br/>(:8000 OpenAI 兼容 HTTP 端口)"]
        FA["kp-fileagent Pod (:8080)<br/>仅挂载本租户授权存储卷"]
    end

    IDE -->|SSH 公钥握手| SSHGW --> DB
    Browser -->|HTTPS + 会话鉴权| HTTPGW --> DB
    Browser -->|HTTPS + 会话鉴权| HTTPGW --> IS
    APICaller -->|HTTPS + Token 鉴权| HTTPGW --> IS
    CLI -->|application/x-tar 流| K8sProxy --> FA
```

## 2. 四层 SSH 对外服务设计（导入自 `wutz/sshgateway`）

### 2.1 双模式路由机制

结合原 [wutz/sshgateway](https://pkg.go.dev/github.com/wutz/sshgateway/pkg/sshgateway) 的单端口代理架构与当前 `apis/gateway/v1alpha1` 确定性端口池实现，支持两种部署形态：

1. **单端口用户名路由模式（推荐大规模生产集群）**：
   - 对外仅暴露单一高可用 VIP 与固定端口（如 `:22` 或 `:2222`，推荐通过 [Cilium BGP](https://docs.cilium.io/en/stable/network/bgp-control-plane/bgp-control-plane/) 向机房核心交换机宣告 ECMP 路由）；
   - 数据面运行无状态 `sshpiperd`，消费控制器纯函数生成的路由表，根据 SSH 握手用户名 `{workspace}.{devbox}` 将连接透明桥接至对应命名空间的 ClusterIP `Service`；
   - **密钥强度与防中间人校验**：在网关侧强制校验公钥合法性（要求 RSA 密钥不少于 `2048` 位且剥离危险 `command=` 选项），并通过固定后端 Host Key 指纹防止容器 IP 漂移引发客户端警告。
2. **受控端口池映射模式（当前 `gatewaypack.AllocatePort` 默认实现，适合内网直连与轻量集群）**：
   - `SSHGateway.spec.portRange` 限定端口区间（默认 `30000-40000`）；
   - 纯函数 `AllocatePort` 为每条 `SSHRoute` 确定性分配最小可用端口并回写至 `status.host` 与 `status.port`，供 `kpctl devbox ssh` 自动读取连接。

### 2.2 CRD 契约（`SSHGateway` 与 `SSHRoute`）

- **`SSHGateway`（Cluster-Scoped，短名称 `sshgw`）**：定义集群入口 `host`、`listenPort`、`portRange`、`hostKeySecretRef`、`authorizedKeysSecretRef` 与 `fileTransfer` 参数，在 `status` 中暴露 `activeConnections` 与 `allocatedPorts`。
- **`SSHRoute`（Namespaced，短名称 `sshrt`）**：声明 `workspace`、`targetKind`（`devbox` | `aicoder` | `infer` | `train` | `pod` | `service`）、`targetName`、`targetPort`、`protocol`（`tcp` | `http` | `https`）、`hostname` 与 `authMode`（`public-key` | `token` | `none`），在 `status` 中输出就绪访问端点。

## 3. 七层 HTTP 对外服务设计（补齐 Ingress / Gateway API 双栈规范）

针对合仓前规划清单中的**“HTTP 对外服务：Ingress / GatewayAPI”**，采用标准双栈抽象适配不同代际的 Kubernetes 集群：

| 七层路由标准 | 技术特征与职责边界 | 适用集群环境 |
| :--- | :--- | :--- |
| **[Kubernetes Gateway API (`gateway.networking.k8s.io/v1`)](https://gateway-api.sigs.k8s.io/)** | 平台运维在集群层维护共享 `Gateway` 与通配符 TLS 证书，控制器仅在租户命名空间派生 [`HTTPRoute`](https://gateway-api.sigs.k8s.io/reference/api-types/httproute/)；原生内置多后端 `weight` 流量切分字段，无需绑定特定厂商私有注解即可实现推理金丝雀发布与 [llm-d](https://llm-d.ai/docs/architecture) 智能路由 | **新建算力集群首选架构**（如 Cilium Gateway、Envoy Gateway） |
| **Kubernetes `Ingress` (`networking.k8s.io/v1`)** | 兼容任意存量 Ingress Controller（如 Ingress-NGINX、Traefik），零额外 CRD 安装前置条件 | **存量企业集群兼容路径** |

### 七层网关承载的三类标准流量

1. **在线推理 API 路由**：将外部 HTTPS 请求经边缘 Bearer Token / API Key 校验后转发至后端 `InferService` Service；当处于 `Canary` 升级阶段时，将 `canaryTrafficPercent` 精确映射为新旧版本后端权重比。
2. **开发机交互式 Web 端口代理**：当 `DevBox.spec.extraPorts` 声明调试端口（如 Jupyter `8888`、TensorBoard `6006`、Gradio `7860`，容器内进程绑定 `0.0.0.0`）时，自动生成受租户会话身份保护的独立子域名路由并回填 `DevBox.status.accessURLs`，阻断未授权公网直接探测调试端口。
3. **`kp-hub` 统一管控入口**：在独立全栈部署场景下，通过单一 TLS 入口承载 REST / ConnectRPC API、WebSocket 实时流与内嵌 Web 控制台。

## 4. 零公网暴露的在线文件流代理（导入自 `wutz/fileserver`）

原独立子项目 `wutz/fileserver` 合仓后收敛为租户命名空间内的无状态代理 `cmd/kp-fileagent`：
- **最小挂载面**：每个租户的 `kp-fileagent` 仅挂载本租户获准访问的存储卷（每 `30s` 自动发现新增 `SharedVolume`），并在 `pkg/volumeio` 层严格校验规范化相对路径，阻断符号链接与上级目录穿越；
- **复用 APIServer 原生鉴权通道**：不分配公网域名或独立端口，所有 `kpctl storage ls / cp` 请求均经由 Kubernetes APIServer Service Proxy 携带调用者 Impersonation 头到达容器 `:8080`，并以无超时缓冲限制的 `application/x-tar` 流式协议传输大目录树。
