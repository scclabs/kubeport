import { useMemo } from "react";
import { navigate } from "./router";
import type { Fleet } from "./viewprops";
import { CATEGORIES, RESOURCES } from "./resources/definitions";
import { NavBadge, resourceVisual } from "./icons";
import { setThemeMode, type ThemeMode } from "./theme";
import {
  isClusterFeatureEnabled,
  isResourceEnabledByCluster,
  isSidebarResourceVisible,
} from "./rbac";
import { useSavedAccounts, type SavedAccount } from "./accounts";
import { setLangMode, useI18n, type LangMode } from "./i18n";
import { notify } from "./toast";
import {
  Dialog,
  DialogBackdrop,
  DialogContent,
  DialogTitle,
} from "@/components/ui/dialog";
import {
  Command,
  CommandEmpty,
  CommandGroup,
  CommandGroupLabel,
  CommandInput,
  CommandItem,
  CommandList,
} from "@/components/ui/command";
import { Kbd } from "@/components/ui/kbd";

interface CommandEntry {
  id: string;
  section: string;
  title: string;
  subtitle?: string;
  keywords: string[];
  visualId: string;
  run: () => void;
}

export function CommandPalette({
  open,
  onClose,
  fleet,
  workspace,
  setWorkspace,
  onSwitchAccount,
  onAddAccount,
}: {
  open: boolean;
  onClose: () => void;
  fleet: Fleet;
  workspace: string;
  setWorkspace: (ws: string) => void;
  onSwitchAccount?: (account: SavedAccount) => void;
  onAddAccount?: () => void;
}) {
  const { t, tCat, tRes, tRole, locale } = useI18n();
  const savedAccounts = useSavedAccounts();

  const commands = useMemo<CommandEntry[]>(() => {
    const out: CommandEntry[] = [];
    const caps = fleet.capabilities;
    const scopedWs = workspace || undefined;

    out.push({
      id: "nav:overview",
      section: t("palette.secNavigate"),
      title: t("nav.overviewL1"),
      subtitle:
        locale === "zh"
          ? "集群概览 · 资源组容量与工作负载快照"
          : "Cluster resource groups & workload snapshot",
      keywords: ["home", "dashboard", "cluster", "overview", "概览", "控制台", "集群", "首页"],
      visualId: "overview",
      run: () => navigate({ view: "overview", workspace: scopedWs }),
    });
    const clusterCaps = fleet.clusterCapabilities;
    if (caps.isPlatformAdmin && isResourceEnabledByCluster("workspaces", clusterCaps)) {
      out.push({
        id: "nav:workspaces",
        section: t("palette.secNavigate"),
        title: t("nav.workspaces"),
        subtitle:
          locale === "zh"
            ? `${fleet.workspaces.length} 个工作空间`
            : `${fleet.workspaces.length} workspaces in scope`,
        keywords: ["namespaces", "tenancy", "quota", "workspaces", "工作空间", "命名空间"],
        visualId: "workspaces",
        run: () => navigate({ view: "resource", tab: "workspaces", workspace: scopedWs }),
      });
    }
    if (caps.isPlatformAdmin && isResourceEnabledByCluster("resourcepools", clusterCaps)) {
      out.push({
        id: "res:resourcepools",
        section: t("palette.secNavigate"),
        title: t("nav.resourcepools"),
        subtitle:
          locale === "zh"
            ? "ResourcePool · GPU 与计算节点资源组"
            : "ResourcePool · GPU and compute node resource groups",
        keywords: ["resourcepools", "pools", "gpu", "nodes", "资源池", "资源组", "算力池"],
        visualId: "resourcepools",
        run: () =>
          navigate({
            view: "resource",
            tab: "resourcepools",
            workspace: scopedWs,
          }),
      });
    }
    if (caps.isPlatformAdmin && isResourceEnabledByCluster("instancetypes", clusterCaps)) {
      out.push({
        id: "res:instancetypes",
        section: t("palette.secNavigate"),
        title: tRes("instancetypes", "Instance types"),
        subtitle:
          locale === "zh"
            ? "InstanceType · 计算与 GPU 实例规格"
            : "InstanceType · compute and GPU hardware profiles",
        keywords: ["instancetypes", "flavors", "gpu", "specs", "实例规格", "规格"],
        visualId: "instancetypes",
        run: () =>
          navigate({
            view: "resource",
            tab: "instancetypes",
            workspace: scopedWs,
          }),
      });
    }
    if (isClusterFeatureEnabled("usage", clusterCaps)) {
      out.push({
        id: "nav:metering",
        section: t("palette.secNavigate"),
        title: t("nav.metering"),
        subtitle:
          locale === "zh"
            ? "按规格统计资源使用量与估算费用"
            : "Per-spec resource usage statistics & estimated cost",
        keywords: ["usage", "metrics", "gpu", "consumption", "metering", "cost", "用量", "统计", "计量", "费用"],
        visualId: "metering",
        run: () => navigate({ view: "metering", workspace: scopedWs }),
      });
    }
    if (caps.canManageUsers && isClusterFeatureEnabled("workspaces", clusterCaps)) {
      out.push({
        id: "nav:users",
        section: t("palette.secNavigate"),
        title: t("nav.users"),
        subtitle:
          locale === "zh"
            ? "工作空间成员与原生接入凭证工作台 (kubectl ws)"
            : "Workspace access & native credential workbench (kubectl ws)",
        keywords: ["users", "members", "access", "rbac", "kubectl ws", "成员", "用户", "授权"],
        visualId: "users",
        run: () => navigate({ view: "users" }),
      });
    }
    out.push({
      id: "nav:docs",
      section: t("palette.secNavigate"),
      title: t("nav.apiDocs"),
      subtitle:
        locale === "zh"
          ? "OpenAPI 3.1 接口文档、CRD Schema 与在线调试"
          : "OpenAPI 3.1 reference, CRD schemas & interactive request runner",
      keywords: ["openapi", "api", "docs", "swagger", "schema", "curl", "接口", "文档", "调试"],
      visualId: "docs",
      run: () => navigate({ view: "docs", workspace: scopedWs }),
    });
    out.push({
      id: "nav:settings",
      section: t("palette.secNavigate"),
      title: t("settings.title"),
      subtitle: t("settings.subtitle"),
      keywords: ["auth", "login", "token", "key", "ssh", "theme", "language", "settings", "设置", "登录", "语言", "主题"],
      visualId: "settings",
      run: () => navigate({ view: "settings" }),
    });

    for (const r of RESOURCES) {
      if (!isSidebarResourceVisible(r, caps)) continue;
      if (!isResourceEnabledByCluster(r.id, clusterCaps)) continue;
      const cat = CATEGORIES.find((c) => c.id === r.category);
      const catTitle = cat ? tCat(cat.id, cat.label) : "Resources";
      const resTitle = tRes(r.id, r.label);
      out.push({
        id: `res:${r.id}`,
        section: catTitle,
        title: resTitle,
        subtitle: `${r.kind} · ${r.description}`,
        keywords: [r.id, r.kind, r.singular, r.label, resTitle, cat?.label ?? "", catTitle].filter(Boolean),
        visualId: r.id,
        run: () =>
          navigate({
            view: "resource",
            tab: r.id,
            workspace: scopedWs,
          }),
      });
    }

    if (fleet.workspaces.length > 0) {
      if (caps.canViewAllScopes && workspace) {
        out.push({
          id: "ws:all",
          section: t("palette.secWorkspace"),
          title: t("shell.allWorkspaces", { n: fleet.workspaces.length }),
          subtitle:
            locale === "zh"
              ? "显示全部工作空间的资源"
              : "Show namespaced resources across all workspaces",
          keywords: ["clear", "workspace", "filter", "all", "namespaces", "全部工作空间"],
          visualId: "workspaces",
          run: () => {
            setWorkspace("");
            notify(t("ws.allSwitchedToast"), "info");
          },
        });
      }
      for (const ws of fleet.workspaces) {
        if (ws === workspace) continue;
        out.push({
          id: `ws:${ws}`,
          section: t("palette.secWorkspace"),
          title: locale === "zh" ? `切换工作空间：${ws}` : `Switch workspace: ${ws}`,
          subtitle:
            locale === "zh"
              ? "将命名空间级资源过滤到此工作空间"
              : "Filter namespaced resources to this workspace",
          keywords: ["workspace", "namespace", ws, "工作空间"],
          visualId: "workspaces",
          run: () => {
            setWorkspace(ws);
            notify(t("ws.switchedToast", { name: ws }), "info");
          },
        });
      }
    }

    const currentPrincipal = (fleet.whoami?.user || fleet.whoami?.principal || "").toLowerCase();
    if (onSwitchAccount) {
      for (const acc of savedAccounts) {
        if (acc.principal.toLowerCase() === currentPrincipal) continue;
        out.push({
          id: `acct:${acc.id}`,
          section: t("palette.secAccounts"),
          title:
            locale === "zh"
              ? `切换账号：${acc.principal}`
              : `Switch account: ${acc.principal}`,
          subtitle:
            acc.role
              ? tRole(acc.role)
              : acc.kind === "apikey"
                ? "API Key"
                : acc.kind === "workspace"
                  ? "Workspace Token"
                  : "OIDC",
          keywords: ["account", "user", "switch", "role", "login", "账号", "切换", "登录", acc.principal],
          visualId: "users",
          run: () => onSwitchAccount(acc),
        });
      }
    }
    if (onAddAccount) {
      out.push({
        id: "acct:add",
        section: t("palette.secAccounts"),
        title: t("auth.addAccount"),
        subtitle: t("auth.addAccountSub"),
        keywords: ["account", "login", "switch", "user", "add", "账号", "切换", "登录"],
        visualId: "users",
        run: () => onAddAccount(),
      });
    }

    out.push({
      id: "act:refresh",
      section: t("palette.secActions"),
      title: t("palette.refreshNow"),
      subtitle:
        locale === "zh"
          ? "重新拉取集群、工作空间与实时遥测"
          : "Reload cluster, workspaces, and live telemetry",
      keywords: ["reload", "sync", "poll", "refresh", "刷新"],
      visualId: "resourcepools",
      run: () => {
        fleet.reload();
        notify(t("palette.refreshNow"), "info");
      },
    });
    out.push({
      id: "act:pause",
      section: t("palette.secActions"),
      title: fleet.telemetry.paused ? t("shell.resumeRefresh") : t("shell.pauseRefresh"),
      subtitle:
        locale === "zh"
          ? "切换 30 秒后台自动轮询"
          : "Toggle 30s background telemetry polling",
      keywords: ["polling", "live", "pause", "resume", "暂停", "恢复", "自动刷新"],
      visualId: "metering",
      run: () => {
        fleet.telemetry.togglePause();
        notify(
          fleet.telemetry.paused ? t("shell.resumeRefresh") : t("shell.pauseRefresh"),
          "info",
        );
      },
    });

    const themes: Array<{ mode: ThemeMode; label: string }> = [
      { mode: "system", label: `${t("theme.label")}: ${t("theme.system")}` },
      { mode: "light", label: `${t("theme.label")}: ${t("theme.light")}` },
      { mode: "dark", label: `${t("theme.label")}: ${t("theme.dark")}` },
    ];
    for (const item of themes) {
      out.push({
        id: `theme:${item.mode}`,
        section: t("palette.secAppearance"),
        title: item.label,
        subtitle: t("settings.themeHelp"),
        keywords: ["theme", "appearance", "color", item.mode, "dark", "light", "system", "主题", "深色", "浅色"],
        visualId: "settings",
        run: () => {
          setThemeMode(item.mode);
          notify(
            t("theme.toast", {
              mode:
                item.mode === "system"
                  ? t("theme.system")
                  : item.mode === "dark"
                    ? t("theme.dark")
                    : t("theme.light"),
            }),
            "info",
          );
        },
      });
    }

    const langs: Array<{ mode: LangMode; label: string }> = [
      { mode: "auto", label: `${t("lang.label")}: ${t("lang.autoLong")}` },
      { mode: "zh", label: `${t("lang.label")}: 简体中文` },
      { mode: "en", label: `${t("lang.label")}: English` },
    ];
    for (const item of langs) {
      out.push({
        id: `lang:${item.mode}`,
        section: t("palette.secAppearance"),
        title: item.label,
        subtitle:
          locale === "zh"
            ? "切换控制台界面语言（支持自动跟随本地语言）"
            : "Switch console display language (supports browser auto-detect)",
        keywords: ["language", "locale", "i18n", item.mode, "chinese", "english", "中文", "英文", "语言"],
        visualId: "settings",
        run: () => {
          setLangMode(item.mode);
          notify(
            t("lang.toast", {
              mode:
                item.mode === "auto"
                  ? t("lang.autoLong")
                  : item.mode === "zh"
                    ? t("lang.zh")
                    : t("lang.en"),
            }),
            "info",
          );
        },
      });
    }

    return out;
  }, [fleet, workspace, setWorkspace, locale, savedAccounts, onSwitchAccount, onAddAccount, t, tCat, tRes, tRole]);

  const byId = useMemo(() => new Map(commands.map((c) => [c.id, c])), [commands]);

  const grouped = useMemo(() => {
    const map = new Map<string, CommandEntry[]>();
    for (const cmd of commands) {
      const list = map.get(cmd.section) ?? [];
      list.push(cmd);
      map.set(cmd.section, list);
    }
    return [...map.entries()];
  }, [commands]);

  return (
    <Dialog open={open} onOpenChange={(next) => (!next ? onClose() : undefined)}>
      <DialogBackdrop />
      <DialogContent
        showClose={false}
        className="w-[min(580px,calc(100vw-2rem))] overflow-hidden p-0 gap-0"
      >
        <DialogTitle className="a11y-only">{t("shell.quickJumpTitle")}</DialogTitle>
        <Command
          onAction={(value) => {
            const cmd = byId.get(value);
            if (cmd) {
              onClose();
              cmd.run();
            }
          }}
        >
          <CommandInput
            aria-label={t("shell.quickJumpTitle")}
            placeholder={t("palette.placeholder")}
            autoFocus
          />
          <CommandEmpty>
            {(state) => t("palette.empty", { q: state.query })}
          </CommandEmpty>
          <CommandList>
            {grouped.map(([section, items]) => (
              <CommandGroup key={section}>
                <CommandGroupLabel>{section}</CommandGroupLabel>
                {items.map((item) => {
                  const { color, glyph } = resourceVisual(item.visualId);
                  return (
                    <CommandItem
                      key={item.id}
                      value={item.id}
                      label={item.title}
                      keywords={item.keywords}
                    >
                      <NavBadge color={color}>{glyph}</NavBadge>
                      <span className="flex min-w-0 flex-1 flex-col">
                        <span className="truncate text-[13px] font-medium">{item.title}</span>
                        {item.subtitle ? (
                          <span className="truncate text-[11.5px] text-muted-foreground">
                            {item.subtitle}
                          </span>
                        ) : null}
                      </span>
                    </CommandItem>
                  );
                })}
              </CommandGroup>
            ))}
          </CommandList>
          <div className="flex items-center gap-3.5 border-t border-border bg-muted/40 px-3.5 py-2 text-[11px] text-muted-foreground">
            <span className="inline-flex items-center gap-1">
              <Kbd>↑</Kbd>
              <Kbd>↓</Kbd>
              <span>{t("palette.hintNav")}</span>
            </span>
            <span className="inline-flex items-center gap-1">
              <Kbd>↵</Kbd>
              <span>{t("palette.hintRun")}</span>
            </span>
            <span className="inline-flex items-center gap-1">
              <Kbd>ESC</Kbd>
              <span>{t("palette.hintClose")}</span>
            </span>
          </div>
        </Command>
      </DialogContent>
    </Dialog>
  );
}
