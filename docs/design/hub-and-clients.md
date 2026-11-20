# 多集群聚合控制面与配套客户端架构设计（`hub/` & `cli/` & `web/`）

- **API Group / Version**：`cluster.scclabs.dev/v1alpha1`（仅包含 `ManagedCluster` 单一集群注册契约）
- **组件范围**：`cmd/kp-hub`（多集群聚合网关与内嵌控制台宿主）、`cmd/kp-cluster-agent`（算力集群反向隧道代理）、`web/`（React 运营控制台）、`cli/`（`cmd/kpctl` 命令行与内置 MCP Server）
- **架构定位说明**：**KubePort 项目的核心交付物是算力集群侧的 Kubernetes Operator 套件（供其他团队直接集成使用）；本模块描述的 `kp-hub`、Web 控制台与 `kpctl` 客户端定位为开箱即用的独立全栈部署方案、多集群联邦参考实现及端到端功能演示（Demo）套件。**

## 1. 严苛的解耦红线：为什么 `hub/` 不包含任何算力编排业务逻辑？

许多多集群平台将配额计算、Pod 组装甚至调度状态机写在中心 API Server 数据库中，导致一旦剥离中心管控层，底层 Kubernetes 控制器便沦为残缺半成品，外部研发团队根本无法单独复用其 Operator。

