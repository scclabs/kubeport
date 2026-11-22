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

  // Top-level Navigation
  "nav.overview": { zh: "集群概览", en: "Fleet Overview" },
  "nav.tenants": { zh: "租户管理", en: "Tenants" },
  "nav.myTenant": { zh: "所属租户", en: "My Tenant" },
  "nav.workspaces": { zh: "工作空间", en: "Workspaces" },
  "nav.resourcepools": { zh: "资源池", en: "Resource Pools" },
  "nav.metering": { zh: "用量计量", en: "Metering" },
  "nav.adminSection": { zh: "管理中心", en: "Administration" },
  "nav.workloads": { zh: "计算与负载", en: "Workloads" },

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

  // Tenants Management View (Super Admin)
  "tenants.title": { zh: "租户管理", en: "Tenants" },
  "tenants.myTitle": { zh: "所属租户", en: "My Tenant" },
  "tenants.subtitle": {
    zh: "共 {n} 个租户 · 管理租户隔离边界、租户管理员、允许资源池与配额上限",
    en: "{n} tenants · manage organizational isolation, delegated admins, allowed pools, and aggregate quotas",
  },
  "tenants.readonlySub": {
    zh: "租户管理员只读视图 · 如需调整配额或资源池白名单请联系超级管理员",
    en: "Read-only view for Tenant Admins · contact a Super Admin to adjust quotas or allowed pools",
  },
  "tenants.search": { zh: "搜索租户名称、管理员或 Cohort…", en: "Search tenants, admins, cohort…" },
  "tenants.newBtn": { zh: "新建租户", en: "New Tenant" },
  "tenants.metricTotal": { zh: "租户总数", en: "Total tenants" },
  "tenants.metricActive": { zh: "活跃租户", en: "Active" },
  "tenants.metricSuspended": { zh: "已挂起", en: "Suspended" },
  "tenants.metricWorkspaces": { zh: "已分配工作空间", en: "Workspaces" },
  "tenants.colAdmins": { zh: "租户管理员", en: "Tenant Admins" },
  "tenants.colPools": { zh: "允许资源池", en: "Allowed Pools" },
  "tenants.colWorkspaces": { zh: "工作空间", en: "Workspaces" },
  "tenants.colGPUs": { zh: "GPU 配额", en: "GPUs" },
  "tenants.colCohort": { zh: "Kueue Cohort", en: "Cohort" },
  "tenants.viewWorkspaces": { zh: "工作空间", en: "Workspaces" },
  "tenants.emptyTitle": { zh: "暂无租户", en: "No tenants yet" },
  "tenants.emptyMatch": { zh: "没有匹配的租户", en: "No matching tenants" },
  "tenants.emptyBody": {
    zh: "点击右上角「新建租户」创建租户隔离边界，并为其指定租户管理员和算力池白名单。",
    en: "Create a Tenant to establish organizational isolation, delegated Tenant Admins, and pool allowlists.",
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
  "tenants.backToWorkloads": { zh: "返回工作负载", en: "Back to workloads" },
  "tenants.suspendedToast": { zh: "已挂起租户 {name}", en: "Suspended tenant {name}" },
  "tenants.resumedToast": { zh: "已恢复租户 {name}", en: "Resumed tenant {name}" },
  "tenants.switchedToast": { zh: "已切换至租户：{name}", en: "Switched tenant scope: {name}" },
  "tenants.allSwitchedToast": { zh: "已切换至全部租户视图", en: "Switched to all tenants" },

  // Workspaces View
  "ws.title": { zh: "工作空间", en: "Workspaces" },
  "ws.subtitle": {
    zh: "共 {n} 个工作空间 · 隔离命名空间、成员权限、配额与算力池",
    en: "{n} workspaces · isolate namespaces, members, quotas, and resource pools",
  },
  "ws.subtitleTenant": {
    zh: "租户 {tenant} 下共 {n} 个工作空间 · 管理成员、配额与资源池",
    en: "{n} workspaces in tenant {tenant} · manage members, quotas, and resource pools",
  },
  "ws.detailSub": {
    zh: "实时对象统计与工作空间策略（成员、配额、算力池、镜像仓库）",
    en: "Live object counts and workspace policy (members, quotas, pools, registry)",
  },
  "ws.detailSubReadonly": {
    zh: "当前工作空间实时对象统计与只读配置摘要",
    en: "Live object counts and read-only policy summary for this workspace",
  },
  "ws.allBtn": { zh: "全部工作空间", en: "All Workspaces" },
  "ws.newBtn": { zh: "新建工作空间", en: "New Workspace" },
  "ws.search": { zh: "搜索工作空间…", en: "Search workspaces…" },
  "ws.colTenant": { zh: "所属租户", en: "Tenant" },
  "ws.colPools": { zh: "资源池", en: "Pools" },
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
    zh: "请在左侧边栏选择一个工作空间以查看和管理该命名空间下的资源。",
    en: "Choose a workspace in the left sidebar to view and manage namespaced resources.",
  },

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

  // Settings
  "settings.title": { zh: "设置", en: "Settings" },
  "settings.subtitle": {
    zh: "身份凭证、外观主题、语言偏好与 SSH 公钥",
    en: "Credentials, appearance, language, and SSH public keys",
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
  "settings.signInCard": { zh: "账号登录", en: "Sign in" },
  "settings.apiKeyCard": { zh: "API 密钥", en: "Credentials" },
  "settings.sshCard": { zh: "SSH 公钥", en: "SSH public keys" },
  "settings.cliCard": { zh: "等效 CLI 命令", en: "Equivalent CLI" },
  "settings.gatewayCard": { zh: "集群网关", en: "Cluster gateway" },
  "settings.hubCard": { zh: "Hub 状态", en: "Hub" },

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
  compute: { zh: "训练与推理", en: "Training & Inference" },
  sandbox: { zh: "沙箱环境", en: "Sandboxes" },
  catalog: { zh: "模型与数据集", en: "Models & Datasets" },
  images: { zh: "镜像与仓库", en: "Images & Registry" },
  storage: { zh: "存储资源", en: "Storage" },
  tenancy: { zh: "集群与多租户", en: "Cluster & Tenancy" },
  ops: { zh: "网关与计量", en: "Gateway & Metering" },
};

