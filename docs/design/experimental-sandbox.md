# 实验性功能提前架构设计：智能体高密度安全沙箱（`modules/sandbox`）

> **状态声明：实验性功能（Experimental / Alpha）**
> 本项目当前核心生产交付目标为开发机（`devbox`）、训练任务（`train`）、推理服务（`infer`）及配套底座服务。安全沙箱（`sandbox`）模块作为支撑 AI Agent 工具执行与强化学习代码评测的实验性功能完成提前架构设计与原型建模，在 `charts/kp-cluster` 中可通过 `--set modules.sandbox=false` 独立关闭。

- **API Group / Version**：`sandbox.scclabs.dev/v1alpha1`
- **隔离运行时生态**：[gVisor (`runsc`)](https://gvisor.dev/docs/user_guide/quick_start/kubernetes/)、[Kata Containers](https://katacontainers.io/)、Kubernetes `RuntimeClass` 与 `NetworkPolicy`
- **模块定位**：通过 **`SandboxPool`（常驻热池） → `Sandbox`（单实例隔离载体） → `SandboxClaim`（CAS 原子租约）** 三元模型，提供百毫秒级领用与用完即毁的强隔离不可信代码执行环境。

## 1. 常驻热池 + CAS 无锁绑定 + 用完即毁状态机

```mermaid
stateDiagram-v2
    [*] --> Warm: SandboxPool 维持 warmPoolSize 个就绪 Pod
    Warm --> Claimed: SandboxClaim 乐观锁 CAS 绑定<br/>(校验 status.claimRef 为空且 template-hash 为最新)
    Claimed --> Running: 写入 bootstrapFiles，执行命令 / 文件传输
    Running --> Releasing: 主动标记 spec.released=true 或到达 TTL (status.expiresAt)
    Releasing --> [*]: 强制销毁 Sandbox CR 与底层脏 Pod<br/>(绝不回收复用；Pool 异步补充全新干净实例)
```

## 2. 已落地安全加固与后续工程改进规划

对照当前代码（`modules/sandbox/pkg/sandboxpack/sandbox.go` 与控制器），**热池模板滚动换血（§2.3）与最小权限安全上下文 / `SizeLimit` 保底定额（§2.4）已合入代码实现**，以下 §2.1 与 §2.2 记录后续计划演进的进程模型改进：

### 2.1 【后续改进规划一】`sandbox-agent serve --port 8080` PID 1 守护（目标架构）

- **当前实现现状**：`sandboxpack.Pod` 默认主容器运行 `DefaultCommand = []string{"/bin/sh", "-c", "sleep infinity"}`，且未挂载 `:8080/healthz` HTTP `ReadinessProbe`（执行与文件传输通过 `kp-apiserver` / Kubernetes exec API 或代理接入）。
- **规划目标架构**：
  - 将主容器切换为静态编译 `/opt/kubeport/bin/sandbox-agent serve --port 8080` 作为 **PID 1 入口守护进程**，统一承担孤儿子进程 `waitpid` 回收、`-pgid` 超时进程树熔断与 `:8080/healthz` `ReadinessProbe` 就绪探针。

### 2.2 【后续改进规划二】运行时 `PATH` 动态前置保留用户工具链（目标架构）

- **当前实现现状**：`sandboxpack` 在容器环境静态调用 `addPath(pod, "/opt/kubeport/bin")`。
- **规划目标架构**：待切换至 `sandbox-agent` PID 1 模式后，在守护进程启动子命令时动态读取镜像自身 `PATH` 前置拼接工具目录，完整保留镜像预置的 Conda / Node / Rust 目录。

### 2.3 【已实现】`SandboxPool` 镜像更新热池滚动换血机制（Template Hash Rollout）

- `SandboxPoolReconciler`（`modules/sandbox/controller/sandboxpool_controller.go`）计算池规格摘要写入 `Sandbox` **注解** `kubeport.scclabs.dev/template-hash`（`wellknown.AnnotationTemplateHash`）：
  1. `SandboxClaim` 抢占绑定时优先/严格校验匹配当前最新 `template-hash` 的 `Warm` 实例；
  2. 池调谐器对持有旧 Hash 且未被领用（`Warm`）的陈旧空闲沙箱分批销毁并补建新 Hash 实例，已被领用（`Claimed`）的实例不受干扰直至正常释放。

### 2.4 【已实现】容器安全上下文加固与 `SizeLimit` 严格校验

1. **最小权限 `SecurityContext`**：除强制绑定 `RuntimeClass`（[gVisor](https://gvisor.dev/docs/user_guide/quick_start/kubernetes/) / [Kata](https://katacontainers.io/)）与禁用 `AutomountServiceAccountToken` 外，显式注入 `allowPrivilegeEscalation: false`、`capabilities: {drop: ["ALL"]}` 及 `seccompProfile: {type: RuntimeDefault}`。
2. **保底磁盘定额 `SizeLimit`**：对沙箱 `/workspace` 临时存储卷强制施加容量上限（默认 `10Gi` 保底，非法字符串不回退为无限制），防止恶意代码耗尽宿主机 Kubelet 空间。
