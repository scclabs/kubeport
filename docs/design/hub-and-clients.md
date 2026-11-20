# 多集群聚合控制面与配套客户端架构设计（`hub/` & `cli/` & `web/`）

- **API Group / Version**：`cluster.scclabs.dev/v1alpha1`（仅包含 `ManagedCluster` 单一集群注册契约）
- **组件范围**：`cmd/kp-hub`（无状态多集群聚合网关与内嵌控制台宿主）、`cmd/kp-cluster-agent`（算力集群反向隧道代理）、`web/`（React 控制台）、`cli/`（`cmd/kpctl` 命令行与内置 MCP Server）
- **架构定位边界**：**KubePort 项目的核心交付物是算力集群侧的 Kubernetes Operator 套件（供其他研发团队直接集成复用）；本模块描述的 `kp-hub`、Web 控制台与 `kpctl` 客户端定位为开箱即用的独立全栈部署方案、多集群联邦参考实现及功能演示（Demo）套件。**

## 1. 第一性原理设计：为什么 `hub/` 必须是零业务逻辑的无状态透传层？

传统多集群管理平台常犯的架构错误是在中心管控端引入独立的关系型数据库（MySQL/PostgreSQL），并在中心服务里编写配额扣减、Pod 组装与状态同步逻辑。这会立即引发两个严重后果：
1. **双真相源分裂（Split-Brain）**：中心数据库记录的状态与底层 Kubernetes 集群真实状态不可避免地发生漂移；
2. **核心 Operator 丧失独立可复用性**：一旦剥离中心管控服务，集群侧 Operator 便无法单独闭环工作，外部研发团队无法只集成 Operator。

从分布式系统单一真相源（Single Source of Truth）第一性原理出发，`kubeport` 通过 `golangci-lint` `depguard` 与 `test/boundary` 静态测试在编译器级别锁死两条铁律：
- **`hub/` 严禁导入 `modules/*`，`modules/*` 严禁导入 `hub/`**：`kp-hub` 不包含任何算力编排业务逻辑，仅依据 `pkg/kinds` 元数据表将用户请求透明路由至目标算力集群的 Kubernetes APIServer；
- **零外部业务数据库与端到端 Impersonation 鉴权**：`kp-hub` 仅负责认证调用者身份（`Principal`），随后通过 Kubernetes 原生 User Impersonation 请求头（`Impersonate-User` 与 `Impersonate-Group: kp:workspace:{ws}`）委托目标算力集群本地 RBAC 完成最终授权裁决。`kp-hub` 随时重启、横向扩容甚至彻底下线，均不影响各算力集群内正在运行的任务。

```mermaid
graph TB
    subgraph "交互客户端层 (独立部署终端 / 演示 / AI Agent)"
        WebUI["Web 控制台 (React, 编译期内嵌于 kp-hub)"]
        KPCTL["kpctl CLI (-o json / --wait / --help-json)"]
        MCP["AI Agent (经 kpctl mcp serve JSON-RPC 接入)"]
        Kubectl["原生 kubectl / client-go (/k8s/clusters/{c}/...)"]
    end

    subgraph "中心聚合网关 (kp-hub, 可选部署)"
        Auth["认证层 (Fail-Closed)<br/>API Key (kp_sk_*) / bcrypt 账密 / OIDC PKCE"]
        Cache["跨集群 Inventory Informer 内存投影<br/>(InstanceType + ResourcePool 实时可启动槽位数)"]
        Router["同源双协议网关<br/>REST (/api/v1/*) + ConnectRPC (/api/v1/rpc/*)"]
        TunnelSrv["mTLS 反向隧道监听端 (:9443)<br/>ALPN 自适应 HTTP/2 或 yamux"]
    end

    subgraph "算力集群 AZ-1 (内网专线 Direct 模式)"
        API1["K8s APIServer (本地 RBAC 裁决)"]
        OP1["KubePort Operators (*.scclabs.dev)"]
    end

    subgraph "算力集群 AZ-2 (NAT/防火墙后 Tunnel 模式)"
        Agent2["kp-cluster-agent (外拨 mTLS + CSR 自动签发)"]
        API2["K8s APIServer (本地 RBAC 裁决)"]
        OP2["KubePort Operators (*.scclabs.dev)"]
    end

    WebUI & KPCTL & MCP --> Auth --> Router
    Kubectl --> Auth
    Router --> Cache
    Router -->|Direct kubeconfig + Impersonate| API1 --> OP1
    Agent2 ==mTLS 反向多路复用隧道==> TunnelSrv
    Router -->|经隧道转发 + Impersonate| TunnelSrv --> Agent2 --> API2 --> OP2
```

