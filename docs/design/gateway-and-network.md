# 网络与对外服务网关模块设计文档（`modules/gateway` & `cmd/kp-fileagent`）

- **API Group / Version**：`gateway.scclabs.dev/v1alpha1`
- **前身子项目来源**：导入自 `wutz/sshgateway`（[api/v1alpha1](https://pkg.go.dev/github.com/wutz/sshgateway/api/v1alpha1)、[pkg/sshgateway](https://pkg.go.dev/github.com/wutz/sshgateway/pkg/sshgateway)）与 `wutz/fileserver`，并补齐七层 Ingress / [Gateway API](https://gateway-api.sigs.k8s.io/) 双栈南北向路由
- **底层生态协同**：[Kubernetes Gateway API (`Gateway` / `HTTPRoute`)](https://gateway-api.sigs.k8s.io/reference/api-types/httproute/)、[Cilium BGP Control Plane](https://docs.cilium.io/en/stable/network/bgp-control-plane/bgp-control-plane/)、`sshpiperd`
- **模块定位**：核心配套底座模块（随 `kp-operator-core` 或 `kp-all-in-one` 运行），统一收敛算力集群南北向四层 SSH 接入、七层 HTTP/HTTPS 推理与预览暴露、以及流式文件传输。

## 1. 南北向三通道收敛架构

```mermaid
graph TD
    subgraph "外部客户端与第三方系统"
        IDE["终端 / VS Code / Cursor Remote-SSH"]
        Browser["浏览器 (Jupyter / TensorBoard / 推理 UI)"]
        APICaller["业务调用方 (OpenAI SDK + API Key)"]
        FileCLI["kpctl storage / kp-hub 文件管理 API"]
    end

    subgraph "集群南北向边缘层"
        SSHGW["SSHGateway (kp-ssh-gateway)<br/>主推: 单端口 :22 sshpiperd 用户名路由<br/>备选: 中心化原子端口池"]
        HTTPGW["Gateway API (HTTPRoute) / Ingress<br/>TLS 终止 + 子域名路由 + 鉴权 + 灰度权重"]
        K8sProxy["kp-hub / APIServer Service Proxy<br/>(Impersonation 强鉴权)"]
    end

    subgraph "租户隔离命名空间 {workspace}"
        DB["DevBox / AICoder Service (:2222 + ExtraPorts)"]
        IS["InferService Stable/Canary Services (:8000)"]
        FA["kp-fileagent (:8080, 按需自动伸缩)"]
    end

    IDE --> SSHGW --> DB
    Browser & APICaller --> HTTPGW
    HTTPGW --> DB & IS
    FileCLI --> K8sProxy --> FA
```

## 2. 不合理功能点审查与关键架构改进（Design Refinements）

经审查现有网关代码（`gateway_controller.go` 与 `cmd/kp-fileagent`），识别并修复以下四项并发竞态、配置断链与资源开销缺陷：

### 2.1 【重大改进一】消除 `SSHRoute` 并发端口分配竞态（TOCTOU 撞端口）与数据面未落盘缺陷

- **原代码缺陷诊断**：
  1. **并发写冲突（TOCTOU Race）**：早期 `SSHRouteReconciler` 在每个路由各自的 Reconcile 循环中先 `List` 全部路由构建 `taken` 集合，选出最小空闲端口后各自 Patch 自身的 `status.port`。当两台开发机在同一秒并发创建时，两个协程读到完全相同的快照并分配**同一个外部端口**（如 `30000`），没有任何互斥锁或唯一对象抢占校验！
  2. **控制面只算计数未渲染数据面**：早期 `SSHGatewayReconciler` 只统计了 `AllocatedPorts` 数字写入 Status，尚未实际生成网关 Deployment 的动态路由配置与监听端口映射。
- **改进后的双模无竞态路由架构**：
  1. **生产首选：单端口用户名路由模式（Zero-Port-Allocation，源自 [wutz/sshgateway](https://pkg.go.dev/github.com/wutz/sshgateway/pkg/sshgateway)）**
     - 集群对外仅暴露**唯一固定 VIP 与单一 `:22`（或 `:2222`）端口**（推荐经 [Cilium BGP](https://docs.cilium.io/en/stable/network/bgp-control-plane/bgp-control-plane/) 宣告高可用负载均衡地址），无需在防火墙或 Kubernetes `Service` 上开放上千个端口；
     - `SSHGatewayReconciler` 汇总全集群就绪的 `SSHRoute` 与对应租户的 `kubeport-ssh-authorized-keys`（强制校验 RSA 公钥不低于 `2048` 位并剥离危险选项），原子渲染 `sshpiperd` 上游路由表 Secret：用户执行 `ssh {workspace}.{devbox}@{gateway-host}`（或由 `kpctl devbox ssh` 自动组装）即可按用户名零端口冲突直达目标命名空间的 `{devbox}:2222` Service！
  2. **兼容备选：中心化原子端口池分配器（Port-Pool Mode）**
     - 当内网环境需要按独立端口区分连接时，**取消在分散的 `SSHRouteReconciler` 中各自挑端口**，改由单一实例串行调谐的 `SSHGatewayReconciler` 统一在 `SSHGateway.status.portBindings` 映射表中执行原子分配（经 Kubernetes `resourceVersion` 乐观并发锁保证全局唯一），再单向同步回对应的 `SSHRoute.status.port`。

### 2.2 【重大改进二】打通七层 HTTP 路由自动派生契约（`HTTPRoute` / `Ingress`）

- **推理服务南北向暴露与 Canary 联动**：当 `InferService` 开启外部暴露时，自动在租户命名空间派生指向 `{svc}.{ns}.svc` 的 [`HTTPRoute`](https://gateway-api.sigs.k8s.io/reference/api-types/httproute/)（或兼容 `Ingress`）；处于 `Canary` 灰度阶段时，自动配置 `{svc}-stable` 与 `{svc}-canary` 双后端 `weight` 比例，并在网关过滤器层统一校验 API Key，避免推理引擎容器裸奔于公网。
- **开发机 Web 调试子域名安全代理**：针对 `DevBox.spec.extraPorts`（Jupyter、TensorBoard、Gradio），自动派生带租户身份会话认证（`forwardAuth` 对接 `kp-hub` 会话校验端点）的子域名路由 `https://{port}-{devbox}-{ws}.{domain}` 回写至 `DevBox.status.accessURLs`，防止未设口令的临时调试端口泄露代码与训练数据。

### 2.3 【重大改进三】`kp-fileagent` 按需懒加载与空闲缩容（避免千租户常驻内存浪费）

- **原设计隐患**：若在每个租户命名空间无条件常驻运行 1 个 `kp-fileagent` Deployment，当平台积累 500 个租户空间（其中大部分处于非活跃期）时，仅空闲文件代理就会白白消耗数百个 Pod 配额与数十 GiB 集群内存。
- **改进设计**：
  1. `kp-fileagent` 支持**按需激活与空闲自动休眠（Scale-to-Zero on Idle）**：平时副本数为 `0`；当 `kp-hub` 收到 `/api/v1/volumes/{v}/fs/*` 请求发现目标租户 `kp-fileagent` 未运行时，即时将其扩容至 `1` 等待秒级就绪（镜像为几 MB 的纯静态 Go 二进制，无 GPU 依赖，启动耗时低于 `1s`）后透明转发流；连续空闲 `30m` 无传输请求自动缩回 `0` 副本；
  2. 同时在流式解包写入路径（`PUT /put`）强制校验路径边界、禁止写入绝对路径或指向挂载点外部的符号链接（`pkg/volumeio` Tar Slip 防护），并校验单租户存储配额上限。