const RESOURCE_LABELS: Record<string, { zh: string; en: string }> = {
  tenants: { zh: "租户", en: "Tenants" },
  workspaces: { zh: "工作空间", en: "Workspaces" },
  resourcepools: { zh: "资源池", en: "Resource pools" },
  instancetypes: { zh: "实例规格", en: "Instance types" },
  queues: { zh: "调度队列", en: "Queues" },
  sshkeys: { zh: "SSH 密钥", en: "SSH keys" },
  devboxes: { zh: "开发机 DevBox", en: "DevBoxes" },
  trainjobs: { zh: "训练任务", en: "Train jobs" },
  trainjobgroups: { zh: "训练任务组", en: "Train job groups" },
  inferservices: { zh: "推理服务", en: "Inference" },
  rljobs: { zh: "强化学习任务", en: "RL jobs" },
  benchmarksuites: { zh: "基准评测", en: "Benchmarks" },
  sandboxpools: { zh: "沙箱池", en: "Sandbox pools" },
  sandboxclaims: { zh: "沙箱申请", en: "Sandbox claims" },
  sandboxes: { zh: "沙箱实例", en: "Sandboxes" },
  clusterimages: { zh: "集群镜像", en: "Cluster images" },
  imageregistries: { zh: "镜像仓库源", en: "Registries" },
  imagerepositories: { zh: "镜像仓库", en: "Repositories" },
  imagebuilds: { zh: "镜像构建", en: "Image builds" },
  sharedvolumes: { zh: "共享存储卷", en: "Shared volumes" },
  clouddisks: { zh: "云盘", en: "Cloud disks" },
  objectmounts: { zh: "对象存储挂载", en: "Object mounts" },
  publicdata: { zh: "公共数据", en: "Public data" },
  models: { zh: "模型库", en: "Models" },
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
