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

    subgraph "集群南北向边缘网关层 (kubeport-system)"
        SSHGW["SSHGateway (由 SSHGatewayClass 驱动)<br/>主推: 单端口 :22/:2222 sshpiperd 用户名路由<br/>双跳公钥鉴权 + 后端 HostKey 钉死防 MITM"]
        HTTPGW["Kubernetes Gateway API (Gateway)<br/>TLS 终止 + 子域名路由 + 灰度流量切分"]
        APIRelay["边缘文件网关 / kp-apiserver 兼容代理<br/>(15min Ed25519 STS JWT 离线验签)"]
    end

    subgraph "租户隔离命名空间 ({workspace})"
        SSHR["SSHRoute + {devbox}-hostkey Secret"]
        DBSvc["DevBox Service (:2222 + ExtraPorts)"]
        HTTPR["HTTPRoute (推理 APIKey / 预览 forwardAuth)"]
        ISSvc["InferService ({svc}-stable / {svc}-canary)"]
        FA["kp-fileagent (:8080, 按需秒级唤醒 · 空闲 30m 缩 0)"]
    end

    SSHCli --> SSHGW
    SSHGW -.按 SSHRoute 匹配用户名与公钥.-> SSHR --> DBSvc
    WebUser & SDK --> HTTPGW --> HTTPR
    HTTPR --> DBSvc & ISSvc
    FileAPI --> HubRelay --> FA
