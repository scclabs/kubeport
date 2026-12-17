/**
 * Workspace Native Access & Credential Workbench (`#/users`).
 *
 * KubePort does not maintain its own user database, password store, or session
 * issuer, and never exposes Kubernetes ServiceAccount or RBAC write APIs.
 * Starting with `workspace` v0.26+, identity and RBAC are managed natively via
 * pure client-go `kubectl ws platform` (Tier-1) and `kubectl ws access` /
 * `pkg/access` (Tier-2), while `kp-apiserver` verifies bound ServiceAccount
 * JWTs via `TokenReview` + live SA / Workspace state.
 */

import { useEffect, useMemo, useState } from "react";
import {
  CopyIcon,
  KeyRoundIcon,
  ShieldCheckIcon,
  TerminalIcon,
} from "lucide-react";
import { authMethods } from "../api";
import { navigate } from "../router";
import { useAsync } from "../useAsync";
import { useI18n } from "../i18n";
import { copyText } from "../toast";
import type { ViewProps } from "../viewprops";
import { Notice, PageHeader, Pill } from "../ui";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { NativeSelect } from "@/components/ui/native-select";
import { Page, PageBody } from "@/components/console/page";

export type AccessRole = "admin" | "runner" | "edit" | "view";
type SubjectKind = "ServiceAccount" | "User" | "Group";

function accessRoleLabel(zh: boolean, role: AccessRole): string {
  switch (role) {
    case "admin":
      return zh ? "空间管理员 (admin)" : "Workspace Admin (admin)";
    case "edit":
      return zh ? "编辑成员 (edit)" : "Editor (edit)";
    case "view":
      return zh ? "只读成员 (view)" : "Viewer (view)";
    default:
      return zh ? "研发成员 (runner)" : "Runner (runner)";
  }
}

