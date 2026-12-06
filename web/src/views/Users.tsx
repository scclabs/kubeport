/**
 * Declarative Workspace Access & User Management (`#/users`).
 *
 * KubePort does not maintain its own user database, password store, or session
 * issuer. Instead, identity and RBAC come directly from the `workspace`
 * subproject's two-tier Kubernetes ServiceAccount model:
 *
 *   - Tier-1 (`workspace-managers`): cluster-wide platform administrators
 *     provisioned via `kubectl ws platform`.
 *   - Tier-2 (`workspace-accounts`): namespace-scoped tenant accounts
 *     reconciled declaratively from `NamespaceAccess` CRDs (`admin`, `runner`,
 *     `view`), with instant suspension (`suspended: true`) and token revocation
 *     via ServiceAccount UID rotation (`revokeNonce`).
 */

import { useEffect, useMemo, useState } from "react";
import {
  BanIcon,
  CheckCircle2Icon,
  CopyIcon,
  KeyRoundIcon,
  PlusIcon,
  RefreshCwIcon,
  ShieldCheckIcon,
  Trash2Icon,
  UserPlusIcon,
} from "lucide-react";
import {
  authMethods,
  createKind,
  deleteKind,
  describe,
  listFull,
  patchKindMerge,
} from "../api";
import { navigate } from "../router";
import { useAsync } from "../useAsync";
import { useMutation } from "../useMutation";
import { useI18n } from "../i18n";
import { copyText, notify } from "../toast";
import type { ViewProps } from "../viewprops";
import { Empty, Notice, PageHeader, Pill } from "../ui";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { NativeSelect } from "@/components/ui/native-select";
import { Page, PageBody, PageToolbar } from "@/components/console/page";
import {
  DataTable,
  Table,
  TableBody,
  TableCell,
  TableEmpty,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/console/table";

export type AccessRole = "admin" | "runner" | "view";

interface NamespaceAccessSubject {
  name: string;
  role?: AccessRole;
  suspended?: boolean;
  revokeNonce?: number;
}

interface NamespaceAccessAccountStatus {
  name: string;
  role: string;
  serviceAccount: string;
  state: string;
  observedRevokeNonce?: number;
}

interface K8sCondition {
  type: string;
  status: string;
  reason?: string;
  message?: string;
}

interface ParsedNamespaceAccess {
  name: string;
  delegateIssuance: boolean;
  subjects: NamespaceAccessSubject[];
  accounts: Map<string, NamespaceAccessAccountStatus>;
  readyCondition?: K8sCondition;
  raw: Record<string, unknown>;
}

const SUBJECT_NAME_RE = /^[a-z0-9]([-a-z0-9._]*[a-z0-9])?$/;
const NS_NAME_RE = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/;

function parseNamespaceAccess(raw: Record<string, unknown>): ParsedNamespaceAccess | null {
  const meta = (raw.metadata ?? {}) as Record<string, unknown>;
  const name = typeof meta.name === "string" ? meta.name.trim() : typeof raw.name === "string" ? raw.name.trim() : "";
  if (!name) return null;

  const spec = (raw.spec ?? {}) as Record<string, unknown>;
  const status = (raw.status ?? {}) as Record<string, unknown>;

  const rawSubjects = Array.isArray(spec.subjects) ? spec.subjects : [];
  const subjects: NamespaceAccessSubject[] = [];
  for (const item of rawSubjects) {
    if (!item || typeof item !== "object") continue;
    const rec = item as Record<string, unknown>;
    const subName = typeof rec.name === "string" ? rec.name.trim() : "";
    if (!subName) continue;
    const roleRaw = typeof rec.role === "string" ? rec.role.trim() : "runner";
    const role: AccessRole =
      roleRaw === "admin" || roleRaw === "view" ? roleRaw : "runner";
    subjects.push({
      name: subName,
      role,
      ...(rec.suspended === true ? { suspended: true } : {}),
      ...(typeof rec.revokeNonce === "number" && rec.revokeNonce > 0
        ? { revokeNonce: rec.revokeNonce }
        : {}),
    });
  }

  const accounts = new Map<string, NamespaceAccessAccountStatus>();
  const rawAccounts = Array.isArray(status.accounts) ? status.accounts : [];
  for (const item of rawAccounts) {
    if (!item || typeof item !== "object") continue;
    const rec = item as Record<string, unknown>;
    const accName = typeof rec.name === "string" ? rec.name.trim() : "";
    if (!accName) continue;
    accounts.set(accName, {
      name: accName,
      role: typeof rec.role === "string" ? rec.role : "runner",
      serviceAccount: typeof rec.serviceAccount === "string" ? rec.serviceAccount : `wsn-${name}-${accName}`,
      state: typeof rec.state === "string" ? rec.state : "Pending",
      observedRevokeNonce:
        typeof rec.observedRevokeNonce === "number" ? rec.observedRevokeNonce : undefined,
    });
  }

  let readyCondition: K8sCondition | undefined;
  const rawConds = Array.isArray(status.conditions) ? status.conditions : [];
  for (const item of rawConds) {
    if (!item || typeof item !== "object") continue;
    const rec = item as Record<string, unknown>;
    if (rec.type === "Ready") {
      readyCondition = {
        type: "Ready",
        status: String(rec.status ?? "Unknown"),
        reason: typeof rec.reason === "string" ? rec.reason : undefined,
        message: typeof rec.message === "string" ? rec.message : undefined,
      };
      break;
    }
  }

  return {
    name,
    delegateIssuance: spec.delegateIssuance === true,
    subjects,
    accounts,
    readyCondition,
    raw,
  };
}

function accessRoleLabel(zh: boolean, role: AccessRole): string {
  switch (role) {
    case "admin":
      return zh ? "空间管理员 (admin)" : "Workspace Admin (admin)";
    case "view":
      return zh ? "只读成员 (view)" : "Viewer (view)";
    default:
      return zh ? "研发成员 (runner)" : "Runner (runner)";
  }
}

export function UsersView({ fleet, workspace }: ViewProps) {
  const { locale, t, tRole } = useI18n();
  const zh = locale === "zh";

  const accessList = useAsync(() => listFull("namespaceaccesses"), []);
  const authCfg = useAsync(() => authMethods(), []);

  const parsedItems = useMemo(() => {
    const out: ParsedNamespaceAccess[] = [];
    for (const raw of accessList.data ?? []) {
      const parsed = parseNamespaceAccess(raw);
      if (parsed) out.push(parsed);
    }
    return out.sort((a, b) => a.name.localeCompare(b.name));
  }, [accessList.data]);

  const byNamespace = useMemo(
    () => new Map(parsedItems.map((item) => [item.name, item])),
    [parsedItems],
  );

  const namespaceOptions = useMemo(() => {
    const set = new Set<string>();
    for (const ws of fleet.workspaces) {
      if (ws) set.add(ws);
    }
    for (const item of parsedItems) {
      set.add(item.name);
    }
    return [...set].sort((a, b) => a.localeCompare(b));
  }, [fleet.workspaces, parsedItems]);

  const [selectedNs, setSelectedNs] = useState<string>(() => workspace || "");
  const [customNsMode, setCustomNsMode] = useState(false);
  const [customNsDraft, setCustomNsDraft] = useState("");
  const [newSubjectName, setNewSubjectName] = useState("");
  const [newSubjectRole, setNewSubjectRole] = useState<AccessRole>("runner");
  const [formError, setFormError] = useState("");
  const [confirmRemoveSubject, setConfirmRemoveSubject] = useState<string | null>(null);
  const [confirmDeletePolicy, setConfirmDeletePolicy] = useState(false);

  useEffect(() => {
    if (selectedNs) return;
    if (workspace) {
      setSelectedNs(workspace);
    } else if (namespaceOptions.length > 0) {
      setSelectedNs(namespaceOptions[0]);
    }
  }, [selectedNs, workspace, namespaceOptions]);

  const currentAccess = selectedNs ? byNamespace.get(selectedNs) : undefined;
  const accountsNs = authCfg.data?.workspace?.accountsNamespace || "workspace-accounts";
  const managersNs = authCfg.data?.workspace?.managersNamespace || "workspace-managers";

  const totalSubjects = useMemo(
    () => parsedItems.reduce((acc, item) => acc + item.subjects.length, 0),
    [parsedItems],
  );

  const upsertSubjects = useMutation(
    async (args: {
      ns: string;
      exists: boolean;
      subjects: NamespaceAccessSubject[];
      delegateIssuance: boolean;
    }) => {
      if (!args.exists) {
        return createKind("namespaceaccesses", {
          name: args.ns,
          delegateIssuance: args.delegateIssuance,
          subjects: args.subjects,
        });
      }
      return patchKindMerge("namespaceaccesses", args.ns, {
        spec: {
          delegateIssuance: args.delegateIssuance,
          subjects: args.subjects,
        },
      });
    },
    () => {
      setConfirmRemoveSubject(null);
      accessList.reload();
    },
  );

  const deletePolicy = useMutation(
    async (ns: string) => deleteKind("namespaceaccesses", ns),
    (_res, ns) => {
      notify(
        zh ? `已删除空间 ${ns} 的 NamespaceAccess 策略` : `Deleted NamespaceAccess ${ns}`,
        "success",
      );
      setConfirmDeletePolicy(false);
      accessList.reload();
    },
  );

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

  const handleAddSubject = () => {
    setFormError("");
    const targetNs = (customNsMode ? customNsDraft : selectedNs).trim();
    if (!targetNs || targetNs.length > 63 || !NS_NAME_RE.test(targetNs)) {
      setFormError(
        zh
          ? "请选择或输入合法的目标工作空间（DNS-1123 小写名称）。"
          : "Select or enter a valid target namespace (DNS-1123 label).",
      );
      return;
    }
    const subName = newSubjectName.trim();
    if (!subName || subName.length > 63 || !SUBJECT_NAME_RE.test(subName)) {
      setFormError(
        zh
          ? "成员标识需为 1–63 位小写字母、数字或 . _ -，且以字母或数字开头结尾（例如 alice、ci-bot）。"
          : "Subject name must be 1–63 lowercase alphanumeric or . _ - characters (e.g. alice, ci-bot).",
      );
      return;
    }
    const existing = byNamespace.get(targetNs);
    if (existing?.subjects.some((s) => s.name === subName)) {
      setFormError(
        zh ? `成员 ${subName} 已存在于空间 ${targetNs} 中。` : `Subject ${subName} already exists in ${targetNs}.`,
      );
      return;
    }
    const nextSubjects: NamespaceAccessSubject[] = [
      ...(existing?.subjects ?? []),
      { name: subName, role: newSubjectRole },
    ];
    if (customNsMode) {
      setSelectedNs(targetNs);
      setCustomNsMode(false);
      setCustomNsDraft("");
    }
    setNewSubjectName("");
    upsertSubjects.run(
      zh ? `添加成员 ${subName}` : `add subject ${subName}`,
      {
        ns: targetNs,
        exists: Boolean(existing),
        subjects: nextSubjects,
        delegateIssuance: existing?.delegateIssuance ?? false,
      },
    );
  };

  const updateSubject = (subName: string, updater: (cur: NamespaceAccessSubject) => NamespaceAccessSubject) => {
    if (!currentAccess) return;
    const nextSubjects = currentAccess.subjects.map((item) =>
      item.name === subName ? updater(item) : item,
    );
    upsertSubjects.run(
      zh ? `更新成员 ${subName}` : `update subject ${subName}`,
      {
        ns: currentAccess.name,
        exists: true,
        subjects: nextSubjects,
        delegateIssuance: currentAccess.delegateIssuance,
      },
    );
  };

  const removeSubject = (subName: string) => {
    if (!currentAccess) return;
    const nextSubjects = currentAccess.subjects.filter((item) => item.name !== subName);
    upsertSubjects.run(
      zh ? `移除成员 ${subName}` : `remove subject ${subName}`,
      {
        ns: currentAccess.name,
        exists: true,
        subjects: nextSubjects,
        delegateIssuance: currentAccess.delegateIssuance,
      },
    );
  };

  const toggleDelegateIssuance = () => {
    if (!currentAccess) return;
    upsertSubjects.run(
      zh ? "切换委派签发策略" : "toggle delegated token issuance",
      {
        ns: currentAccess.name,
        exists: true,
        subjects: currentAccess.subjects,
        delegateIssuance: !currentAccess.delegateIssuance,
      },
    );
  };

  const tier1Cmd = `kubectl ws platform grant <admin-user>\nkubectl ws platform kubeconfig <admin-user> > platform-admin.kubeconfig`;

  return (
    <Page>
      <PageHeader
        title={t("nav.users")}
        badges={
          <>
            <Pill label="NamespaceAccess · workspace.scclabs.dev" tone="ready" />
            <Badge variant="secondary">
              {zh
                ? `${parsedItems.length} 个空间策略 · ${totalSubjects} 个成员账号`
                : `${parsedItems.length} namespaces · ${totalSubjects} subjects`}
            </Badge>
          </>
        }
        extra={
          <div className="flex items-center gap-2">
            <Button
              variant="outline"
              size="sm"
              disabled={accessList.pending}
              onClick={accessList.reload}
            >
              <RefreshCwIcon className={accessList.pending ? "h-3.5 w-3.5 animate-spin" : "h-3.5 w-3.5"} />
              {t("common.refresh")}
            </Button>
          </div>
        }
      />

      <PageBody>
        {accessList.error ? (
          <Notice
            kind="error"
            message={describe(accessList.error).message}
            hint={describe(accessList.error).hint}
          />
        ) : null}
        {upsertSubjects.error ? (
          <Notice
            kind="error"
            message={describe(upsertSubjects.error).message}
            hint={describe(upsertSubjects.error).hint}
          />
        ) : null}
        {deletePolicy.error ? (
          <Notice
            kind="error"
            message={describe(deletePolicy.error).message}
            hint={describe(deletePolicy.error).hint}
          />
        ) : null}

        <Card className="mb-4 rounded-xl border-border/80 bg-card p-4">
          <div className="flex flex-wrap items-start justify-between gap-3">
            <div className="flex flex-col gap-1">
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
                  ? "KubePort 完全复用 workspace 子项目的原生身份模型：下方表格直接声明式管理 NamespaceAccess CRD，由 workspace-controller 自动调谐 ServiceAccount 与 RoleBinding；Tier-1 集群管理员通过 kubectl ws platform 签发。"
                  : "KubePort uses the workspace subproject's native identity model directly: manage Tier-2 NamespaceAccess CRDs below, while Tier-1 platform admins are provisioned via `kubectl ws platform`."}
              </p>
            </div>
            <Button
              variant="outline"
              size="sm"
              onClick={() =>
                void copyText(
                  tier1Cmd,
                  zh ? "已复制 Tier-1 平台管理员命令" : "Copied Tier-1 platform admin command",
                )
              }
            >
              <CopyIcon className="h-3.5 w-3.5" aria-hidden="true" />
              <span>{zh ? "复制 Tier-1 开通命令" : "Copy Tier-1 CLI"}</span>
            </Button>
          </div>
        </Card>

        <Card className="mb-4 rounded-xl border-border/80 bg-card p-4">
          <div className="grid gap-3 md:grid-cols-12 md:items-end">
            <div className="flex flex-col gap-1.5 md:col-span-4">
              <div className="flex items-center justify-between">
                <Label htmlFor="na-target-ns">
                  {zh ? "目标工作空间 (Namespace)" : "Target Workspace (Namespace)"}
                </Label>
                <button
                  type="button"
                  className="text-[11px] text-primary hover:underline"
                  onClick={() => {
                    setCustomNsMode((v) => !v);
                    setFormError("");
                  }}
                >
                  {customNsMode
                    ? zh
                      ? "从已有空间选择"
                      : "Pick existing"
                    : zh
                      ? "+ 手动输入命名空间"
                      : "+ Custom namespace"}
                </button>
              </div>
              {customNsMode || namespaceOptions.length === 0 ? (
                <Input
                  id="na-target-ns"
                  placeholder="team-a"
                  value={customNsDraft}
                  onChange={(ev) => setCustomNsDraft(ev.target.value)}
                />
              ) : (
                <NativeSelect
                  id="na-target-ns"
                  value={selectedNs}
                  onChange={(ev) => {
                    setSelectedNs(ev.target.value);
                    setConfirmDeletePolicy(false);
                    setConfirmRemoveSubject(null);
                  }}
                >
                  {namespaceOptions.map((ns) => {
                    const count = byNamespace.get(ns)?.subjects.length ?? 0;
                    return (
                      <option key={ns} value={ns}>
                        {ns} ({zh ? `${count} 名成员` : `${count} subjects`})
                      </option>
                    );
                  })}
                </NativeSelect>
              )}
            </div>

            <div className="flex flex-col gap-1.5 md:col-span-4">
              <Label htmlFor="na-subject-name">
                {zh ? "新增成员标识 (Subject)" : "Add Subject"}
              </Label>
              <Input
                id="na-subject-name"
                placeholder="alice / ci-bot"
                autoComplete="off"
                value={newSubjectName}
                onChange={(ev) => setNewSubjectName(ev.target.value)}
                onKeyDown={(ev) => {
                  if (ev.key === "Enter") {
                    ev.preventDefault();
                    handleAddSubject();
                  }
                }}
              />
            </div>

            <div className="flex flex-col gap-1.5 md:col-span-2">
              <Label htmlFor="na-subject-role">{zh ? "空间角色" : "Role"}</Label>
              <NativeSelect
                id="na-subject-role"
                value={newSubjectRole}
                onChange={(ev) => setNewSubjectRole(ev.target.value as AccessRole)}
              >
                <option value="runner">{accessRoleLabel(zh, "runner")}</option>
                <option value="admin">{accessRoleLabel(zh, "admin")}</option>
                <option value="view">{accessRoleLabel(zh, "view")}</option>
              </NativeSelect>
            </div>

            <div className="flex md:col-span-2">
              <Button
                className="w-full"
                disabled={upsertSubjects.pending}
                onClick={handleAddSubject}
              >
                <UserPlusIcon className="h-3.5 w-3.5" aria-hidden="true" />
                <span>{zh ? "授权成员" : "Grant"}</span>
              </Button>
            </div>
          </div>

          {formError ? (
            <div className="mt-3">
              <Notice kind="error" message={formError} />
            </div>
          ) : null}
        </Card>

        {currentAccess ? (
          <PageToolbar>
            <div className="flex flex-wrap items-center gap-2 text-xs">
              <span className="font-mono font-medium text-foreground">
                NamespaceAccess/{currentAccess.name}
              </span>
              {currentAccess.readyCondition ? (
                <Pill
                  label={
                    currentAccess.readyCondition.status === "True"
                      ? zh
                        ? "已调谐就绪"
                        : "Ready"
                      : `${currentAccess.readyCondition.reason || "NotReady"}`
                  }
                  tone={currentAccess.readyCondition.status === "True" ? "ready" : "degraded"}
                />
              ) : null}
              <Badge variant={currentAccess.delegateIssuance ? "info" : "outline"}>
                {currentAccess.delegateIssuance
                  ? zh
                    ? "已允许空间管理员委派签发 Token"
                    : "Delegated issuance: ON"
                  : zh
                    ? "委派签发 Token：关闭"
                    : "Delegated issuance: OFF"}
              </Badge>
            </div>

            <div className="flex flex-wrap items-center gap-2">
              <Button
                variant="outline"
                size="sm"
                disabled={upsertSubjects.pending}
                onClick={toggleDelegateIssuance}
              >
                <PlusIcon className="h-3.5 w-3.5" aria-hidden="true" />
                <span>
                  {currentAccess.delegateIssuance
                    ? zh
                      ? "关闭委派签发"
                      : "Disable delegateIssuance"
                    : zh
                      ? "开启委派签发"
                      : "Enable delegateIssuance"}
                </span>
              </Button>

              {confirmDeletePolicy ? (
                <>
                  <Button
                    variant="destructive"
                    size="sm"
                    disabled={deletePolicy.pending}
                    onClick={() => deletePolicy.run(`delete ${currentAccess.name}`, currentAccess.name)}
                  >
                    {zh ? "确认删除策略" : "Confirm delete"}
                  </Button>
                  <Button variant="ghost" size="sm" onClick={() => setConfirmDeletePolicy(false)}>
                    {t("common.cancel")}
                  </Button>
                </>
              ) : (
                <Button
                  variant="ghost"
                  size="sm"
                  className="text-destructive"
                  onClick={() => setConfirmDeletePolicy(true)}
                >
                  <Trash2Icon className="h-3.5 w-3.5" aria-hidden="true" />
                  <span>{zh ? "删除策略" : "Delete policy"}</span>
                </Button>
              )}
            </div>
          </PageToolbar>
        ) : null}

        {currentAccess?.readyCondition?.status === "False" ? (
          <div className="mb-3">
            <Notice
              kind="warning"
              message={`${currentAccess.readyCondition.reason ?? "NotReady"}: ${
                currentAccess.readyCondition.message ?? ""
              }`}
              hint={
                currentAccess.readyCondition.reason === "AccessNotEnabled"
                  ? `kubectl label namespace ${currentAccess.name} workspace.scclabs.dev/access-enabled=true`
                  : undefined
              }
            />
          </div>
        ) : null}

        <DataTable>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>{zh ? "成员标识 (Subject)" : "Subject"}</TableHead>
                <TableHead>{zh ? "空间角色" : "Role"}</TableHead>
                <TableHead>{zh ? "托管 ServiceAccount" : "ServiceAccount"}</TableHead>
                <TableHead>{zh ? "状态 / 吊销代数" : "State / Nonce"}</TableHead>
                <TableHead>{zh ? "签发登录凭证" : "Issue Credential"}</TableHead>
                <TableHead className="text-right">{t("common.actions")}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {accessList.pending && !accessList.data ? (
                <TableEmpty colSpan={6}>
                  <div className="py-8 text-center text-xs text-muted-foreground">…</div>
                </TableEmpty>
              ) : !currentAccess || currentAccess.subjects.length === 0 ? (
                <TableEmpty colSpan={6}>
                  <Empty
                    flat
                    title={
                      selectedNs
                        ? zh
                          ? `工作空间 ${selectedNs} 暂未配置 NamespaceAccess 成员`
                          : `No NamespaceAccess subjects in ${selectedNs}`
                        : zh
                          ? "暂无工作空间访问策略"
                          : "No NamespaceAccess policies yet"
                    }
                    body={
                      zh
                        ? "在上方输入成员名称并选择角色（admin / runner / view），workspace-controller 将自动创建对应的受管 ServiceAccount 与命名空间授权。"
                        : "Enter a subject name and role (admin / runner / view) above to reconcile a managed ServiceAccount and RoleBinding."
                    }
                  />
                </TableEmpty>
              ) : (
                currentAccess.subjects.map((sub) => {
                  const statusAcc = currentAccess.accounts.get(sub.name);
                  const saName = statusAcc?.serviceAccount ?? `wsn-${currentAccess.name}-${sub.name}`;
                  const isSuspended = sub.suspended === true || statusAcc?.state === "Suspended";
                  const currentNonce = Math.max(
                    sub.revokeNonce ?? 0,
                    statusAcc?.observedRevokeNonce ?? 0,
                  );
                  const kubeconfigCmd = `kubectl ws access kubeconfig -n ${currentAccess.name} ${sub.name}`;
                  const tokenCmd = `kubectl -n ${accountsNs} create token ${saName} --duration=12h`;

                  return (
                    <TableRow key={sub.name}>
                      <TableCell className="font-mono font-medium">{sub.name}</TableCell>
                      <TableCell>
                        <NativeSelect
                          aria-label={`${sub.name} role`}
                          className="h-7 w-[176px] text-xs"
                          value={sub.role ?? "runner"}
                          disabled={upsertSubjects.pending}
                          onChange={(ev) => {
                            const nextRole = ev.target.value as AccessRole;
                            updateSubject(sub.name, (cur) => ({ ...cur, role: nextRole }));
                          }}
                        >
                          <option value="admin">{accessRoleLabel(zh, "admin")}</option>
                          <option value="runner">{accessRoleLabel(zh, "runner")}</option>
                          <option value="view">{accessRoleLabel(zh, "view")}</option>
                        </NativeSelect>
                      </TableCell>
                      <TableCell className="font-mono text-xs text-muted-foreground">
                        {accountsNs}/{saName}
                      </TableCell>
                      <TableCell>
                        <div className="flex flex-wrap items-center gap-1.5">
                          <Pill
                            label={
                              isSuspended
                                ? zh
                                  ? "已挂起"
                                  : "Suspended"
                                : statusAcc?.state === "Active"
                                  ? zh
                                    ? "生效中"
                                    : "Active"
                                  : zh
                                    ? "调谐中"
                                    : "Reconciling"
                            }
                            tone={isSuspended ? "degraded" : "ready"}
                          />
                          {currentNonce > 0 ? (
                            <Badge variant="outline" className="font-mono text-[11px]">
                              nonce={currentNonce}
                            </Badge>
                          ) : null}
                        </div>
                      </TableCell>
                      <TableCell>
                        <div className="flex flex-wrap items-center gap-1.5">
                          <Button
                            variant="outline"
                            size="sm"
                            onClick={() =>
                              void copyText(
                                kubeconfigCmd,
                                zh ? `已复制 ${sub.name} 的 kubeconfig 命令` : `Copied kubeconfig command for ${sub.name}`,
                              )
                            }
                          >
                            <CopyIcon className="h-3 w-3" aria-hidden="true" />
                            <span>Kubeconfig</span>
                          </Button>
                          <Button
                            variant="outline"
                            size="sm"
                            onClick={() =>
                              void copyText(
                                tokenCmd,
                                zh ? `已复制 ${sub.name} 的 Token 签发命令` : `Copied token command for ${sub.name}`,
                              )
                            }
                          >
                            <KeyRoundIcon className="h-3 w-3" aria-hidden="true" />
                            <span>Token</span>
                          </Button>
                        </div>
                      </TableCell>
                      <TableCell>
                        <div className="flex items-center justify-end gap-1">
                          <Button
                            variant="ghost"
                            size="sm"
                            disabled={upsertSubjects.pending}
                            onClick={() =>
                              updateSubject(sub.name, (cur) => ({
                                ...cur,
                                suspended: !cur.suspended,
                              }))
                            }
                          >
                            {sub.suspended ? (
                              <>
                                <CheckCircle2Icon className="h-3.5 w-3.5" aria-hidden="true" />
                                <span>{t("common.resume")}</span>
                              </>
                            ) : (
                              <>
                                <BanIcon className="h-3.5 w-3.5" aria-hidden="true" />
                                <span>{t("common.suspend")}</span>
                              </>
                            )}
                          </Button>

                          <Button
                            variant="ghost"
                            size="sm"
                            disabled={upsertSubjects.pending}
                            title={
                              zh
                                ? "递增 revokeNonce 使控制器重建 ServiceAccount UID，立即吊销该成员此前签发的所有 JWT"
                                : "Increment revokeNonce to rotate ServiceAccount UID and invalidate all existing JWTs"
                            }
                            onClick={() =>
                              updateSubject(sub.name, (cur) => ({
                                ...cur,
                                revokeNonce: currentNonce + 1,
                              }))
                            }
                          >
                            <KeyRoundIcon className="h-3.5 w-3.5" aria-hidden="true" />
                            <span>{zh ? "吊销旧令牌" : "Revoke tokens"}</span>
                          </Button>

                          {confirmRemoveSubject === sub.name ? (
                            <>
                              <Button
                                variant="destructive"
                                size="sm"
                                disabled={upsertSubjects.pending}
                                onClick={() => removeSubject(sub.name)}
                              >
                                {t("common.confirm")}
                              </Button>
                              <Button
                                variant="ghost"
                                size="sm"
                                onClick={() => setConfirmRemoveSubject(null)}
                              >
                                {t("common.cancel")}
                              </Button>
                            </>
                          ) : (
                            <Button
                              variant="ghost"
                              size="sm"
                              className="text-destructive"
                              onClick={() => setConfirmRemoveSubject(sub.name)}
                            >
                              <Trash2Icon className="h-3.5 w-3.5" aria-hidden="true" />
                              <span>{t("common.remove")}</span>
                            </Button>
                          )}
                        </div>
                      </TableCell>
                    </TableRow>
                  );
                })
              )}
            </TableBody>
          </Table>
        </DataTable>
      </PageBody>
    </Page>
  );
}