```

### L3 BGP 直连与 Overlay 集群网络自适应设计

针对物理机房 Kubespray + [Cilium](https://docs.cilium.io/en/stable/) 部署下的两类底层网络拓扑，`SSHGateway` 统一在集群边缘终结外部连接并转发至集群内 `Service`，彻底解耦客户端与底层 CNI 模式：
1. **具备物理网三层可达性（[Cilium BGP Control Plane](https://docs.cilium.io/en/stable/network/bgp-control-plane/bgp-control-plane/)）**：`SSHGateway.spec.serviceType: LoadBalancer` 通过 BGP 向机房 ToR 交换机宣告高可用 ECMP VIP（对外暴露标准 `:22` 端口），流量一跳进入 `sshpiperd` Pod 后直达同集群 `DevBox` Pod IP。
2. **纯 Overlay 隧道网络（无外部 Pod IP / LoadBalancer 路由）**：支持切换 `serviceType: NodePort`（固定单端口如 `:30022` 配合外部四层负载均衡），**永远无需为每台开发机分配独立 NodePort**，彻底突破 NodePort 端口池数量上限。

## 2. 四层 SSH 网关完整设计（全量合入 `wutz/sshgateway` `v0.4.0`）

### 2.1 三层 Gateway API 对齐 CRD 模型（`gateway.scclabs.dev/v1alpha1`）

严格遵循原 [wutz/sshgateway/api/v1alpha1](https://pkg.go.dev/github.com/wutz/sshgateway/api/v1alpha1) 的角色分离设计（平台运维管 `SSHGatewayClass` 与 `SSHGateway`，租户空间内 `DevBoxReconciler` 自动派生 `SSHRoute`）：

| Kind | 作用域 | 核心 Spec 字段与校验规则 | 核心 Status 与标准 Condition 契约 |
| :--- | :--- | :--- | :--- |
| `SSHGatewayClass` | Cluster | `controllerName`（固定 `"gateway.scclabs.dev/ssh-gateway"`）、`description` | `conditions`: `Accepted`（`Accepted` / `Invalid`） |
| `SSHGateway` | Namespaced (`kubeport-system`) | `gatewayClassName`、`serviceType`（`LoadBalancer\|NodePort\|ClusterIP`，默认 `LoadBalancer`）、`routingMode`（`UsernameMux` 默认单端口用户名路由 \| `PortPool` 兼容独立端口池）、`listeners[]`（`name`、`port` 默认 `2222`、`protocol: SSH` 强制仅公钥认证、`allowedRoutes.namespaces{from: Same\|All\|Selector, selector}`） | `addresses[]`（可达 `host:port`）、`listeners[].attachedRoutes`、`portBindings`（仅 `PortPool` 模式原子锁映射表）、`conditions`: `Accepted`、`Programmed`、`Ready` |
| `SSHRoute` | Namespaced (`{workspace}`) | `parentRefs[]`（`name`、`namespace`、`sectionName`）、`rules[]`（`matches[].username` 正则 `^[a-z_][a-z0-9_-]{0,31}$` 全局唯一，标准格式 `{ws}__{devbox}` 或 `{ws}.{devbox}`；`authorizedKeys[]` 1–64 条公钥；`backendRefs[]` 指向同空间 `<name>` `Service`、端口默认 `2222`、后端登录账号 `username` 如 `root`） | `parents[]`（每项含 `parentRef`、`controllerName`、`resolvedHost`、`resolvedPort`、`conditions`: `Accepted` 与 `ResolvedRefs`） |

#### 标准 Condition Reason 全集（100% 继承原 `wutz/sshgateway` 规范）
- **路由准入与监听边界**：`Accepted`、`Invalid`、`GatewayClassNotFound`、`NotGatewayNamespace`、`NoMatchingParent`、`NotAllowedByListeners`（当 `AllowedRoutes` 限定带 `workspace.scclabs.dev/name` 标签的租户命名空间时自动拒绝越界命名空间挂载）。
- **密钥、冲突与后端解析**：`InvalidAuthorizedKeys`、`UsernameConflict`、`BackendNotFound`、`HostKeyNotFound`、`Programmed`、`Pending`、`Ready`、`NotReady`。

### 2.2 纯函数路由规划器与双跳密码学防中间人机制（`pkg/sshgateway`）

完整保留原 [wutz/sshgateway/pkg/sshgateway](https://pkg.go.dev/github.com/wutz/sshgateway/pkg/sshgateway) 零集群依赖纯函数层（`config.go`、`keys.go`、`secret.go`）：

```mermaid
sequenceDiagram
    participant C as 用户 SSH 客户端
    participant P as sshpiperd 网关 Pod
    participant B as DevBox 后端 sshd (:2222)

    Note over P,B: 控制面预置双跳密钥契约:<br/>1. 平台生成全局网关身份密钥 Ed25519 (private_key -> P, authorized_key -> B)<br/>2. DevBox 生成专属 <devbox>-hostkey Secret (ssh_host_ed25519_key -> B, known_hosts_data -> P)
    C->>P: 1. TCP 握手 + SSH 用户名 "{ws}.{box}" + 用户个人私钥签名
    P->>P: 2. 按 sshpiperd.yaml 匹配 Pipe.From，用租户 authorized_keys_data 验签
    P->>B: 3. 向 <service>.<ns>.svc:2222 发起下游连接 (登录账号 BackendUser)
    B-->>P: 4. 出示后端 ssh_host_ed25519_key 主机公钥
    P->>P: 5. 严格校对 known_hosts_data (钉死主机指纹，阻断 Pod IP 漂移复用的 MITM 欺骗!)
    P->>B: 6. 使用平台身份私钥 private_key 完成下游免密认证，建立全双工加密字节管道