## 2. 多集群双模拓扑接入（`ManagedCluster` & `pkg/tunnel`）

1. **`Direct` 直连模式**：中心网关直接持有一份仅授予 Impersonation 最小权限的目标集群 `kubeconfig` Secret；代码强制禁止回退使用 `kp-hub` 自身 Pod 的 In-Cluster ServiceAccount，防止管控集群本地权限被误穿透。
2. **`Tunnel` 反向隧道模式（穿透机房 NAT 防火墙，算力集群零入站端口）**：
   - **私钥不出集群的 CSR 引导握手机制**：`kpctl cluster join` 签发 1 小时有效的一次性 Bootstrap Token；算力集群 `kp-cluster-agent` 在本地生成私钥，仅上传公钥证书签名请求（CSR）换取绑定集群唯一名称 SAN 的 mTLS 客户端证书；
   - **单端口 ALPN 多路复用与假死探测**：在 `:9443` 端口经 TLS ALPN 协商标准 HTTP/2（`h2`）或 `yamux` 流复用，并通过主动轮询 `HeartbeatPath` 维护 `heartbeatCount` 与 `agentSilent` 状态，精确识别半开静默连接。

## 3. 同源双协议投影与跨可用区容量缓存

- **REST 与 ConnectRPC 单一逻辑源（`hub/queries.go`）**：面向前端与 CLI 的 RESTful 接口（自动从 `pkg/kinds` + `pkg/schema` 导出 `/api/v1/openapi.json` OpenAPI 3.1 规范）与面向内部系统调用的 ConnectRPC 接口复用完全相同的认证与投影函数。
- **跨集群离散可启动槽位聚合（`hub/aggregator`）**：按集群连接代数（Generation）管理独立生命周期的 `SharedInformer`，实时汇总全网各可用区每种 `InstanceType` 的真实可启动实例数（在首轮缓存同步完成前显式标注 `synced: false`，避免将未同步空缓存误判为集群满载）。

## 4. Human + AI Agent 双原生客户端 `kpctl` 与内嵌控制台

1. **确定性机器交互协议**：在非 TTY 管道、传入 `-o json|yaml|jsonl` 或设置 `KP_AGENT=1` 时自动关闭彩色转义符与交互提示；所有失败统一在标准错误流输出 `{"code","message","hint","retryable"}`（瞬态可重试错误返回退出码 `75`）。
2. **离线自省与终态同步收敛**：支持 `kpctl schema {kind}` 与任意子命令 `--help-json` 零幻觉获取参数约束，支持 `--wait --timeout` 基于 `status.phase` 确定性阻塞等待。
3. **内置标准 MCP Server**：执行 `kpctl mcp serve` 直接暴露标准 stdio MCP 协议服务（覆盖集群容量查询、开发机管理、镜像构建、训练提交、强化学习、安全沙箱执行与日志拉取十大强类型工具）。
4. **单二进制内嵌 Web 控制台（`web/`）**：React + TypeScript 控制台遵循根目录 `DESIGN.md` 的高信噪比工程设计规范，编译期直接嵌入 `kp-hub` 二进制，独立部署与演示时无需额外部署前端静态服务器。