export function UsersView({ fleet, workspace }: ViewProps) {
  const { locale, t, tRole } = useI18n();
  const zh = locale === "zh";

  const authCfg = useAsync(() => authMethods(), []);

  const namespaceOptions = useMemo(() => {
    const set = new Set<string>();
    for (const ws of fleet.workspaces) {
      if (ws) set.add(ws);
    }
    return [...set].sort((a, b) => a.localeCompare(b));
  }, [fleet.workspaces]);

  const [targetWs, setTargetWs] = useState<string>(() => workspace || "");
  const [subject, setSubject] = useState<string>("alice");
  const [role, setRole] = useState<AccessRole>("runner");
  const [kind, setKind] = useState<SubjectKind>("ServiceAccount");
  const [duration, setDuration] = useState<string>("720h");
  const [platformAdmin, setPlatformAdmin] = useState<string>("platform-ops");

  useEffect(() => {
    if (workspace && !targetWs) {
      setTargetWs(workspace);
    } else if (!targetWs && namespaceOptions.length > 0) {
      setTargetWs(namespaceOptions[0]);
    }
  }, [workspace, targetWs, namespaceOptions]);

  const accountsNs = authCfg.data?.workspace?.accountsNamespace || "workspace-accounts";
  const managersNs = authCfg.data?.workspace?.managersNamespace || "workspace-managers";

  if (!fleet.capabilities.canManageUsers) {
    return (
      <Page>
        <PageHeader title={t("nav.users")} />
        <PageBody>
          <Notice
            kind="warning"
            message={t("users.noPermissionTitle")}
            hint={t("users.noPermissionBody", { role: tRole(fleet.capabilities.role) })}
          />
          <div className="mt-3">
            <Button variant="outline" onClick={() => navigate({ view: "overview" })}>
              {t("shell.backOverview")}
            </Button>
          </div>
        </PageBody>
      </Page>
    );
  }

  const wsName = targetWs.trim() || "<workspace>";
  const subName = subject.trim() || "<subject>";
  const adminName = platformAdmin.trim() || "platform-ops";
  const dur = duration.trim() || "720h";

  const kindFlag = kind === "ServiceAccount" ? "" : ` --kind ${kind}`;
  const issueFlags =
    kind === "ServiceAccount" ? ` --issue --duration ${dur} -o ${subName}.kubeconfig` : "";

  const tier2Commands: Array<{ label: string; cmd: string }> = [
    {
      label: zh ? "授予权限并签发 Kubeconfig" : "Grant access & issue kubeconfig",
      cmd: `kubectl ws access create ${subName} -w ${wsName} --role ${role}${kindFlag}${issueFlags}`,
    },
    ...(kind === "ServiceAccount"
      ? [
          {
            label: zh ? "续签 Kubeconfig（短效 TokenRequest）" : "Re-issue kubeconfig (short-lived TokenRequest)",
            cmd: `kubectl ws access kubeconfig ${subName} -w ${wsName} --duration 24h -o ${subName}.kubeconfig`,
          },
        ]
      : []),
    {
      label: zh ? "查看空间成员列表" : "List workspace members",
      cmd: `kubectl ws access list -w ${wsName}`,
    },
    {
      label: zh ? "调整成员角色" : "Change member role",
      cmd: `kubectl ws access set-role ${subName} -w ${wsName} --role ${role}${kindFlag}`,
    },
    {
      label: zh ? "冻结 / 恢复 / 吊销令牌" : "Suspend / resume / revoke tokens",
      cmd: [
        `kubectl ws access suspend ${subName} -w ${wsName}${kindFlag}`,
        `kubectl ws access resume ${subName} -w ${wsName}${kindFlag}`,
        ...(kind === "ServiceAccount"
          ? [`kubectl ws access revoke ${subName} -w ${wsName}`]
          : []),
      ].join("\n"),
    },
    {
      label: zh ? "移除成员授权" : "Delete member access",
      cmd: `kubectl ws access delete ${subName} -w ${wsName}${kindFlag}`,
    },
  ];

  const tier1Cmd = [
    `kubectl ws platform create ${adminName} --issue --duration ${dur} -o ${adminName}.kubeconfig`,
    `kubectl ws platform kubeconfig ${adminName} --duration 24h -o ${adminName}.kubeconfig`,
    `kubectl ws platform list`,
    `kubectl ws platform revoke ${adminName}`,
  ].join("\n");

  return (
    <Page>
      <PageHeader
        title={t("nav.users")}
        badges={
          <>
            <Pill label="kubectl ws · Native K8s SA & RBAC" tone="ready" />
            <Badge variant="secondary">
              {zh
                ? `${namespaceOptions.length} 个工作空间`
                : `${namespaceOptions.length} workspaces`}
            </Badge>
          </>
        }
      />

      <PageBody>
        <Card className="mb-4 rounded-xl border-border/80 bg-card p-4">
          <div className="flex flex-col gap-1.5">
            <div className="flex items-center gap-2 text-[13px] font-medium">
              <ShieldCheckIcon className="h-4 w-4 text-primary" aria-hidden="true" />
              <span>
                {zh
                  ? `Tier-1 平台管理员（${managersNs}）与 Tier-2 空间成员（${accountsNs}）`
                  : `Tier-1 Platform Admins (${managersNs}) & Tier-2 Tenant Accounts (${accountsNs})`}
              </span>
            </div>
            <p className="m-0 text-xs leading-relaxed text-muted-foreground">
              {zh
                ? "workspace v0.26+ 采用纯原生零 CRD 身份与授权方案（直接管理 Kubernetes ServiceAccount、RoleBinding 与 TokenRequest）。为恪守最小权限安全边界，kp-apiserver 永不申请 secrets / RBAC 写权限，只通过 TokenReview 与实时 SA/Workspace 状态验签；请使用下方生成的 kubectl ws 命令完成授权与吊销，导出的 kubeconfig 可直接粘贴或上传登录本控制台。"
                : "workspace v0.26+ uses a zero-CRD native Kubernetes identity model (ServiceAccount, RoleBinding, and TokenRequest). To preserve least-privilege boundaries, kp-apiserver holds zero secrets/RBAC write permissions and verifies bound SA JWTs via TokenReview + live SA/Workspace state. Use the generated kubectl ws commands below to manage access; exported kubeconfigs sign in directly to this console."}
            </p>
          </div>
        </Card>

        <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
          <Card className="rounded-xl border-border/80 bg-card p-4">
            <div className="mb-3 flex items-center justify-between gap-2">
              <div className="flex items-center gap-2 text-[13px] font-semibold">
                <TerminalIcon className="h-4 w-4 text-primary" aria-hidden="true" />
                <span>
                  {zh ? "Tier-2 空间成员命令生成（kubectl ws access）" : "Tier-2 Tenant Access (kubectl ws access)"}
                </span>
              </div>
              <Badge variant="outline" className="font-mono text-[11px]">
                {accountsNs}
              </Badge>
            </div>

            <div className="mb-4 grid grid-cols-1 gap-3 sm:grid-cols-2">
              <div className="flex flex-col gap-1.5">
                <Label htmlFor="users-ws">{zh ? "目标工作空间" : "Target workspace"}</Label>
                {namespaceOptions.length > 0 ? (
                  <NativeSelect
                    id="users-ws"
                    value={targetWs}
                    onChange={(ev) => setTargetWs(ev.target.value)}
                  >
                    {namespaceOptions.map((ns) => (
                      <option key={ns} value={ns}>
                        {ns}
                      </option>
                    ))}
                  </NativeSelect>
                ) : (
                  <Input
                    id="users-ws"
                    value={targetWs}
                    onChange={(ev) => setTargetWs(ev.target.value)}
                    placeholder="team-a"
                  />
                )}
              </div>

              <div className="flex flex-col gap-1.5">
                <Label htmlFor="users-subject">{zh ? "成员标识" : "Subject"}</Label>
                <Input
                  id="users-subject"
                  value={subject}
                  onChange={(ev) => setSubject(ev.target.value)}
                  placeholder="alice"
                />
              </div>

              <div className="flex flex-col gap-1.5">
                <Label htmlFor="users-role">{zh ? "角色" : "Role"}</Label>
                <NativeSelect
                  id="users-role"
                  value={role}
                  onChange={(ev) => setRole(ev.target.value as AccessRole)}
                >
                  <option value="runner">{accessRoleLabel(zh, "runner")}</option>
                  <option value="admin">{accessRoleLabel(zh, "admin")}</option>
                  <option value="edit">{accessRoleLabel(zh, "edit")}</option>
                  <option value="view">{accessRoleLabel(zh, "view")}</option>
                </NativeSelect>
              </div>

              <div className="flex flex-col gap-1.5">
                <Label htmlFor="users-kind">{zh ? "主体类型" : "Subject kind"}</Label>
                <NativeSelect
                  id="users-kind"
                  value={kind}
                  onChange={(ev) => setKind(ev.target.value as SubjectKind)}
                >
                  <option value="ServiceAccount">ServiceAccount</option>
                  <option value="User">OIDC User</option>
                  <option value="Group">OIDC Group</option>
                </NativeSelect>
              </div>

              {kind === "ServiceAccount" ? (
                <div className="flex flex-col gap-1.5 sm:col-span-2">
                  <Label htmlFor="users-duration">{zh ? "令牌有效期（TokenRequest）" : "Token duration"}</Label>
                  <NativeSelect
                    id="users-duration"
                    value={duration}
                    onChange={(ev) => setDuration(ev.target.value)}
                  >
                    <option value="24h">24h</option>
                    <option value="168h">168h (7d)</option>
                    <option value="720h">720h (30d)</option>
                  </NativeSelect>
                </div>
              ) : null}
            </div>

            <div className="flex flex-col gap-2.5">
              {tier2Commands.map((item) => (
                <div
                  key={item.label}
                  className="rounded-lg border border-border/70 bg-muted/35 p-2.5"
                >
                  <div className="mb-1.5 flex items-center justify-between gap-2">
                    <span className="text-[11px] font-medium text-muted-foreground">
                      {item.label}
                    </span>
                    <Button
                      variant="ghost"
                      size="sm"
                      className="h-6 px-2 text-[11px]"
                      onClick={() =>
                        void copyText(
                          item.cmd,
                          zh ? `已复制：${item.label}` : `Copied: ${item.label}`,
                        )
                      }
                    >
                      <CopyIcon className="h-3 w-3" aria-hidden="true" />
                      <span>{t("common.copy")}</span>
                    </Button>
                  </div>
                  <pre className="m-0 overflow-x-auto whitespace-pre-wrap break-all font-mono text-[11px] leading-relaxed text-foreground">
                    {item.cmd}
                  </pre>
                </div>
              ))}
            </div>
          </Card>

          <Card className="rounded-xl border-border/80 bg-card p-4">
            <div className="mb-3 flex items-center justify-between gap-2">
              <div className="flex items-center gap-2 text-[13px] font-semibold">
                <KeyRoundIcon className="h-4 w-4 text-primary" aria-hidden="true" />
                <span>
                  {zh ? "Tier-1 平台管理员（kubectl ws platform）" : "Tier-1 Platform Admins (kubectl ws platform)"}
                </span>
              </div>
              <Badge variant="outline" className="font-mono text-[11px]">
                {managersNs}
              </Badge>
            </div>

            <div className="mb-4 flex flex-col gap-1.5">
              <Label htmlFor="users-platform-admin">{zh ? "平台管理员标识" : "Platform admin name"}</Label>
              <Input
                id="users-platform-admin"
                value={platformAdmin}
                onChange={(ev) => setPlatformAdmin(ev.target.value)}
                placeholder="platform-ops"
              />
            </div>

            <div className="rounded-lg border border-border/70 bg-muted/35 p-2.5">
              <div className="mb-1.5 flex items-center justify-between gap-2">
                <span className="text-[11px] font-medium text-muted-foreground">
                  {zh ? "签发、列出与吊销 Tier-1 凭据" : "Issue, list, and revoke Tier-1 credentials"}
                </span>
                <Button
                  variant="ghost"
                  size="sm"
                  className="h-6 px-2 text-[11px]"
                  onClick={() =>
                    void copyText(
                      tier1Cmd,
                      zh ? "已复制 Tier-1 平台管理员命令" : "Copied Tier-1 platform admin commands",
                    )
                  }
                >
                  <CopyIcon className="h-3 w-3" aria-hidden="true" />
                  <span>{t("common.copy")}</span>
                </Button>
              </div>
              <pre className="m-0 overflow-x-auto whitespace-pre-wrap break-all font-mono text-[11px] leading-relaxed text-foreground">
                {tier1Cmd}
              </pre>
            </div>

            <div className="mt-4 rounded-lg border border-border/60 bg-background/50 p-3 text-xs leading-relaxed text-muted-foreground">
              <div className="mb-1 font-medium text-foreground">
                {zh ? "网关角色映射规则" : "Gateway role mapping"}
              </div>
              <ul className="m-0 list-disc space-y-1 pl-4">
                <li>
                  <code className="font-mono">{managersNs}</code> → <code className="font-mono">cluster-admin</code>
                </li>
                <li>
                  <code className="font-mono">role: admin</code> → <code className="font-mono">workspace-admin</code>
                </li>
                <li>
                  <code className="font-mono">role: runner | edit</code> → <code className="font-mono">workspace-member</code>
                </li>
                <li>
                  <code className="font-mono">role: view</code> → <code className="font-mono">workspace-viewer</code>
                </li>
              </ul>
            </div>
          </Card>
        </div>
      </PageBody>
    </Page>
  );
}
