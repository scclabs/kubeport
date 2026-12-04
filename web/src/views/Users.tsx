/**
 * User management: the cluster-admin API-key registry.
 *
 * kubeport is stateless, so a "user" is a hashed API key plus its role and
 * namespace grant. Roles map onto the gateway's three-tier model:
 *
 *   - cluster-admin     every namespace, cluster resources, user management;
 *   - workspace-admin   its workspaces, including admin-writable kinds
 *                       (FileServer, SSHGateway, TokenRateLimitPolicy);
 *   - workspace-member  its workspaces, ordinary workloads only.
 *
 * The plaintext key is shown exactly once, right after create/rotate, because
 * the server stores only its SHA-256 hash.
 */

import { useMemo, useState } from "react";
import { KeyRoundIcon, PencilIcon, RefreshCwIcon, Trash2Icon, UserPlusIcon } from "lucide-react";
import {
  createUser,
  deleteUser,
  describe,
  listUsers,
  rotateUser,
  updateUser,
  type ManagedUser,
  type PlatformRole,
} from "../api";
import { useAsync } from "../useAsync";
import { useMutation } from "../useMutation";
import { useI18n } from "../i18n";
import { notify } from "../toast";
import type { ViewProps } from "../viewprops";
import { Empty, Notice, PageHeader, Pill } from "../ui";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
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

const ROLES: PlatformRole[] = ["cluster-admin", "workspace-admin", "workspace-member"];

function roleLabel(zh: boolean, role: PlatformRole): string {
  switch (role) {
    case "cluster-admin":
      return zh ? "集群管理员" : "Cluster admin";
    case "workspace-admin":
      return zh ? "空间管理员" : "Workspace admin";
    default:
      return zh ? "空间成员" : "Workspace member";
  }
}

function roleHint(zh: boolean, role: PlatformRole): string {
  switch (role) {
    case "cluster-admin":
      return zh
        ? "全部命名空间、集群级资源与用户管理"
        : "Every namespace, cluster-scoped resources, and user management";
    case "workspace-admin":
      return zh
        ? "所属空间内全部资源，含网络接入与限流策略"
        : "Full access within its workspaces, including gateways and rate-limit policies";
    default:
      return zh
        ? "所属空间内可读写普通工作负载与存储"
        : "Ordinary workloads and storage within its workspaces";
  }
}

function splitNamespaces(raw: string): string[] {
  return raw
    .split(/[\s,]+/)
    .map((item) => item.trim())
    .filter(Boolean);
}

function formatTime(value: string | undefined, locale: string): string {
  if (!value) return "—";
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return value;
  return date.toLocaleString(locale === "zh" ? "zh-CN" : undefined, {
    year: "numeric",
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
  });
}

interface UserForm {
  user: string;
  role: PlatformRole;
  namespaces: string;
  keyID: string;
  expiresAt: string;
  /** Initial password (create) or a reset (edit); blank leaves it unchanged. */
  password: string;
}

function emptyForm(): UserForm {
  return { user: "", role: "workspace-member", namespaces: "", keyID: "", expiresAt: "", password: "" };
}

function formFrom(user: ManagedUser): UserForm {
  return {
    user: user.user,
    role: user.role,
    namespaces: user.namespaces.filter((ns) => ns !== "*").join(", "),
    keyID: user.keyID ?? "",
    expiresAt: user.expiresAt ? user.expiresAt.slice(0, 10) : "",
    password: "",
  };
}

