/**
 * Bilingual Chinese / English localization with automatic browser locale
 * detection (`auto` | `zh` | `en`).
 *
 * Persists the user's preference in `localStorage` (`kp.lang`) and reacts to
 * `window` `languagechange` events when set to `auto`, switching the entire
 * console instantaneously without a page reload.
 */

import { useEffect, useState } from "react";
import type { ResourceCategory } from "./resources/definitions";
import type { UserRole } from "./rbac";

export type LangMode = "auto" | "zh" | "en";
export type Locale = "zh" | "en";

const STORAGE_KEY = "kp.lang";
const EVENT_NAME = "kp:lang-changed";

export function detectSystemLocale(): Locale {
  try {
    const langs =
      Array.isArray(navigator.languages) && navigator.languages.length > 0
        ? navigator.languages
        : [navigator.language || "en"];
    for (const lang of langs) {
      if (typeof lang === "string" && lang.toLowerCase().startsWith("zh")) {
        return "zh";
      }
    }
  } catch {
    /* ignore navigator errors */
  }
  return "en";
}

export function storedLangMode(): LangMode {
  try {
    const raw = localStorage.getItem(STORAGE_KEY);
    if (raw === "auto" || raw === "zh" || raw === "en") {
      return raw;
    }
  } catch {
    /* ignore storage errors */
  }
  return "auto";
}

export function resolveLocale(mode: LangMode): Locale {
  return mode === "auto" ? detectSystemLocale() : mode;
}

export function applyDocumentLang(locale: Locale): void {
  try {
    document.documentElement.lang = locale === "zh" ? "zh-CN" : "en";
  } catch {
    /* ignore */
  }
}

export function setLangMode(mode: LangMode): void {
  try {
    localStorage.setItem(STORAGE_KEY, mode);
  } catch {
    /* ignore storage errors */
  }
  applyDocumentLang(resolveLocale(mode));
  window.dispatchEvent(new CustomEvent<LangMode>(EVENT_NAME, { detail: mode }));
}

export function nextLangMode(cur: LangMode): LangMode {
  if (cur === "auto") return "zh";
  if (cur === "zh") return "en";
  return "auto";
}

/* ---- Translations ------------------------------------------------------- */