```

1. **严格的公钥清洗与降级攻击拦截（`NormalizeAuthorizedKey`）**：
   - 逐行解析 `SSHRouteRule.AuthorizedKeys`，**显式拒绝携带任何 OpenSSH `authorized_keys` 选项（如 `command=`、`from=`、`permitopen=`、`environment=`）的行、拒绝 SSH 证书、拒绝已淘汰的 `ssh-dss`（DSA）密钥以及模长低于 `MinRSABits = 2048` 的弱 RSA 密钥**；
   - 规范化输出不含尾随注释与换行的纯净公钥行并编码为 `authorized_keys_data`（Base64），彻底封堵通过公钥选项注入配置污染 `sshpiperd` 的攻击面。
2. **后端主机密钥钉死（Host-Key Pinning）**：
   - `DevBoxReconciler` 在创建开发机 Service `<name>` 时同步调用 `GenerateEd25519()` 生成持久化 `<name>-hostkey` Secret（含 `ssh_host_ed25519_key` 供开发机 `sshd` 加载，以及平台网关公钥）；
   - `SSHGatewayReconciler` 读取 `<name>-hostkey` 调用 `KnownHostsData(backendAddr, hostPubKey)` 生成 Base64 `known_hosts_data` 写入 `ConfigTo`；若 `<name>-hostkey` 缺失，路由直接置 `ResolvedRefs=False (Reason=HostKeyNotFound)` 拒绝挂载，确保即便集群内 Pod IP 重分配也绝不可能发生跨容器中间人劫持。
3. **确定性用户名抢占裁决与整路由原子拒绝（`Build(privateKey, routes) Plan`）**：
   - 所有候选 `SSHRoute` 严格按 `(CreationTimestamp ASC, Namespace ASC, Name ASC)` 排序：**先创建的路由永久保有争议用户名**，后创建的冲突路由在 `Plan.Problems["ns/name"]` 中返回 `ReasonUsernameConflict`；
   - **原子准入原则**：同一 `SSHRoute` 下只要任一 `Rule` 存在后端缺失、主机密钥缺失、弱公钥或用户名冲突，整条 `SSHRoute` 均不写入 `sshpiperd.yaml`，避免部分生效的半残路由产生不可预期行为。
4. **零重启配置热生效与兼容端口池分配**：
   - `sshpiperd` 的 YAML 插件在**每次新连接建立时动态读取挂载的 `sshpiperd.yaml`**；通过挂载 Secret/ConfigMap（不使用 `subPath` 以保留 Kubelet 原子符号链接刷新）在数秒内无损生效，存量活跃 SSH 长连接零闪断；
   - 若特殊内网环境启用兼容 `PortPool` 模式，**严禁在分散的 `SSHRouteReconciler` 中并发 `List` 挑端口（会引发 TOCTOU 双发撞端口竞态）**，统一收口至单一 `SSHGatewayReconciler` 在 `SSHGateway.status.portBindings` 中经 `resourceVersion` 乐观并发锁原子分配后再回写 `SSHRoute`。

## 3. 七层 HTTP/HTTPS 路由设计（仅支持 [Kubernetes Gateway API](https://gateway-api.sigs.k8s.io/)）

KubePort 全面放弃传统 Kubernetes `networking.k8s.io/v1` `Ingress`，统一通过集群级 `HTTPGateway` 与工作空间级 `GatewayRoute`（CRD 简称 `gwrt`）编排标准 [`gateway.networking.k8s.io/v1`](https://gateway-api.sigs.k8s.io/reference/api-types/httproute/) `Gateway` 与 `HTTPRoute`；并在集群安装了 [Envoy Gateway](https://gateway.envoyproxy.io/) 时通过 `RESTMapper` 自动生成 `gateway.envoyproxy.io/v1alpha1` `SecurityPolicy` 下发客户端源 IP 授权、JWKS 离线验签与外部鉴权：

| 业务场景 | 路由匹配规则与主机名模板 | 鉴权与流量治理机制 |
| :--- | :--- | :--- |
| **推理服务外部高并发访问** (`InferService`) | `https://{svc}-{ws}.{inferDomain}/v1/*` | 边缘网关通过 `SecurityPolicy`（`jwt`）本地缓存 `GET /v1/.well-known/jwks.json`，**零中心库依赖离线验签** 15 分钟 Ed25519 STS JWT 或租户推理密钥；Canary 阶段按 [`HTTPRoute` Traffic Splitting](https://gateway-api.sigs.k8s.io/guides/user-guides/traffic-splitting/) 自动配置权重切分，并支持 SSE 流式长超时 |
| **推理服务账号保护 Web UI** (`InferService`) | `https://ui-{svc}-{ws}.{inferDomain}/*` | 边缘通过 `SecurityPolicy`（`extAuth`）调用 `kp-apiserver` 的 `GET/POST /v1/auth/verify?workspace={ws}`（支持 API Key、会话令牌与 STS JWT 校验及工作空间成员权限验证），仅具备该 `Workspace` 成员角色的用户可访问 |
| **开发机交互式端口预览与 Web 终端** (`DevBox.spec.extraPorts`) | `https://{port}-{devbox}-{ws}.{previewDomain}/*` | 通过 `GatewayRoute`（`authMode: sts-jwt|api-key`）配合 `SecurityPolicy` 实现客户端 IP ACL + 身份认证（`api-key` 模式经 `/v1/auth/verify` 兼容 API Key、会话令牌与 STS JWT），并支持 WebSocket 升级（支撑 JupyterLab、TensorBoard、Gradio、Code-Server 零公网裸奔预览） |