export function UsersView({ fleet }: ViewProps) {
  const { locale, t } = useI18n();
  const zh = locale === "zh";
  const users = useAsync(() => listUsers(), []);
  const [form, setForm] = useState<UserForm | null>(null);
  const [revealed, setRevealed] = useState<{ user: string; apiKey: string } | null>(null);
  const [confirmDelete, setConfirmDelete] = useState<string | null>(null);

  const sorted = useMemo(
    () => [...(users.data ?? [])].sort((a, b) => a.user.localeCompare(b.user)),
    [users.data],
  );

  const save = useMutation(
    async (draft: UserForm) => {
      const isEdit = Boolean(draft.user && users.data?.some((item) => item.user === draft.user));
      if (isEdit) {
        const result = await updateUser(draft.user, {
          role: draft.role,
          namespaces: draft.role === "cluster-admin" ? ["*"] : splitNamespaces(draft.namespaces),
          ...(draft.keyID ? { keyID: draft.keyID } : {}),
          ...(draft.password ? { password: draft.password } : {}),
          expiresAt: draft.expiresAt ? `${draft.expiresAt}T00:00:00Z` : null,
        });
        return { kind: "updated" as const, user: result.user };
      }
      const result = await createUser({
        user: draft.user.trim(),
        role: draft.role,
        namespaces: draft.role === "cluster-admin" ? ["*"] : splitNamespaces(draft.namespaces),
        ...(draft.keyID ? { keyID: draft.keyID } : {}),
        ...(draft.expiresAt ? { expiresAt: `${draft.expiresAt}T00:00:00Z` } : {}),
        ...(draft.password ? { password: draft.password } : {}),
      });
      return { kind: "created" as const, user: result.user, apiKey: result.apiKey };
    },
    (result, draft) => {
      notify(
        result.kind === "created"
          ? zh
            ? `已创建用户 ${result.user.user}`
            : `Created user ${result.user.user}`
          : zh
            ? `已更新用户 ${draft.user}`
            : `Updated user ${draft.user}`,
        "success",
      );
      if (result.kind === "created" && "apiKey" in result) {
        setRevealed({ user: result.user.user, apiKey: result.apiKey });
      }
      setForm(null);
      users.reload();
    },
  );

  const rotate = useMutation(
    (user: string) => rotateUser(user),
    (result) => {
      notify(zh ? `已轮换 ${result.user.user} 的密钥` : `Rotated the key for ${result.user.user}`, "success");
      setRevealed({ user: result.user.user, apiKey: result.apiKey });
      users.reload();
    },
  );

  const remove = useMutation(
    (user: string) => deleteUser(user),
    (result) => {
      notify(zh ? `已删除用户 ${result.user}` : `Deleted user ${result.user}`, "success");
      setConfirmDelete(null);
      users.reload();
    },
  );

  const showClusters = form?.role === "cluster-admin";

  return (
    <Page>
      <PageHeader
        title={zh ? "用户管理" : "User Management"}
        badges={
          <>
            <Pill label={zh ? "API Key 注册表" : "API-key registry"} />
            {users.data ? (
              <Badge variant="secondary">
                {zh ? `${sorted.length} 个用户` : `${sorted.length} users`}
              </Badge>
            ) : null}
          </>
        }
        extra={
          <div className="flex items-center gap-2">
            <Button
              variant="outline"
              size="sm"
              disabled={users.pending}
              onClick={users.reload}
            >
              <RefreshCwIcon className={users.pending ? "h-3.5 w-3.5 animate-spin" : "h-3.5 w-3.5"} />
              {t("common.refresh")}
            </Button>
            <Button size="sm" onClick={() => setForm(emptyForm())}>
              <UserPlusIcon className="h-3.5 w-3.5" aria-hidden="true" />
              {zh ? "创建用户" : "Create user"}
            </Button>
          </div>
        }
      />
      <PageBody>
        {users.error ? (
          <Notice kind="error" message={describe(users.error).message} hint={describe(users.error).hint} />
        ) : null}

        {revealed ? (
          <div className="mb-3 rounded-xl border border-amber-500/40 bg-amber-500/[0.06] p-4">
            <div className="mb-1 flex items-center justify-between gap-3">
              <div className="text-[13px] font-medium">
                {zh
                  ? `${revealed.user} 的 API Key（仅显示一次）`
                  : `API key for ${revealed.user} (shown once)`}
              </div>
              <Button
                variant="outline"
                size="sm"
                onClick={() => {
                  void navigator.clipboard?.writeText(revealed.apiKey);
                  notify(zh ? "已复制" : "Copied", "success");
                }}
              >
                {zh ? "复制" : "Copy"}
              </Button>
            </div>
            <code className="block break-all rounded-lg bg-background/80 px-3 py-2 font-mono text-xs">
              {revealed.apiKey}
            </code>
            <div className="mt-2 flex items-center justify-between gap-3 text-[11.5px] text-muted-foreground">
              <span>{zh ? "请立即交付给用户；服务端只保存哈希。" : "Deliver it now; only the hash is stored."}</span>
              <Button variant="ghost" size="sm" onClick={() => setRevealed(null)}>
                {zh ? "关闭" : "Dismiss"}
              </Button>
            </div>
          </div>
        ) : null}

        {form ? (
          <form
            className="mb-3 rounded-xl border border-border/80 bg-card p-4"
            onSubmit={(event) => {
              event.preventDefault();
              save.run(zh ? "保存用户" : "save user", form);
            }}
          >
            <div className="mb-3 flex items-center justify-between">
              <div className="text-[13px] font-medium">
                {users.data?.some((item) => item.user === form.user)
                  ? zh
                    ? `编辑 ${form.user}`
                    : `Edit ${form.user}`
                  : zh
                    ? "新建用户"
                    : "New user"}
              </div>
              <Button type="button" variant="ghost" size="sm" onClick={() => setForm(null)}>
                {zh ? "取消" : "Cancel"}
              </Button>
            </div>
            <div className="grid gap-3 md:grid-cols-2">
              <div className="flex flex-col gap-1">
                <Label htmlFor="kp-user-name">{zh ? "用户名" : "User"}</Label>
                <Input
                  id="kp-user-name"
                  value={form.user}
                  placeholder="alice@corp"
                  autoComplete="off"
                  disabled={Boolean(users.data?.some((item) => item.user === form.user))}
                  onChange={(event) => setForm({ ...form, user: event.target.value })}
                />
              </div>
              <div className="flex flex-col gap-1">
                <Label htmlFor="kp-user-role">{zh ? "角色" : "Role"}</Label>
                <NativeSelect
                  id="kp-user-role"
                  value={form.role}
                  onChange={(event) => setForm({ ...form, role: event.target.value as PlatformRole })}
                >
                  {ROLES.map((role) => (
                    <option key={role} value={role}>
                      {roleLabel(zh, role)}
                    </option>
                  ))}
                </NativeSelect>
                <span className="text-[11.5px] text-muted-foreground">{roleHint(zh, form.role)}</span>
              </div>
              {!showClusters ? (
                <div className="flex flex-col gap-1">
                  <Label htmlFor="kp-user-ns">{zh ? "工作空间" : "Workspaces"}</Label>
                  <Input
                    id="kp-user-ns"
                    value={form.namespaces}
                    placeholder={(fleet.workspaces ?? []).slice(0, 2).join(", ") || "team-a, team-b"}
                    onChange={(event) => setForm({ ...form, namespaces: event.target.value })}
                  />
                  <span className="text-[11.5px] text-muted-foreground">
                    {zh ? "逗号分隔；支持前缀通配（team-*）" : "Comma separated; prefix wildcards (team-*) allowed"}
                  </span>
                </div>
              ) : null}
              <div className="flex flex-col gap-1">
                <Label htmlFor="kp-user-password">
                  {users.data?.some((item) => item.user === form.user)
                    ? zh
                      ? "重置密码（可选）"
                      : "Reset password (optional)"
                    : zh
                      ? "登录密码（可选）"
                      : "Password (optional)"}
                </Label>
                <Input
                  id="kp-user-password"
                  type="password"
                  value={form.password}
                  autoComplete="new-password"
                  placeholder={zh ? "至少 8 位，留空则暂不启用密码登录" : "8+ characters; blank keeps password login off"}
                  onChange={(event) => setForm({ ...form, password: event.target.value })}
                />
              </div>
              <div className="flex flex-col gap-1">
                <Label htmlFor="kp-user-keyid">{zh ? "密钥 ID（可选）" : "Key ID (optional)"}</Label>
                <Input
                  id="kp-user-keyid"
                  value={form.keyID}
                  placeholder="corp"
                  onChange={(event) => setForm({ ...form, keyID: event.target.value })}
                />
              </div>
              <div className="flex flex-col gap-1">
                <Label htmlFor="kp-user-expires">{zh ? "到期时间（可选）" : "Expires (optional)"}</Label>
                <Input
                  id="kp-user-expires"
                  type="date"
                  value={form.expiresAt}
                  onChange={(event) => setForm({ ...form, expiresAt: event.target.value })}
                />
              </div>
            </div>
            {save.error ? (
              <div className="mt-3">
                <Notice kind="error" message={describe(save.error).message} hint={describe(save.error).hint} />
              </div>
            ) : null}
            <div className="mt-4 flex justify-end gap-2">
              <Button type="submit" size="sm" disabled={save.pending}>
                {save.pending ? (zh ? "保存中…" : "Saving…") : zh ? "保存" : "Save"}
              </Button>
            </div>
          </form>
        ) : null}

        <PageToolbar>
          <div className="text-xs text-muted-foreground">
            {zh
              ? "集群管理员可创建、轮换、停用 API Key；空间角色决定其在所属空间内的权限。"
              : "Cluster admins create, rotate, and revoke API keys; workspace roles bound what each key may do."}
          </div>
        </PageToolbar>

        <DataTable>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>{zh ? "用户" : "User"}</TableHead>
                <TableHead>{zh ? "角色" : "Role"}</TableHead>
                <TableHead>{zh ? "工作空间" : "Workspaces"}</TableHead>
                <TableHead>{zh ? "密钥 ID" : "Key ID"}</TableHead>
                <TableHead>{zh ? "到期时间" : "Expires"}</TableHead>
                <TableHead>{zh ? "创建时间" : "Created"}</TableHead>
                <TableHead className="text-right">{zh ? "操作" : "Actions"}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {users.pending && !users.data ? (
                <TableEmpty colSpan={7}>
                  <div className="py-8 text-center text-xs text-muted-foreground">…</div>
                </TableEmpty>
              ) : sorted.length === 0 ? (
                <TableEmpty colSpan={7}>
                  <Empty
                    flat
                    title={zh ? "暂无托管用户" : "No managed users yet"}
                    body={
                      zh
                        ? "创建用户后即可交付 API Key；引导用的 keysSecret 中的 Key 不在此列表。"
                        : "Create a user to issue an API key; bootstrap keys from keysSecret are not listed here."
                    }
                  />
                </TableEmpty>
              ) : (
                sorted.map((user) => (
                  <TableRow key={user.user}>
                    <TableCell className="font-medium">
                      {user.user}
                      {user.hasPassword ? (
                        <Badge variant="outline" className="ml-2">
                          {zh ? "可密码登录" : "Password sign-in"}
                        </Badge>
                      ) : null}
                      {user.scopes?.length ? (
                        <span className="ml-2 text-[11px] text-muted-foreground">{user.scopes.join(", ")}</span>
                      ) : null}
                    </TableCell>
                    <TableCell>
                      <Badge
                        variant={
                          user.role === "cluster-admin"
                            ? "info"
                            : user.role === "workspace-admin"
                              ? "secondary"
                              : "outline"
                        }
                      >
                        {roleLabel(zh, user.role)}
                      </Badge>
                    </TableCell>
                    <TableCell className="font-mono text-xs text-muted-foreground">
                      {user.namespaces.includes("*") ? (zh ? "全部" : "All") : user.namespaces.join(", ") || "—"}
                    </TableCell>
                    <TableCell className="font-mono text-xs text-muted-foreground">{user.keyID || "—"}</TableCell>
                    <TableCell className="text-xs text-muted-foreground">
                      {formatTime(user.expiresAt, locale)}
                    </TableCell>
                    <TableCell className="text-xs text-muted-foreground">
                      {formatTime(user.createdAt, locale)}
                    </TableCell>
                    <TableCell>
                      <div className="flex items-center justify-end gap-1">
                        <Button
                          variant="ghost"
                          size="sm"
                          onClick={() => {
                            setRevealed(null);
                            setForm(formFrom(user));
                          }}
                        >
                          <PencilIcon className="h-3.5 w-3.5" aria-hidden="true" />
                          {zh ? "编辑" : "Edit"}
                        </Button>
                        <Button
                          variant="ghost"
                          size="sm"
                          disabled={rotate.pending}
                          onClick={() => rotate.run(zh ? "轮换密钥" : "rotate key", user.user)}
                        >
                          <KeyRoundIcon className="h-3.5 w-3.5" aria-hidden="true" />
                          {zh ? "轮换密钥" : "Rotate"}
                        </Button>
                        {confirmDelete === user.user ? (
                          <>
                            <Button
                              variant="destructive"
                              size="sm"
                              disabled={remove.pending}
                              onClick={() => remove.run(zh ? "删除用户" : "delete user", user.user)}
                            >
                              {zh ? "确认删除" : "Confirm"}
                            </Button>
                            <Button variant="ghost" size="sm" onClick={() => setConfirmDelete(null)}>
                              {zh ? "取消" : "Cancel"}
                            </Button>
                          </>
                        ) : (
                          <Button
                            variant="ghost"
                            size="sm"
                            className="text-destructive"
                            onClick={() => setConfirmDelete(user.user)}
                          >
                            <Trash2Icon className="h-3.5 w-3.5" aria-hidden="true" />
                            {zh ? "删除" : "Delete"}
                          </Button>
                        )}
                      </div>
                    </TableCell>
                  </TableRow>
                ))
              )}
            </TableBody>
          </Table>
        </DataTable>
        {remove.error ? (
          <div className="mt-3">
            <Notice kind="error" message={describe(remove.error).message} hint={describe(remove.error).hint} />
          </div>
        ) : null}
        {rotate.error ? (
          <div className="mt-3">
            <Notice kind="error" message={describe(rotate.error).message} hint={describe(rotate.error).hint} />
          </div>
        ) : null}
      </PageBody>
    </Page>
  );
}