const MESSAGES = {
  // Brand & Shell
  "shell.quickJump": { zh: "快速跳转…", en: "Quick jump…" },
  "shell.quickJumpTitle": { zh: "快速跳转与命令面板 (⌘K)", en: "Quick jump & commands (⌘K)" },
  "shell.hideSidebar": { zh: "隐藏侧边栏", en: "Hide sidebar" },
  "shell.showSidebar": { zh: "显示侧边栏", en: "Show sidebar" },
  "shell.cluster": { zh: "集群", en: "Cluster" },
  "shell.clusters": { zh: "集群列表", en: "Clusters" },
  "shell.allClusters": { zh: "全部集群 ({n})", en: "All ({n})" },
  "shell.tenant": { zh: "租户", en: "Tenant" },
  "shell.allTenants": { zh: "全部租户 ({n})", en: "All tenants ({n})" },
  "shell.noTenant": { zh: "未绑定租户", en: "No tenant" },
  "shell.workspace": { zh: "空间", en: "WS" },
  "shell.workspaceFull": { zh: "工作空间", en: "Workspace" },
  "shell.allWorkspaces": { zh: "全部工作空间 ({n})", en: "All workspaces ({n})" },
  "shell.allWorkspacesPlaceholder": { zh: "全部工作空间", en: "All workspaces" },
  "shell.noWorkspacesAvailable": { zh: "暂无可用工作空间", en: "No workspaces available" },
  "shell.notSignedIn": { zh: "未登录", en: "Not signed in" },
  "shell.openTerminal": { zh: "打开 Web 终端", en: "Open Web Terminal" },
  "shell.settings": { zh: "设置", en: "Settings" },
  "shell.settingsTip": { zh: "账号凭证、外观与语言设置", en: "Credentials, Appearance & Language" },
  "shell.pauseRefresh": { zh: "暂停自动刷新", en: "Pause live auto-refresh" },
  "shell.resumeRefresh": { zh: "恢复自动刷新", en: "Resume live auto-refresh" },
  "shell.paused": { zh: "已暂停", en: "paused" },
  "shell.connecting": { zh: "正在连接…", en: "Connecting…" },
  "shell.connectingTo": { zh: "正在连接 {name}…", en: "Connecting to {name}…" },
  "shell.connectingSub": {
    zh: "正在校验身份凭证并加载集群资源视图",
    en: "Verifying credentials and loading cluster inventory",
  },

  // Roles
  "role.platform_admin": { zh: "超级管理员", en: "Super Admin" },
  "role.tenant_admin": { zh: "租户管理员", en: "Tenant Admin" },
  "role.user": { zh: "普通用户", en: "Member" },
  "role.platform_admin.desc": {
    zh: "拥有平台全局权限，可管理所有租户、工作空间及集群基础设施",
    en: "Cluster-wide authority across all tenants, workspaces, and infrastructure",
  },
  "role.tenant_admin.desc": {
    zh: "拥有所管租户权限，可管理租户内的工作空间、配额与成员",
    en: "Delegated admin for assigned tenant(s): manage workspaces, quotas, and members",
  },
  "role.user.desc": {
    zh: "拥有授权工作空间权限，可管理常规计算、沙箱、存储与模型负载",
    en: "Workspace member: manage workloads, sandboxes, storage, models, and images",
  },

  // Top-level Navigation (aligned with Volcengine MLP domains)
  "nav.overview": { zh: "联邦概览", en: "Fleet Overview" },
  "nav.overviewL1": { zh: "概览页", en: "Overview" },
  "nav.overviewShort": { zh: "总览", en: "Overview" },
  "nav.productTitle": { zh: "机器学习平台", en: "ML Platform" },
  "nav.tenants": { zh: "租户管理", en: "Tenants" },
  "nav.myTenant": { zh: "所属租户", en: "My Tenant" },
  "nav.workspaces": { zh: "工作空间", en: "Workspaces" },
  "nav.resourcepools": { zh: "资源组", en: "Resource Groups" },
  "nav.metering": { zh: "用量计量", en: "Metering" },
  "nav.globalConfig": { zh: "全局配置", en: "Global Config" },
  "nav.adminSection": { zh: "管理", en: "Management" },
  "nav.workloads": { zh: "训练 & 推理", en: "Training & Inference" },
  "nav.beta": { zh: "Beta", en: "Beta" },
  "nav.group.sandboxes": { zh: "AI 沙箱", en: "AI Sandboxes" },
  "nav.group.images": { zh: "镜像中心", en: "Image Registry" },
  "nav.group.models_data": { zh: "模型与数据", en: "Models & Data" },
  "nav.group.storage": { zh: "存储与挂载", en: "Storage & Mounts" },
  "nav.group.resourcegroups": { zh: "资源组", en: "Resource Groups" },
  "nav.group.gateway": { zh: "网关与密钥", en: "Gateway & Keys" },

  // Architecture Layer Badges
  "layer.l1Short": { zh: "L1 单集群", en: "L1 Local" },
  "layer.l2Short": { zh: "L2 联邦", en: "L2 Fleet" },
  "layer.l1Full": { zh: "Layer 1 · 单集群模式 (Standalone)", en: "Layer 1 · Standalone Mode" },
  "layer.l2Full": { zh: "Layer 2 · 多集群联邦模式 (Fleet)", en: "Layer 2 · Multi-Cluster Fleet" },

  // Overview (Layer 1 Console Overview & Layer 2 Fleet Overview — Volcengine MLP layout)
  "overview.welcomeL1": { zh: "欢迎来到机器学习平台", en: "Welcome to ML Platform" },
  "overview.welcomeL2": { zh: "欢迎来到多集群联邦机器学习平台", en: "Welcome to Federated ML Platform" },
  "overview.welcomeDescL1": {
    zh: "面向算法工程师与平台团队的一站式云原生 AI 算力控制台，覆盖开发机、分布式训练、强化学习与沙箱实验及多租户资源组调度（当前集群：{cluster}）。",
    en: "Cloud-native AI compute console for DevBoxes, distributed training, RL & sandbox experiments, online serving, and multi-tenant resource groups (cluster: {cluster}).",
  },
  "overview.welcomeDescL2": {
    zh: "跨多算力集群统一调度与联邦治理控制面，支持 mTLS 反向隧道接入、联邦租户、路由队列与全网可启动算力库存查询。",
    en: "Multi-cluster AI control plane with mTLS tunnel federation, federated tenancy, routing queues, and real-time startable inventory.",
  },
  "overview.bannerTitleL1": {
    zh: "完整体验机器学习平台依赖全局配置与集群网关凭证，当前运行在单集群模式（Layer 1）",
    en: "Full console workflows rely on Global Config & gateway credentials — running in Layer 1 standalone mode",
  },
  "overview.bannerTitleL2": {
    zh: "当前运行在多集群联邦模式（Layer 2），已接入 {total} 个集群（{ready} 个就绪）",
    en: "Running in Layer 2 fleet mode across {total} clusters ({ready} ready)",
  },
  "overview.bannerItems": {
    zh: "已启用：CRD 生命周期 · Kueue 资源组与队列 · 实时容器日志 (:logs) · 离散库存 (/v1/inventory) · 边缘监控直连 (STS)",
    en: "Active: CRD lifecycle · Kueue resource groups & queues · Live pod logs (:logs) · Startable inventory · Edge STS observability",
  },
  "overview.goGlobalConfig": { zh: "前往配置", en: "Configure" },
  "overview.quickStartTitle": { zh: "快速开始", en: "Quick Start" },
  "overview.quickStartSub": { zh: "零门槛体验完整模型生命周期", en: "Launch core AI workflows end-to-end" },
  "overview.cardDevSpeed": { zh: "1 分钟可开发", en: "Dev in 1 min" },
  "overview.cardTrainSpeed": { zh: "30 秒可训练", en: "Train in 30s" },
  "overview.cardInferSpeed": { zh: "3 分钟可服务", en: "Serve in 3 min" },
  "overview.cardDevKicker": { zh: "交互式容器开发", en: "Interactive Dev" },
  "overview.cardDevTitle": { zh: "快速拉起开发环境 ｜ 支持 SSH 调试", en: "Spin up GPU DevBoxes with SSH" },
  "overview.cardDevDesc": {
    zh: "预置多种 AI 镜像与共享存储挂载，秒级启动开发机实例并支持一键提交镜像快照。",
    en: "Launch containerized GPU workstations with preset images, shared storage mounts, and image commit.",
  },
  "overview.cardDevCta": { zh: "立即创建", en: "Open DevBoxes" },
  "overview.cardTrainKicker": { zh: "分布式 GPU 训练", en: "Distributed Training" },
  "overview.cardTrainTitle": { zh: "自定义任务", en: "Custom Training Jobs" },
  "overview.cardTrainDesc": {
    zh: "支持 PyTorch / Ray / MPI 多机多卡训练与 Kueue 队列排队，实时查看日志与状态。",
    en: "Run PyTorch, Ray, or MPI jobs on Kueue queues with RDMA resource groups and live log streaming.",
  },
  "overview.cardTrainCta": { zh: "发起任务", en: "Open Jobs" },
  "overview.cardInferKicker": { zh: "模型推理部署", en: "Model Serving" },
  "overview.cardInferTitle": { zh: "在线服务", en: "Online Serving" },
  "overview.cardInferDesc": {
    zh: "一键发布多副本在线推理服务，支持弹性扩缩容与滚动 / 金丝雀版本发布。",
    en: "Deploy multi-replica inference services with replica scaling and progressive canary rollouts.",
  },
  "overview.cardInferCta": { zh: "部署服务", en: "Open Services" },
  "overview.viewDetail": { zh: "查看列表", en: "View list" },
  "overview.quickGuide": { zh: "快速指引", en: "Quick Guides" },
  "overview.l1Subtitle": {
    zh: "单集群 {cluster} · 资源组容量、可启动规格槽位与实时工作负载",
    en: "Cluster {cluster} · resource group capacity, startable flavor slots, and live workloads",
  },
  "overview.l2Subtitle": {
    zh: "{total} 个集群 · {ready} 个就绪 · {agents} 条安全隧道 · {tenants} 个联邦租户",
    en: "{total} clusters · {ready} ready · {agents} live tunnels · {tenants} federated tenants",
  },
  "overview.quickActions": { zh: "实验与高频工作台", en: "Experiments & Workbench" },
  "overview.qaDevBox": { zh: "开发机", en: "DevBox" },
  "overview.qaDevBoxSub": { zh: "交互式容器开发与 SSH 接入", en: "Interactive GPU container & SSH" },
  "overview.qaTrain": { zh: "自定义任务", en: "Training Job" },
  "overview.qaTrainSub": { zh: "分布式 PyTorch / Ray / MPI 训练", en: "Distributed PyTorch / Ray / MPI" },
  "overview.qaInfer": { zh: "在线服务", en: "Online Service" },
  "overview.qaInferSub": { zh: "多副本推理、扩缩容与金丝雀发布", en: "Replica scaling & canary rollouts" },
  "overview.qaRl": { zh: "强化学习", en: "RL Jobs" },
  "overview.qaRlSub": { zh: "GRPO / PPO / Agentic 三角色协同训练", en: "GRPO / PPO / Agentic 3-role RL" },
  "overview.qaImage": { zh: "镜像中心", en: "Image Registry" },
  "overview.qaImageSub": { zh: "预置镜像、私有仓库与 BuildKit 构建", en: "Preset images, repos & BuildKit" },
  "overview.qaSandbox": { zh: "AI 沙箱", en: "AI Sandboxes" },
  "overview.qaSandboxSub": { zh: "毫秒级温池申请、命令调试与释放", en: "Warm pool claims & isolated exec" },
  "overview.qaQueues": { zh: "队列管理", en: "Queues" },
  "overview.qaQueuesSub": { zh: "Kueue 配额与 L2 路由队列绑定", en: "Kueue quotas & L2 routing queues" },
  "overview.kpiGpu": { zh: "资源组 GPU 容量", en: "GPU Capacity" },
  "overview.kpiNodes": { zh: "资源组节点", en: "Resource Group Nodes" },
  "overview.kpiWorkloads": { zh: "工作负载总览", en: "Workloads in Scope" },
  "overview.kpiPods": { zh: "运行中 Pods", en: "Running Pods" },
  "overview.kpiStartable": { zh: "全网可启动实例槽位", en: "Startable Slots" },
  "overview.sectionPools": { zh: "资源组与可启动规格槽位", en: "Resource Groups & Startable Slots" },
  "overview.sectionInventory": { zh: "全网可启动算力库存（/v1/inventory）", en: "Fleet Startable Inventory (/v1/inventory)" },
  "overview.sectionWorkloads": { zh: "活跃工作负载快照", en: "Active Workloads Snapshot" },
  "overview.sectionClusters": { zh: "算力集群拓扑", en: "Compute Clusters" },
  "overview.viewAll": { zh: "查看全部", en: "View all" },
  "overview.noPools": { zh: "暂无资源组配置", en: "No resource groups configured" },
  "overview.noPoolsBody": {
    zh: "超级管理员可在「资源组」页面创建 ResourcePool 并关联节点标签与实例规格。",
    en: "A Super Admin can register ResourcePools and InstanceTypes under Resource Groups.",
  },
  "overview.noWorkloads": { zh: "当前作用域下暂无活跃工作负载", en: "No active workloads in current scope" },
  "overview.noWorkloadsBody": {
    zh: "可通过上方快速开始卡片创建开发机、自定义训练任务或在线推理服务。",
    en: "Use the Quick Start cards above to launch a DevBox, Training Job, or Online Service.",
  },
  "overview.selectWsHint": {
    zh: "请在顶部栏选择一个工作空间以加载该空间的开发机、训练与推理负载快照。",
    en: "Select a workspace in the top bar to inspect its DevBoxes, Training Jobs, and Online Services.",
  },
  "overview.startableSlots": { zh: "可启动槽位", en: "Startable" },
  "overview.boundaryNote": {
    zh: "架构边界说明：Hub 控制面提供离散容量、生命周期与纯物理计量；单卡监控大盘由边缘 kp-o11y-gateway（STS JWT）直连，定价计费归属上层 Layer 3。",
    en: "Architecture boundary: Hub serves discrete inventory, lifecycle, and pure physical metering; per-GPU telemetry streams from edge kp-o11y-gateway via STS JWT, and billing lives in Layer 3.",
  },
  "overview.viewCapabilities": { zh: "查看能力边界", en: "View capability matrix" },

  // Theme & Language
  "theme.label": { zh: "主题外观", en: "Appearance" },
  "theme.system": { zh: "跟随系统", en: "System" },
  "theme.light": { zh: "浅色模式", en: "Light" },
  "theme.dark": { zh: "深色模式", en: "Dark" },
  "theme.toast": { zh: "外观已切换：{mode}", en: "Appearance: {mode}" },
  "theme.tip.system": { zh: "主题：跟随系统（点击切至浅色）", en: "Theme: System (click for Light)" },
  "theme.tip.light": { zh: "主题：浅色（点击切至深色）", en: "Theme: Light (click for Dark)" },
  "theme.tip.dark": { zh: "主题：深色（点击跟随系统）", en: "Theme: Dark (click for System)" },

  "lang.label": { zh: "界面语言", en: "Language" },
  "lang.auto": { zh: "自动", en: "Auto" },
  "lang.autoLong": { zh: "跟随本地语言", en: "Auto (System)" },
  "lang.zh": { zh: "中文", en: "中文" },
  "lang.en": { zh: "English", en: "English" },
  "lang.toast": { zh: "语言已切换：{mode}", en: "Language: {mode}" },
  "lang.tip.auto": {
    zh: "语言：跟随本地（当前中文，点击切换）",
    en: "Language: Auto (English, click to switch)",
  },
  "lang.tip.zh": { zh: "语言：简体中文（点击切至 English）", en: "Language: Chinese (click for English)" },
  "lang.tip.en": { zh: "语言：English（点击跟随系统）", en: "Language: English (click for Auto)" },

  // Auth / Sign-in
  "auth.title": { zh: "登录 KubePort 控制台", en: "Sign in to KubePort" },
  "auth.settingsTitle": { zh: "集群设置", en: "Cluster Settings" },
  "auth.signIn": { zh: "登录", en: "Sign in" },
  "auth.signingIn": { zh: "正在登录…", en: "Signing in…" },
  "auth.signOut": { zh: "退出登录", en: "Sign out" },
  "auth.ledeStandalone": {
    zh: "通过 KubePort 语义网关统一管理计算集群 {cluster} 的多租户与 AI 负载。",
    en: "Manage compute cluster {cluster} through the KubePort semantic API gateway.",
  },
  "auth.ledeFleet": {
    zh: "面向多集群 GPU 算力的统一 AI 基础设施控制平面。",
    en: "Unified AI infrastructure control plane across your registered GPU compute clusters.",
  },
  "auth.rejectedMsg": {
    zh: "当前保存的会话或 API Key 已被拒绝（HTTP 401）。",
    en: "Your saved session or API key was rejected (HTTP 401).",
  },
  "auth.rejectedHint": {
    zh: "会话可能已过期或网关已重启，请在下方重新登录。",
    en: "The previous session may have expired or been invalidated after a gateway restart. Sign in again below.",
  },
  "auth.subStandalone": {
    zh: "集群 {cluster} · 需要身份认证",
    en: "Cluster {cluster} · authentication required",
  },
  "auth.subFleet": {
    zh: "请使用账号密码、SSO 或 API Key 登录",
    en: "Authenticate with your account or API key",
  },
  "auth.account": { zh: "账号", en: "Account" },
  "auth.password": { zh: "密码", en: "Password" },
  "auth.ssoBtn": { zh: "使用单点登录 (SSO)", en: "Sign in with SSO" },
  "auth.orAccount": { zh: "或使用账号密码登录", en: "or with an account" },
  "auth.signedInAs": { zh: "已登录：{principal}", en: "signed in as {principal}" },
  "auth.openConsole": { zh: "进入控制台", en: "Open cluster console" },
  "auth.clearExpired": { zh: "清除过期会话", en: "Clear expired session" },
  "auth.expiredBadge": {
    zh: "保存的会话已过期或无效，请重新登录",
    en: "saved session expired or invalid — sign in again",
  },
  "auth.enterAccountErr": {
    zh: "请输入账号（name@tenant）与密码",
    en: "enter the account login (name@tenant) and its password",
  },

  // Common actions & filters
  "common.all": { zh: "全部", en: "All" },
  "common.active": { zh: "运行中", en: "Active" },
  "common.pending": { zh: "等待中", en: "Pending" },
  "common.failed": { zh: "异常", en: "Failed" },
  "common.suspended": { zh: "已挂起", en: "Suspended" },
  "common.ready": { zh: "就绪", en: "Ready" },
  "common.refresh": { zh: "刷新", en: "Refresh" },
  "common.create": { zh: "新建", en: "New" },
  "common.open": { zh: "打开", en: "Open" },
  "common.manage": { zh: "管理", en: "Manage" },
  "common.inspect": { zh: "详情", en: "Inspect" },
  "common.edit": { zh: "编辑", en: "Edit" },
  "common.delete": { zh: "删除", en: "Delete" },
  "common.save": { zh: "保存", en: "Save" },
  "common.clear": { zh: "清除", en: "Clear" },
  "common.add": { zh: "添加", en: "Add" },
  "common.remove": { zh: "移除", en: "Remove" },
  "common.close": { zh: "关闭", en: "Close" },
  "common.cancel": { zh: "取消", en: "Cancel" },
  "common.copy": { zh: "复制", en: "Copy" },
  "common.suspend": { zh: "挂起", en: "Suspend" },
  "common.resume": { zh: "恢复", en: "Resume" },
  "common.name": { zh: "名称", en: "Name" },
  "common.displayName": { zh: "显示名称", en: "Display name" },
  "common.status": { zh: "状态", en: "Status" },
  "common.age": { zh: "创建时间", en: "Age" },
  "common.actions": { zh: "操作", en: "Actions" },
  "common.search": { zh: "搜索…", en: "Search…" },
  "common.readOnly": { zh: "只读", en: "Read-only" },
  "common.yes": { zh: "是", en: "yes" },
  "common.no": { zh: "否", en: "no" },

  // Tenants Management View (Layer 1 CRD & Layer 2 Federated)
  "tenants.title": { zh: "租户管理", en: "Tenants" },
  "tenants.myTitle": { zh: "所属租户", en: "My Tenant" },
  "tenants.subtitle": {
    zh: "共 {n} 个租户 · 管理单集群租户隔离边界、租户管理员、允许资源组与配额上限",
    en: "{n} tenants · manage single-cluster isolation, delegated admins, allowed resource groups, and quotas",
  },
  "tenants.subtitleFleet": {
    zh: "共 {n} 个联邦租户 · 支持直客（DIRECT）、渠道批发（WHOLESALE）与二级子租户（SUB_TENANT）",
    en: "{n} federated tenants · supports DIRECT, WHOLESALE, and 1-level SUB_TENANT hierarchy",
  },
  "tenants.readonlySub": {
    zh: "租户管理员只读视图 · 如需调整配额或资源组白名单请联系超级管理员",
    en: "Read-only view for Tenant Admins · contact a Super Admin to adjust quotas or allowed pools",
  },
  "tenants.l1Hint": {
    zh: "当前运行在 Layer 1 单集群模式，仅支持单级直客租户（Tenant CRD）；渠道批发（WHOLESALE）与子租户（SUB_TENANT）层级在 Layer 2 多集群联邦模式下启用。",
    en: "Running in Layer 1 standalone mode (single-tier Tenant CRD). WHOLESALE & SUB_TENANT hierarchy activates in Layer 2 Fleet mode.",
  },
  "tenants.search": { zh: "搜索租户名称、管理员或 Cohort…", en: "Search tenants, admins, cohort…" },
  "tenants.searchFleet": { zh: "搜索租户标识、类型、父租户或域名…", en: "Search slug, type, parent, custom domain…" },
  "tenants.newBtn": { zh: "新建租户", en: "New Tenant" },
  "tenants.metricTotal": { zh: "租户总数", en: "Total tenants" },
  "tenants.metricActive": { zh: "活跃租户", en: "Active" },
  "tenants.metricSuspended": { zh: "已挂起", en: "Suspended" },
  "tenants.metricWorkspaces": { zh: "已分配工作空间", en: "Workspaces" },
  "tenants.metricWholesale": { zh: "渠道 / 子租户", en: "Wholesale / Sub" },
  "tenants.colAdmins": { zh: "租户管理员", en: "Tenant Admins" },
  "tenants.colPools": { zh: "允许资源组", en: "Allowed Pools" },
  "tenants.colWorkspaces": { zh: "工作空间", en: "Workspaces" },
  "tenants.colGPUs": { zh: "GPU 配额", en: "GPUs" },
  "tenants.colCohort": { zh: "Kueue Cohort", en: "Cohort" },
  "tenants.colType": { zh: "租户类型", en: "Type" },
  "tenants.colParent": { zh: "上级租户", en: "Parent Tenant" },
  "tenants.colDomain": { zh: "白标域名", en: "Custom Domain" },
  "tenants.typeDirect": { zh: "直客 (DIRECT)", en: "DIRECT" },
  "tenants.typeWholesale": { zh: "批发渠道 (WHOLESALE)", en: "WHOLESALE" },
  "tenants.typeSub": { zh: "二级子租户 (SUB_TENANT)", en: "SUB_TENANT" },
  "tenants.createFleetTitle": { zh: "新建联邦租户", en: "New Federated Tenant" },
  "tenants.createFleetSub": {
    zh: "写入 Hub Store（POST /v1/tenants），子租户最多支持 1 层挂载到 WHOLESALE/DIRECT 父租户",
    en: "Persists to Hub Store (POST /v1/tenants). SUB_TENANT attaches to a top-level WHOLESALE/DIRECT parent (max depth 1).",
  },
  "tenants.slugLabel": { zh: "租户标识 (Slug / ID)", en: "Tenant Slug / ID" },
  "tenants.parentLabel": { zh: "上级父租户（仅子租户必填）", en: "Parent Tenant (required for SUB_TENANT)" },
  "tenants.domainLabel": { zh: "自定义白标域名（可选）", en: "Custom White-label Domain (optional)" },
  "tenants.createdToast": { zh: "已创建联邦租户 {name}", en: "Created federated tenant {name}" },
  "tenants.deletedToast": { zh: "已删除租户 {name}", en: "Deleted tenant {name}" },
  "tenants.confirmDelete": {
    zh: "确认删除联邦租户「{name}」？此操作不可撤销。",
    en: 'Delete federated tenant "{name}"? This cannot be undone.',
  },
  "tenants.affectedWsToast": {
    zh: "已{action}租户 {name}（影响工作空间：{ws}）",
    en: "{action} tenant {name} (affected workspaces: {ws})",
  },
  "tenants.viewWorkspaces": { zh: "工作空间", en: "Workspaces" },
  "tenants.emptyTitle": { zh: "暂无租户", en: "No tenants yet" },
  "tenants.emptyMatch": { zh: "没有匹配的租户", en: "No matching tenants" },
  "tenants.emptyBody": {
    zh: "点击右上角「新建租户」创建租户隔离边界，并为其指定租户管理员和资源组白名单。",
    en: "Create a Tenant to establish organizational isolation, delegated Tenant Admins, and resource group allowlists.",
  },
  "tenants.emptyMatchBody": {
    zh: "请尝试清空搜索关键词或切换状态筛选。",
    en: "Try clearing your search or status filter.",
  },
  "tenants.noPermissionTitle": { zh: "需要超级管理员权限", en: "Super Admin access required" },
  "tenants.noPermissionBody": {
    zh: "当前身份（{role}）仅支持管理工作空间内资源，无法访问全局租户管理。",
    en: "Your current role ({role}) is scoped to workload management and cannot access global Tenant management.",
  },
  "tenants.backToWorkloads": { zh: "返回开发与训练", en: "Back to workloads" },
  "tenants.suspendedToast": { zh: "已挂起租户 {name}", en: "Suspended tenant {name}" },
  "tenants.resumedToast": { zh: "已恢复租户 {name}", en: "Resumed tenant {name}" },
  "tenants.switchedToast": { zh: "已切换至租户：{name}", en: "Switched tenant scope: {name}" },
  "tenants.allSwitchedToast": { zh: "已切换至全部租户视图", en: "Switched to all tenants" },

  // Routing Queues (Layer 2 Fleet)
  "rq.title": { zh: "联邦路由队列（Layer 2 Routing Queues）", en: "Fleet Routing Queues (Layer 2)" },
  "rq.subtitle": {
    zh: "将工作空间逻辑队列名绑定到指定物理集群与资源组，提交任务无需硬编码集群名",
    en: "Anchor logical workspace queue names to a physical cluster and resource group so workloads route without hardcoding cluster placement",
  },
  "rq.l1Notice": {
    zh: "当前为 Layer 1 单集群模式：调度队列直接由本地 Kueue Queue CRD（下表）驱动。跨集群路由队列（/v1/workspaces/{ws}/routingQueues）在 Layer 2 多集群联邦模式下自动启用。",
    en: "Layer 1 standalone mode schedules directly via local Kueue Queue CRDs below. Cross-cluster Routing Queues (/v1/workspaces/{ws}/routingQueues) activate in Layer 2 Fleet mode.",
  },
  "rq.selectWs": {
    zh: "请先在左侧边栏选择一个工作空间以管理该空间的联邦路由队列。",
    en: "Select a workspace in the left sidebar to manage its Fleet Routing Queues.",
  },
  "rq.addBtn": { zh: "绑定路由队列", en: "Bind Routing Queue" },
  "rq.name": { zh: "逻辑队列名", en: "Queue Name" },
  "rq.cluster": { zh: "目标集群", en: "Target Cluster" },
  "rq.pool": { zh: "资源组 (ResourcePool)", en: "Resource Group" },
  "rq.guaranteed": { zh: "保障卡数", en: "Guaranteed GPUs" },
  "rq.burst": { zh: "弹性上限", en: "Burst GPUs" },
  "rq.priority": { zh: "优先级", en: "Priority Class" },
  "rq.empty": {
    zh: "工作空间 {ws} 尚未配置联邦路由队列。",
    en: "No fleet routing queues bound for workspace {ws} yet.",
  },
  "rq.savedToast": { zh: "已保存路由队列 {name} → {cluster}", en: "Saved routing queue {name} → {cluster}" },
  "rq.deletedToast": { zh: "已删除路由队列 {name}", en: "Deleted routing queue {name}" },

  // Workspaces View
  "ws.title": { zh: "工作空间", en: "Workspaces" },
  "ws.subtitle": {
    zh: "共 {n} 个工作空间 · 隔离命名空间、成员权限、配额与资源组",
    en: "{n} workspaces · isolate namespaces, members, quotas, and resource groups",
  },
  "ws.subtitleTenant": {
    zh: "租户 {tenant} 下共 {n} 个工作空间 · 管理成员、配额与资源组",
    en: "{n} workspaces in tenant {tenant} · manage members, quotas, and resource groups",
  },
  "ws.detailSub": {
    zh: "实时对象统计与工作空间策略（成员、配额、资源组、路由队列、镜像仓库）",
    en: "Live object counts and workspace policy (members, quotas, resource groups, routing queues, registry)",
  },
  "ws.detailSubReadonly": {
    zh: "当前工作空间实时对象统计与只读配置摘要",
    en: "Live object counts and read-only policy summary for this workspace",
  },
  "ws.allBtn": { zh: "全部工作空间", en: "All Workspaces" },
  "ws.newBtn": { zh: "新建工作空间", en: "New Workspace" },
  "ws.search": { zh: "搜索工作空间…", en: "Search workspaces…" },
  "ws.colTenant": { zh: "所属租户", en: "Tenant" },
  "ws.colPools": { zh: "资源组", en: "Resource Groups" },
  "ws.colMembers": { zh: "成员数", en: "Members" },
  "ws.emptyTitle": { zh: "暂无工作空间", en: "No workspaces yet" },
  "ws.emptyMatch": { zh: "没有匹配的工作空间", en: "No matching workspaces" },
  "ws.emptyBodyAdmin": {
    zh: "点击「新建工作空间」隔离命名空间、成员角色与算力配额。",
    en: "Create a workspace to isolate namespaces, quotas, and workloads.",
  },
  "ws.emptyBodyUser": {
    zh: "当前账号尚未分配工作空间，请联系租户管理员将您加入工作空间。",
    en: "No workspaces are assigned to your account yet. Contact your Tenant Admin.",
  },
  "ws.switchedToast": { zh: "已切换工作空间：{name}", en: "Workspace scope: {name}" },
  "ws.allSwitchedToast": { zh: "已切换至全部工作空间", en: "Switched scope to all workspaces" },
  "ws.filteredByTenant": { zh: "已按租户筛选：{tenant}", en: "Filtered by tenant: {tenant}" },
  "ws.clearTenantFilter": { zh: "查看全部租户", en: "Show all tenants" },

  // Cluster / Resource Manager
  "cluster.newResource": { zh: "新建 {kind}", en: "New {kind}" },
  "cluster.searchPlaceholder": { zh: "搜索 {label}…", en: "Search {label}…" },
  "cluster.infoTip": { zh: "集群详情与能力", en: "Cluster facts & capabilities" },
  "cluster.allWsTag": { zh: "全部工作空间", en: "all workspaces" },
  "cluster.wsRequiredTitle": { zh: "请选择工作空间", en: "Select a workspace" },
  "cluster.wsRequiredBody": {
    zh: "请在顶部栏选择一个工作空间以查看和管理该命名空间下的资源。",
    en: "Choose a workspace in the top bar to view and manage namespaced resources.",
  },
  "cluster.emptyTitle": { zh: "暂无{label}", en: "No {label} yet" },
  "cluster.emptyMatch": { zh: "没有匹配的{label}", en: "No matching {label}" },
  "cluster.emptyScopeHint": {
    zh: "当前工作空间「{ws}」下暂无记录，可点击下方按钮快速创建。",
    en: 'No items in workspace "{ws}" yet. Create one below.',
  },
  "cluster.emptyClusterHint": {
    zh: "当前作用域下暂无记录，可点击下方按钮快速创建。",
    en: "No items in the current scope yet. Create one below.",
  },
  "cluster.statusShowing": {
    zh: "显示 {shown} / {total} 项 {label}",
    en: "Showing {shown} of {total} {label}",
  },
  "cluster.scopeAll": { zh: "全部工作空间", en: "all namespaces" },
  "cluster.scopeCluster": { zh: "集群级资源", en: "cluster-scoped" },
  "cluster.scopeWs": { zh: "工作空间: {ws}", en: "workspace: {ws}" },
  "common.namespace": { zh: "工作空间", en: "Namespace" },
  "common.logs": { zh: "日志", en: "Logs" },
  "common.debug": { zh: "调试", en: "Debug" },

  // Metering
  "metering.title": { zh: "用量计量", en: "Metering" },
  "metering.today": { zh: "今天", en: "Today" },
  "metering.7d": { zh: "近7天", en: "7D" },
  "metering.30d": { zh: "近30天", en: "30D" },
  "metering.mtd": { zh: "本月", en: "MTD" },
  "metering.records": { zh: "原始记录", en: "Usage Records" },
  "metering.noRecordsTitle": { zh: "当前时间窗口内暂无用量记录", en: "No usage records in this window" },
  "metering.noRecordsBody": {
    zh: "该时间范围内未记录到任何物理资源消耗。",
    en: "No metered workload consumption was recorded during this period.",
  },
  "metering.colCluster": { zh: "集群", en: "Cluster" },
  "metering.colRecords": { zh: "记录数", en: "Records" },
  "metering.colUsage": { zh: "物理计量汇总", en: "Metered Usage" },

  // Settings & Platform Capability Matrix (aligned with Volcengine MLP Global Config)
  "settings.title": { zh: "全局配置", en: "Global Config" },
  "settings.subtitle": {
    zh: "身份凭证、外观主题、语言偏好、SSH 公钥与平台能力边界",
    en: "Credentials, appearance, language, SSH public keys, and platform capability matrix",
  },
  "settings.globalBanner": {
    zh: "完整体验机器学习平台依赖网关身份凭证与集群配置，请按需完成登录、SSH 公钥与外观偏好设置。",
    en: "Full console workflows rely on gateway credentials and cluster configuration. Manage sign-in, SSH keys, and preferences below.",
  },
  "settings.prefsCard": { zh: "外观与语言", en: "Appearance & Language" },
  "settings.themeHelp": {
    zh: "跟随系统会自动响应操作系统的浅色/深色主题变化。",
    en: "System mode automatically tracks your OS light/dark appearance.",
  },
  "settings.langHelp": {
    zh: "自动模式会根据浏览器本地语言（当前检测为 {detected}）自动选择中英文。",
    en: "Auto mode detects your browser locale (currently {detected}).",
  },
  "settings.roleCard": { zh: "当前权限与作用域", en: "Access Role & Scope" },
  "settings.roleLabel": { zh: "当前角色", en: "Role" },
  "settings.tenantScope": { zh: "租户权限", en: "Tenant scope" },
  "settings.wsScope": { zh: "工作空间权限", en: "Workspace scope" },
  "settings.allScope": { zh: "全局（无限制）", en: "All (unrestricted)" },
  "settings.capCard": { zh: "平台分层与能力边界", en: "Platform Layer & Capability Matrix" },
  "settings.capActive": { zh: "已启用", en: "Active" },
  "settings.capL2Only": { zh: "仅 Layer 2", en: "L2 Fleet Only" },
  "settings.capEdge": { zh: "边缘 STS 直连", en: "Edge STS Direct" },
  "settings.capL3": { zh: "归属 Layer 3", en: "Layer 3 External" },
  "settings.capRow1": { zh: "单集群 CRD 与 Kueue 资源组调度", en: "Single-Cluster CRD & Kueue Resource Groups" },
  "settings.capRow2": { zh: "多租户隔离（L1 直客 / L2 渠道分销）", en: "Multi-Tenancy (L1 Direct / L2 Wholesale & Sub)" },
  "settings.capRow3": { zh: "跨集群联邦路由队列与集群 Tunnel 接入", en: "Fleet Routing Queues & mTLS Tunnel Join" },
  "settings.capRow4": { zh: "容器日志 (:logs) 与离散库存 (/v1/inventory)", en: "Pod Logs (:logs) & Startable Inventory" },
  "settings.capRow5": { zh: "单卡监控大盘与高带宽 SSH/推理数据流", en: "Per-GPU Prometheus Dashboards & High-BW Data Plane" },
  "settings.capRow6": { zh: "定价计费、钱包充值、WebIDE/压测引擎", en: "Pricing/Billing, Wallet, WebIDE & Stress Testing" },
  "settings.signInCard": { zh: "账号登录", en: "Sign in" },
  "settings.signInHelp": {
    zh: "账号登录需 kp-hub 启用 --accounts-file（或 --oidc-issuer 单点登录）。会话令牌会定期过期，API Key 不会自动过期。",
    en: "Sign-in requires kp-hub started with --accounts-file (or --oidc-issuer for SSO). Sessions expire; API keys do not.",
  },
  "settings.apiKeyCard": { zh: "API 密钥", en: "API Key" },
  "settings.apiKeyLabel": { zh: "API Key 令牌", en: "API key" },
  "settings.apiKeyHelp": {
    zh: "仅保存在当前浏览器 localStorage 并以 Authorization: Bearer 发送至本域名；关闭标签页不会退出，需点击「清除」。",
    en: "Stored in localStorage and sent only to this origin as Authorization: Bearer. Closing the tab does not sign out — use Clear.",
  },
  "settings.apiKeyStored": { zh: "密钥已保存至当前浏览器", en: "Key stored for this browser" },
  "settings.apiKeyCleared": { zh: "密钥已清除", en: "Key cleared" },
  "settings.sshCard": { zh: "SSH 公钥", en: "SSH Public Keys" },
  "settings.sshAddLabel": { zh: "添加公钥", en: "Add a key" },
  "settings.sshAddBtn": { zh: "添加", en: "Add" },
  "settings.sshRemoveBtn": { zh: "移除", en: "Remove" },
  "settings.sshEmpty": {
    zh: "暂未配置 SSH 公钥。公钥注入工作空间 authorized_keys 后，可通过 ssh root@<devbox> 免密连接开发机或沙箱。",
    en: "No keys yet. Keys injected into workspace authorized_keys let DevBoxes and sandboxes accept passwordless SSH.",
  },
  "settings.sshFootnote": {
    zh: "当前工作空间：{ws}。公钥仅保存在浏览器本地，如需生效请复制下方片段通过 kpctl apply 更新 Workspace 对象。",
    en: "Workspace: {ws}. Keys are recorded locally in this browser; apply the stanza below to your Workspace with kpctl apply.",
  },
  "settings.cliCard": { zh: "等效 CLI 命令", en: "Equivalent CLI" },
  "settings.gatewayCard": { zh: "集群网关状态", en: "Cluster Gateway" },
  "settings.hubCard": { zh: "联邦 Hub 状态", en: "Hub Status" },
  "settings.gwMode": { zh: "运行模式", en: "Mode" },
  "settings.gwCluster": { zh: "集群标识", en: "Cluster" },
  "settings.gwAgents": { zh: "在线 Agent", en: "Live agents" },
  "settings.gwVersion": { zh: "网关版本", en: "Version" },
  "settings.gwSession": { zh: "认证状态", en: "Session" },
  "settings.gwExpired": { zh: "已过期 / 被拒绝", en: "Expired / rejected" },
  "settings.gwSignInReq": { zh: "需要登录", en: "Sign in required" },
  "settings.gwNotReached": { zh: "尚未连接网关", en: "No gateway reached yet" },
  "settings.gwNotReachedHelp": {
    zh: "请登录账号或保存有效的 API Key 以连接集群网关。",
    en: "Sign in or save an API key to contact the gateway.",
  },

  // Command Palette
  "palette.placeholder": {
    zh: "跳转到任意资源、租户、工作空间或执行命令…",
    en: "Jump to any resource, tenant, workspace, or run a command…",
  },
  "palette.empty": { zh: "未找到匹配「{q}」的命令", en: 'No matching commands for "{q}"' },
  "palette.secNavigate": { zh: "页面导航", en: "Navigate" },
  "palette.secTenant": { zh: "切换租户", en: "Tenant Scope" },
  "palette.secWorkspace": { zh: "切换工作空间", en: "Workspace Scope" },
  "palette.secClusters": { zh: "切换集群", en: "Clusters" },
  "palette.secActions": { zh: "快捷操作", en: "Actions" },
  "palette.secAppearance": { zh: "主题与语言", en: "Appearance & Language" },
  "palette.hintNav": { zh: "选择", en: "navigate" },
  "palette.hintRun": { zh: "执行", en: "run" },
  "palette.hintClose": { zh: "关闭", en: "close" },
  "palette.refreshNow": { zh: "立即刷新集群数据", en: "Refresh cluster data now" },
  "palette.togglePause": { zh: "暂停 / 恢复自动刷新", en: "Pause / Resume auto-refresh" },
} as const;