`kubeport` 通过 `golangci-lint` `depguard` 与 `test/boundary` 架构单测在编译期强制执行双向隔离墙：
1. **`hub/` 严禁 import `modules/*`，`modules/*` 严禁 import `hub/`**：`kp-hub` 对什么是 `TrainJob` 的 Master Service、什么是 `DevBox` 的系统盘一无所知；它只读取 `pkg/kinds` 元数据注册表，将用户的语义化请求转换为发往目标算力集群（Spoke）的原生 Kubernetes CRD 操作。
2. **无本地业务数据库（Stateless Relay）**：除内存会话与静态账号/API Key 配置外，`kp-hub` 唯一持久化的集群级对象仅有 `ManagedCluster` CR；断开或重建 `kp-hub` 对各算力集群正在运行的训练任务、推理服务与计量采集毫无影响。
3. **纵深零信任鉴权（Kubernetes Impersonation）**：`kp-hub` 仅负责认证“调用者是谁（`Principal: user@tenant`）”，随后在转发给算力集群 APIServer 的每个请求上注入标准 [Kubernetes User Impersonation](https://kubernetes.io/docs/reference/access-authn-authz/authentication/) 请求头（`Impersonate-User` 与 `Impersonate-Group: kp:workspace:{ws}`），所有资源级授权完全由算力集群本地由 `WorkspaceReconciler` 维护的 RBAC 裁决，彻底消除双套权限策略不一致风险。

```mermaid
graph TB
    subgraph "客户端层 (独立部署用户 / 演示 / AI Agent)"
        WebUI["Web 控制台 (React, 内嵌于 kp-hub)"]
        KPCTL["kpctl CLI (-o json / --wait / --help-json)"]
        MCP["AI Agent (Claude Code / Cursor -> kpctl mcp serve)"]
        Kubectl["kubectl / client-go (/k8s/clusters/{c}/...)"]
    end

    subgraph "中心聚合控制面 (kp-hub, 可选部署)"
        Auth["认证层 (Fail-Closed)<br/>API Key (kp_sk_*) / 账密 bcrypt / OIDC PKCE"]
        Cache["跨集群 Inventory Informer 缓存<br/>(InstanceType + ResourcePool 实时可启动数)"]
        Router["统一双协议网关<br/>REST (/api/v1/*) + ConnectRPC (/api/v1/rpc/*)"]
        TunnelSrv["mTLS 反向隧道服务端 (:9443)<br/>ALPN 协商 HTTP/2 或 yamux"]
    end

    subgraph "算力集群 AZ-1 (内网专线 Direct 模式)"
        API1["K8s APIServer (RBAC 校验 Impersonation)"]
        OP1["KubePort Operators (*.scclabs.dev)"]
    end

    subgraph "算力集群 AZ-2 (机房防火墙后 Tunnel 模式)"
        Agent2["kp-cluster-agent (主动外拨 mTLS + CSR 自动签发)"]
        API2["K8s APIServer (RBAC 校验 Impersonation)"]
        OP2["KubePort Operators (*.scclabs.dev)"]
    end

    WebUI & KPCTL & MCP --> Auth --> Router
    Kubectl --> Auth
    Router --> Cache
    Router -->|Direct kubeconfig + Impersonate| API1 --> OP1
    Agent2 ==mTLS 反向长连接隧道==> TunnelSrv
    Router -->|经内存隧道转发 + Impersonate| TunnelSrv --> Agent2 --> API2 --> OP2
```

## 2. 多集群双模连接与零密钥分发注册（`ManagedCluster` & `pkg/tunnel`）

1. **`Direct` 直连模式**：适用于管控集群与算力集群处于同一 VPC 或打通专线的环境。`ManagedCluster.spec.kubeConfigSecretRef` 引用最小权限（仅授予 Impersonation 权限）的 KubeConfig Secret；**故意禁止回退使用 `kp-hub` 自身 In-Cluster ServiceAccount**，防止中心管控集群自身权限意外泄露至业务负载。
2. **`Tunnel` 反向隧道模式（零入站端口暴露）**：
   - **一次性 Token + CSR 免手拷证书注册**：管理员执行 `kpctl cluster join --name az2 --values join-values.yaml` 生成单次有效（1 小时过期）的 Bootstrap Token；算力集群安装 `charts/kp-cluster` 时，`kp-cluster-agent` 在本地生成私钥并仅将 CSR 发送至 `kp-hub` 换取由集群 CA 签发、且 DNS SAN 严格绑定为集群名 `az2` 的客户端证书（私钥永不过网，且防止集群 A 冒充集群 B）。
   - **单端口 ALPN 自适应多路复用**：`pkg/tunnel` 在 `:9443` mTLS 端口上通过 TLS ALPN 自动协商标准 `"h2"`（HTTP/2）或兼容旧版的 `yamux` 流多路复用；`kp-hub` 通过周期性主动轮询 `HeartbeatPath` 更新 `ManagedCluster.status.heartbeatCount` 与 `agentSilent` 标志，精准区分“TCP 连接存活且正常响应”与“连接假死卡顿”。

## 3. 双协议同源投影与跨集群库存缓存

- **REST + ConnectRPC 单一查询实现（`hub/queries.go`）**：同时暴露面向浏览器与 CLI 的语义化 REST 接口（`/api/v1/...`，自动从 `pkg/kinds` + `pkg/schema` 实时生成 `/api/v1/openapi.json` OpenAPI 3.1 文档）以及面向高性能微服务的 ConnectRPC 接口（`/api/v1/rpc/...`），两者共享同一套认证中间件与投影查询函数，杜绝双协议返回结果分叉。
- **跨集群可启动库存内存聚合（`hub/aggregator`）**：针对每个可达集群的 `InstanceType` 与 `ResourcePool` 建立按连接代数（Generation）生命周期管理的独立 `SharedInformer`（未完成首轮同步前显式标记 `synced: false`，防止将冷缓存 `0` 误判为集群满载无卡），支撑 `kpctl cluster capacity` 毫秒级回答“全网哪个可用区现在能立即启动 4 台 8×H800 实例”。

## 4. Human + AI Agent 双原生客户端 `kpctl` 与 Web 控制台

### 4.1 `kpctl` 面向人类工程师与 AI Agent 的六项核心能力

1. **自动非交互机器模式**：传入 `-o json|yaml|jsonl` 或设置环境变量 `KP_AGENT=1`（或非 TTY 管道）时，自动禁用彩色 ANSI 码、动态进度条与一切 `y/N` 阻塞确认。
2. **结构化自愈错误协议**：所有错误在 `stderr` 输出标准 `{"code","message","hint","retryable"}`（对可重试错误返回进程退出码 `75 / EX_TEMPFAIL`），`hint` 直接给出下一步修正命令。
3. **无状态进程级上下文覆盖**：支持通过 `--cluster`、`--workspace`、`--hub`、`--api-key` 或环境变量 `KP_CLUSTER`、`KP_WORKSPACE`、`KP_API_KEY` 覆盖本地 `~/.kubeport/config.yaml`，支撑多 Agent 并行操控不同租户而无文件锁竞争。
4. **零幻觉机器自省**：`kpctl schema {kind}` 输出任意 CRD 的精确 JSON Schema，任意子命令支持 `--help-json`（无需提前配置登录态即可离线导出参数枚举与必填约束）。
5. **终态同步等待与幂等创建**：原生支持 `--wait --timeout 15m`（轮询 `status.phase` 而非脆弱的日志正则抓取）与 `--idempotency-key {uuid}`。
6. **内置零依赖 MCP Server**：执行 `kpctl mcp serve` 即在本地启动标准 JSON-RPC 2.0 stdio MCP 服务（暴露 `kp_cluster_list`、`kp_instancetype_list`、`kp_devbox_create`、`kp_image_build`、`kp_train_submit`、`kp_rl_submit`、`kp_sandbox_claim`、`kp_sandbox_exec`、`kp_logs`、`kp_schema` 十大强类型工具），使 Claude Code、Cursor、Codex 等智能体开箱具备全栈算力调度能力。

### 4.2 内嵌式 Web 控制台（`web/`）

前端采用 React + TypeScript + Vite 构建，遵循极简高对比度运维视觉规范（详见根目录 `DESIGN.md`：以 Geist Sans 承载界面文案、Geist Mono 承载所有可复制进终端的集群名/命名空间/摘要标识符，自适应亮暗色主题），编译产物在构建 `kp-hub` 时通过 `-tags console` 直接内嵌进单一二进制，独立部署或演示时零 Nginx 外部依赖。