> **边缘数据面离线验签与解耦原则**：集群内 Edge SSH Gateway、Envoy/Gateway API 推理网关与 `kp-o11y-gateway` 均通过定期同步缓存 `kp-apiserver` 的 `GET /.well-known/jwks.json` 在边缘完成 Ed25519 离线验签（会话/API Key 场景可按需调用轻量无状态 `/v1/auth/verify`），大带宽数据流量直达边缘不经过控制面 API Server；控制面维护重启均不影响线上推理与开发机交互。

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

## 4. 在线文件传输引擎详细设计（合入 `wutz/fileserver` -> `cmd/kp-fileagent`）

承接原 `wutz/fileserver` 并在多租户大规模场景下完成安全与成本重构：

1. **架构拓扑与按需懒加载（Scale-to-Zero on Idle）**：
   - 每个租户命名空间维护一个无特权 `kp-fileagent` `Deployment`（挂载该租户获准访问的 `kp-sharedvolume-*` 与独立处于未绑定态的 `kp-clouddisk-*`），绑定纯 CPU 节点池反亲和 GPU 节点；
   - **平时默认 `replicas: 0`（消除千租户空闲 Pod 内存浪费）**：当用户调用 `kpctl storage ls/cp` 或 Web 文件管理器发起 `/v1/workspaces/{ws}/volumes/{vol}:{ls,download,upload}` 请求时，控制面检测到 `kp-fileagent` 副本为 `0` 则即时唤醒 `replicas: 1` 并等待 `< 1s` 就绪（几 MB 静态 Go 二进制），随后由边缘网关凭短效 STS JWT（或私有隧道集群经反向隧道）流式直连转发；`kp-fileagent` 内部记录最近活跃请求时间戳，连续空闲满 `30m` 由控制器自动缩回 `0` 副本。
2. **协议端点与 `pkg/volumeio` 安全边界**：
   - `GET /ls?path=...`：分页流式返回目录项元数据（文件名、大小、`mtime`、权限位、是否为符号链接）；
   - `GET /get?path=...`：支持单文件 `Range` 断点续传下载与目录在线流式 `tar.gz` 打包下载（零本地临时文件落盘）；
   - `PUT /put?path=...&extract=true|false`：流式接收上传字节流或在线解包 `tar.gz`；底层 `pkg/volumeio/tar.go` 强制执行四重安全防线：
     1. `filepath.Clean` 与挂载根前缀校验，彻底拦截 `../` 路径穿越（Tar-Slip 防护）；
     2. 严禁解包绝对路径、块/字符设备节点（`TypeBlock`/`TypeChar`）与 `setuid`/`setgid` 权限位；
     3. 符号链接与硬链接目标必须在挂载根目录内部闭环，防止链接跳出容器读取宿主机或服务账户 Token；
     4. 单次流式解压累计字节数限流保护，防止压缩炸弹（Zip/Tar Bomb）耗尽存储配额。
3. **跨可用区高速数据中转**：结合纯 CPU 规格 `DevBox` 或 `kpctl storage sync` 支持两个集群 `kp-fileagent` 流式管道直传，满足多可用区共享存储间代码与轻量权重的增量同步。

## 5. 分层验证矩阵

- **L0 纯函数单测**：验证 `NormalizeAuthorizedKey` 对 `command=` 选项、证书、DSA 与 `1024-bit` RSA 的 100% 拒绝；验证 `Build` 按 `CreationTimestamp` 裁决 `UsernameConflict` 及整路由原子剔除；验证 `pkg/volumeio` 对 `../../etc/passwd` 与逃逸软链接的拦截。
- **L1 EnvTest 集成测试**：验证 `AllowedRoutes` 命名空间选择器隔离、缺失 `<svc>-hostkey` 时上报 `HostKeyNotFound`、以及 `PortPool` 并发创建 20 条 `SSHRoute` 零端口碰撞。
- **L2/L3 端到端数据面探针**：使用集群外独立容器执行 [Bats-core](https://bats-core.readthedocs.io/) 真实 `ssh` 登录、`scp` 传输、本地端口转发与伪造后端 HostKey 篡改拦截测试。