export type MessageKey = keyof typeof MESSAGES;

const CATEGORY_LABELS: Record<ResourceCategory, { zh: string; en: string }> = {
  compute: { zh: "训练 & 推理", en: "Training & Inference" },
  experiments: { zh: "实验", en: "Experiments" },
  assets: { zh: "资产", en: "Assets" },
  resources: { zh: "资源", en: "Resources" },
  management: { zh: "管理", en: "Management" },
};

const RESOURCE_LABELS: Record<string, { zh: string; en: string }> = {
  tenants: { zh: "租户管理", en: "Tenants" },
  workspaces: { zh: "工作空间", en: "Workspaces" },
  resourcepools: { zh: "资源组", en: "Resource groups" },
  instancetypes: { zh: "实例规格", en: "Instance types" },
  queues: { zh: "队列管理", en: "Queues" },
  sshkeys: { zh: "SSH 密钥", en: "SSH keys" },
  devboxes: { zh: "开发机", en: "DevBoxes" },
  trainjobs: { zh: "自定义任务", en: "Training jobs" },
  trainjobgroups: { zh: "训练任务组", en: "Job groups" },
  inferservices: { zh: "在线服务", en: "Online services" },
  rljobs: { zh: "强化学习", en: "RL jobs" },
  benchmarksuites: { zh: "模型评测", en: "Benchmarks" },
  sandboxpools: { zh: "沙箱池", en: "Sandbox pools" },
  sandboxclaims: { zh: "沙箱申请", en: "Sandbox claims" },
  sandboxes: { zh: "沙箱实例", en: "Sandboxes" },
  clusterimages: { zh: "预置镜像", en: "Preset images" },
  imageregistries: { zh: "仓库源配置", en: "Registries" },
  imagerepositories: { zh: "私有仓库", en: "Repositories" },
  imagebuilds: { zh: "镜像构建", en: "Image builds" },
  sharedvolumes: { zh: "并行文件存储", en: "Shared volumes" },
  clouddisks: { zh: "云盘", en: "Cloud disks" },
  objectmounts: { zh: "对象存储挂载", en: "Object mounts" },
  publicdata: { zh: "公共数据集", en: "Public data" },
  models: { zh: "模型管理", en: "Models" },
  modelversions: { zh: "模型版本", en: "Model versions" },
  datasets: { zh: "数据集", en: "Datasets" },
  datasetversions: { zh: "数据集版本", en: "Dataset versions" },
  sshgateways: { zh: "SSH 网关", en: "SSH gateways" },
  sshroutes: { zh: "SSH 路由", en: "SSH routes" },
  usagerecords: { zh: "用量记录", en: "Usage records" },
};

export function translate(
  locale: Locale,
  key: MessageKey,
  vars?: Record<string, string | number>,
): string {
  const entry = MESSAGES[key];
  let out: string = entry ? entry[locale] : key;
  if (vars) {
    for (const [k, v] of Object.entries(vars)) {
      out = out.replaceAll(`{${k}}`, String(v));
    }
  }
  return out;
}

export function translateCategory(locale: Locale, cat: ResourceCategory, fallback?: string): string {
  return CATEGORY_LABELS[cat]?.[locale] ?? fallback ?? cat;
}

export function translateResource(locale: Locale, id: string, fallback?: string): string {
  return RESOURCE_LABELS[id]?.[locale] ?? fallback ?? id;
}

export function translateRole(locale: Locale, role: UserRole): string {
  return translate(locale, `role.${role}` as MessageKey);
}

export function useI18n() {
  const [langMode, setModeState] = useState<LangMode>(() => {
    const initial = storedLangMode();
    applyDocumentLang(resolveLocale(initial));
    return initial;
  });
  const [systemLocale, setSystemLocale] = useState<Locale>(() => detectSystemLocale());

  useEffect(() => {
    const onLangEvent = (ev: Event) => {
      const next = (ev as CustomEvent<LangMode>).detail ?? storedLangMode();
      setModeState(next);
    };
    const onStorage = (ev: StorageEvent) => {
      if (ev.key === STORAGE_KEY) {
        setModeState(storedLangMode());
      }
    };
    const onBrowserLang = () => {
      setSystemLocale(detectSystemLocale());
    };
    window.addEventListener(EVENT_NAME, onLangEvent);
    window.addEventListener("storage", onStorage);
    window.addEventListener("languagechange", onBrowserLang);
    return () => {
      window.removeEventListener(EVENT_NAME, onLangEvent);
      window.removeEventListener("storage", onStorage);
      window.removeEventListener("languagechange", onBrowserLang);
    };
  }, []);

  const locale: Locale = langMode === "auto" ? systemLocale : langMode;

  useEffect(() => {
    applyDocumentLang(locale);
  }, [locale]);

  const t = (key: MessageKey, vars?: Record<string, string | number>) =>
    translate(locale, key, vars);
  const tCat = (cat: ResourceCategory, fallback?: string) =>
    translateCategory(locale, cat, fallback);
  const tRes = (id: string, fallback?: string) => translateResource(locale, id, fallback);
  const tRole = (role: UserRole) => translateRole(locale, role);

  return {
    langMode,
    locale,
    systemLocale,
    setLangMode,
    t,
    tCat,
    tRes,
    tRole,
  };
}
