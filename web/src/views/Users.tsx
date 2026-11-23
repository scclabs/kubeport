/**
 * Volcengine Machine Learning Platform (MLP) Users Management View (`用户管理`):
 *   - Platform Admin (`platform_admin`): manages users across all workspaces and roles
 *     (`platform_admin`, `user`).
 *   - Regular User: redirected notice (403 enforced server-side on `/api/v1/users`).
 */

import { useEffect, useMemo, useState } from "react";
import {
  actUser,
  deleteUser,
  listUsers,
  updateUser,
  upsertUser,
  type ManagedUser,
  type ManagedUserRole,
} from "../api";
import { navigate } from "../router";
import { useAsync } from "../useAsync";
import { errorLine, useMutation } from "../useMutation";
import type { ViewProps } from "../viewprops";
import { useI18n } from "../i18n";
import {
  ActionFilterBar,
  CompositeSearch,
  Empty,
  InlineFilterTabs,
  Metric,
  Notice,
  PageHeader,
  Pill,
  StatusBadge,
  TablePagination,
  timeAgo,
} from "../ui";
import { CloseIcon, PlusIcon } from "../icons";
import { notify } from "../toast";

type UserFilter = "all" | "active" | "disabled" | "platform_admin" | "user";

export function UsersView({ fleet, workspace }: ViewProps) {
  const { t, tRole } = useI18n();
  const caps = fleet.capabilities;
  const primaryCluster = (fleet.clusters.find((c) => c.ready) ?? fleet.clusters[0])?.name ?? "";

  if (!caps.canManageUsers) {
    return (
      <div className="pane-scroll">
        <PageHeader title={t("users.title")} subtitle={t("users.noPermissionTitle")} />
        <div className="ve-page-body stack">
          <Notice
            kind="warning"
            message={t("users.noPermissionTitle")}
            hint={t("users.noPermissionBody", { role: tRole(caps.role) })}
          />
          <div>
            <button
              type="button"
              className="btn primary"
              onClick={() =>
                navigate(
                  primaryCluster
                    ? { view: "cluster", cluster: primaryCluster, tab: "devboxes" }
                    : { view: "overview" },
                )
              }
            >
              {t("tenants.backToWorkloads")}
            </button>
          </div>
        </div>
      </div>
    );
  }

  return <ManagedUsersPanel fleet={fleet} workspace={workspace} />;
}

function ManagedUsersPanel({
  fleet,
  workspace,
}: {
  fleet: ViewProps["fleet"];
  workspace: string;
}) {
  const { t, tRole } = useI18n();

  const list = useAsync(
    () => listUsers({ workspace: workspace || undefined }),
    [workspace],
  );

  const [creating, setCreating] = useState(false);
  const [editing, setEditing] = useState<ManagedUser | null>(null);
  const [resetTarget, setResetTarget] = useState<ManagedUser | null>(null);
  const [search, setSearch] = useState("");
  const [filter, setFilter] = useState<UserFilter>("all");
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(10);

  const toggleStatus = useMutation(
    async (req: { username: string; disable: boolean }) => {
      await actUser(req.username, req.disable ? "disable" : "enable");
      return req;
    },
    (req) => {
      notify(
        t(req.disable ? "users.disabledToast" : "users.enabledToast", { name: req.username }),
        req.disable ? "info" : "success",
      );
      list.reload();
    },
  );

  const removeMut = useMutation(
    async (username: string) => {
      await deleteUser(username);
      return username;
    },
    (username) => {
      notify(t("users.deletedToast", { name: username }), "info");
      list.reload();
    },
  );

  const allItems = list.data?.items ?? [];

  const stats = useMemo(() => {
    let active = 0;
    let disabled = 0;
    let platformAdmins = 0;
    let regularUsers = 0;
    for (const u of allItems) {
      if (u.disabled) disabled++;
      else active++;
      if (u.role === "platform_admin") platformAdmins++;
      else regularUsers++;
    }
    return { active, disabled, platformAdmins, regularUsers };
  }, [allItems]);

  const items = useMemo(() => {
    const q = search.trim().toLowerCase();
    return allItems.filter((u) => {
      if (filter === "active" && u.disabled) return false;
      if (filter === "disabled" && !u.disabled) return false;
      if (filter === "platform_admin" && u.role !== "platform_admin") return false;
      if (filter === "user" && u.role === "platform_admin") return false;
      if (!q) return true;
      return (
        u.username.toLowerCase().includes(q) ||
        (u.displayName ?? "").toLowerCase().includes(q) ||
        (u.email ?? "").toLowerCase().includes(q) ||
        (u.workspaces ?? []).join(" ").toLowerCase().includes(q)
      );
    });
  }, [allItems, search, filter]);

  useEffect(() => {
    setPage(1);
  }, [search, filter, workspace]);

  const pagedItems = useMemo(() => {
    const totalPages = Math.max(1, Math.ceil(items.length / pageSize));
    const safe = Math.min(Math.max(1, page), totalPages);
    return items.slice((safe - 1) * pageSize, safe * pageSize);
  }, [items, page, pageSize]);

  useEffect(() => {
    fleet.shell.setStatusText(
      `${t("users.title")} · ${items.length}/${allItems.length}${workspace ? ` · ${workspace}` : ""}`,
    );
  }, [items.length, allItems.length, workspace, fleet.shell, t]);

  const filterOptions: Array<{ id: UserFilter; label: string; count?: number }> = [
    { id: "all", label: t("common.all") },
    { id: "active", label: t("users.statusActive"), count: stats.active },
    { id: "disabled", label: t("users.statusDisabled"), count: stats.disabled },
    { id: "platform_admin", label: tRole("platform_admin"), count: stats.platformAdmins },
    { id: "user", label: tRole("user"), count: stats.regularUsers },
  ];

  return (
    <div className="pane-scroll">
      <PageHeader
        title={t("users.title")}
        badges={
          workspace ? (
            <Pill label={`${t("shell.workspaceFull")}: ${workspace}`} tone="live" />
          ) : (
            <Pill label={t("shell.allWorkspaces", { n: fleet.workspaces.length })} />
          )
        }
      />

      <div className="ve-page-body stack">
        <Notice kind="info" message={t("users.superAdminHint")} />

        <div className="grid metrics">
          <Metric accent="blue" label={t("users.metricTotal")} value={String(allItems.length)} />
          <Metric accent="green" label={t("users.metricActive")} value={String(stats.active)} />
          <Metric accent="indigo" label={t("users.metricDisabled")} value={String(stats.disabled)} />
          <Metric accent="teal" label={t("users.metricAdmins")} value={String(stats.platformAdmins)} />
        </div>

        {toggleStatus.error ? <Notice kind="error" message={errorLine(toggleStatus.error)} /> : null}
        {removeMut.error ? <Notice kind="error" message={errorLine(removeMut.error)} /> : null}
        {list.error ? (
          <Notice
            kind="warning"
            message={list.error.message}
            hint={list.error.hint ?? list.error.code}
          />
        ) : null}

        <div>
          <ActionFilterBar
            left={
              <>
                <button
                  type="button"
                  className="btn primary"
                  onClick={() => {
                    setEditing(null);
                    setCreating(true);
                  }}
                >
                  <PlusIcon />
                  <span>{t("users.newBtn")}</span>
                </button>
                <InlineFilterTabs<UserFilter>
                  value={filter}
                  onChange={setFilter}
                  ariaLabel={t("users.title")}
                  options={filterOptions}
                />
              </>
            }
            right={
              <CompositeSearch
                value={search}
                onChange={setSearch}
                placeholder={t("users.search")}
                ariaLabel={t("users.search")}
              />
            }
            onRefresh={() => list.reload()}
            refreshing={list.pending}
          />

          <div className="ve-table-section">
            <div className="ve-table-box">
              <table className="mac-table">
                <thead>
                  <tr>
                    <th>{t("users.colUser")}</th>
                    <th>{t("users.colRole")}</th>
                    <th>{t("users.colWorkspaces")}</th>
                    <th>{t("common.status")}</th>
                    <th>{t("common.age")}</th>
                    <th className="ve-col-actions">{t("common.actions")}</th>
                  </tr>
                </thead>
                <tbody>
                  {list.pending && !list.data ? (
                    <tr>
                      <td colSpan={6} style={{ padding: "28px 24px" }}>
                        <div className="stack">
                          <div className="skeleton" style={{ width: "40%" }} />
                          <div className="skeleton" style={{ width: "65%" }} />
                        </div>
                      </td>
                    </tr>
                  ) : pagedItems.length === 0 ? (
                    <tr className="ve-empty-row">
                      <td colSpan={6} className="ve-empty-cell">
                        <Empty
                          flat
                          title={t("empty.noData")}
                          tips={[
                            allItems.length > 0 ? t("users.emptyMatchBody") : t("users.emptyBody"),
                          ]}
                        />
                      </td>
                    </tr>
                  ) : (
                    pagedItems.map((u) => {
                      const roleKey: ManagedUserRole =
                        u.role === "platform_admin" ? "platform_admin" : "user";
                      const roleTone = roleKey === "platform_admin" ? "live" : undefined;
                      return (
                        <tr key={u.id}>
                          <td>
                            <div className="ve-name-stack">
                              <div className="ve-name-line">
                                <span style={{ fontWeight: 500 }}>{u.displayName || u.username}</span>
                              </div>
                              <div className="ve-cell-sub mono">
                                {u.username}
                                {u.email ? ` · ${u.email}` : ""}
                              </div>
                            </div>
                          </td>
                          <td>
                            <Pill label={tRole(roleKey)} tone={roleTone} />
                          </td>
                          <td className={`mono ${!(u.workspaces?.length) ? "cell-zero" : ""}`.trim()}>
                            {u.workspaces && u.workspaces.length > 0
                              ? u.workspaces.join(", ")
                              : roleKey === "user"
                                ? "-"
                                : t("common.all")}
                          </td>
                          <td>
                            <StatusBadge
                              phase={u.disabled ? "Suspended" : "Active"}
                              label={u.disabled ? t("users.statusDisabled") : t("users.statusActive")}
                            />
                          </td>
                          <td className="mono muted">{timeAgo(u.createdAt)}</td>
                          <td className="ve-col-actions">
                            <div className="ve-op-links">
                              <button
                                type="button"
                                className="ve-link-action"
                                onClick={() => {
                                  setEditing(u);
                                  setCreating(true);
                                }}
                              >
                                {t("common.edit")}
                              </button>
                              <button
                                type="button"
                                className="ve-link-action"
                                onClick={() => setResetTarget(u)}
                              >
                                {t("users.resetPasswordBtn")}
                              </button>
                              <button
                                type="button"
                                className="ve-link-action"
                                disabled={toggleStatus.pending}
                                onClick={() =>
                                  toggleStatus.run(u.username, {
                                    username: u.username,
                                    disable: !u.disabled,
                                  })
                                }
                              >
                                {u.disabled ? t("users.enableBtn") : t("users.disableBtn")}
                              </button>
                              <button
                                type="button"
                                className="ve-link-action danger"
                                disabled={removeMut.pending}
                                onClick={() => {
                                  if (window.confirm(t("users.confirmDelete", { name: u.username }))) {
                                    removeMut.run(u.username, u.username);
                                  }
                                }}
                              >
                                {t("common.delete")}
                              </button>
                            </div>
                          </td>
                        </tr>
                      );
                    })
                  )}
                </tbody>
              </table>
            </div>

            <TablePagination
              total={items.length}
              page={page}
              pageSize={pageSize}
              onPageChange={setPage}
              onPageSizeChange={setPageSize}
            />
          </div>
        </div>
      </div>

      {creating ? (
        <UserDrawer
          initial={editing}
          fleet={fleet}
          defaultWorkspace={workspace}
          onClose={() => {
            setCreating(false);
            setEditing(null);
          }}
          onSaved={() => list.reload()}
        />
      ) : null}

      {resetTarget ? (
        <ResetPasswordDrawer
          user={resetTarget}
          onClose={() => setResetTarget(null)}
        />
      ) : null}
    </div>
  );
}

function UserDrawer({
  initial,
  fleet,
  defaultWorkspace,
  onClose,
  onSaved,
}: {
  initial: ManagedUser | null;
  fleet: ViewProps["fleet"];
  defaultWorkspace: string;
  onClose: () => void;
  onSaved: () => void;
}) {
  const { t, tRole } = useI18n();
  const [username, setUsername] = useState(initial?.username ?? "");
  const [displayName, setDisplayName] = useState(initial?.displayName ?? "");
  const [email, setEmail] = useState(initial?.email ?? "");
  const [role, setRole] = useState<ManagedUserRole>(
    initial?.role === "platform_admin" ? "platform_admin" : "user",
  );
  const [workspacesRaw, setWorkspacesRaw] = useState(
    (initial?.workspaces ?? (defaultWorkspace ? [defaultWorkspace] : [])).join(", "),
  );
  const [password, setPassword] = useState("");

  const availableWorkspaces = useMemo(
    () => fleet.allWorkspaces.map((w) => w.name),
    [fleet.allWorkspaces],
  );

  const saveMut = useMutation(
    async () => {
      const cleanedUser = username.trim().toLowerCase();
      if (!cleanedUser) {
        throw new Error(t("users.errUsernameRequired"));
      }
      if (!initial && password.length < 8) {
        throw new Error(t("users.errPasswordMin"));
      }
      const workspaces =
        role === "platform_admin"
          ? []
          : workspacesRaw
              .split(/[,\s]+/)
              .map((s) => s.trim())
              .filter(Boolean);

      if (initial) {
        return updateUser(initial.username, {
          displayName: displayName.trim(),
          email: email.trim(),
          role,
          workspaces,
          password: password || undefined,
        });
      }
      return upsertUser({
        username: cleanedUser,
        displayName: displayName.trim() || undefined,
        email: email.trim() || undefined,
        role,
        workspaces,
        password,
      });
    },
    (saved) => {
      notify(t("users.savedToast", { name: saved.username }), "success");
      onSaved();
      onClose();
    },
  );

  return (
    <div className="drawer-scrim" role="presentation" onClick={onClose}>
      <div className="drawer" role="dialog" aria-modal="true" onClick={(ev) => ev.stopPropagation()}>
        <div className="drawer-head">
          <div>
            <div className="eyebrow">{t("users.title")}</div>
            <h2>{initial ? `${t("common.edit")} ${initial.username}` : t("users.createTitle")}</h2>
            <div className="card-meta">{t("users.createSub")}</div>
          </div>
          <button type="button" className="icon-btn ghost" onClick={onClose} aria-label={t("common.close")}>
            <CloseIcon />
          </button>
        </div>

        <div className="drawer-body">
          {saveMut.error ? <Notice kind="error" message={errorLine(saveMut.error)} /> : null}

          <div className="field">
            <label>{t("users.usernameLabel")}</label>
            <input
              type="text"
              placeholder="alice@acme"
              value={username}
              disabled={Boolean(initial)}
              onChange={(ev) => setUsername(ev.target.value)}
            />
          </div>

          <div className="field">
            <label>{t("common.displayName")}</label>
            <input
              type="text"
              placeholder="Alice Zhang"
              value={displayName}
              onChange={(ev) => setDisplayName(ev.target.value)}
            />
          </div>

          <div className="field">
            <label>{t("users.emailLabel")}</label>
            <input
              type="email"
              placeholder="alice@acme.ai"
              value={email}
              onChange={(ev) => setEmail(ev.target.value)}
            />
          </div>

          <div className="field">
            <label>{t("users.colRole")}</label>
            <select
              value={role}
              onChange={(ev) => setRole(ev.target.value as ManagedUserRole)}
            >
              <option value="platform_admin">{tRole("platform_admin")} (platform_admin)</option>
              <option value="user">{tRole("user")} (user)</option>
            </select>
          </div>

          {role === "user" ? (
            <div className="field">
              <label>{t("users.workspacesLabel")}</label>
              <input
                type="text"
                placeholder={availableWorkspaces.slice(0, 3).join(", ") || "acme-ml, acme-dev"}
                value={workspacesRaw}
                onChange={(ev) => setWorkspacesRaw(ev.target.value)}
              />
              {availableWorkspaces.length > 0 ? (
                <p className="muted settings-help" style={{ marginTop: 4 }}>
                  {t("users.workspacesHint", { list: availableWorkspaces.join(", ") })}
                </p>
              ) : null}
            </div>
          ) : null}

          <div className="field">
            <label>
              {initial ? t("users.passwordOptionalLabel") : t("users.passwordLabel")}
            </label>
            <input
              type="password"
              placeholder={t("users.passwordPlaceholder")}
              autoComplete="new-password"
              value={password}
              onChange={(ev) => setPassword(ev.target.value)}
            />
          </div>
        </div>

        <footer className="drawer-foot">
          <button type="button" className="btn" onClick={onClose}>
            {t("common.cancel")}
          </button>
          <button
            type="button"
            className="btn primary"
            disabled={saveMut.pending}
            onClick={() => saveMut.run("save", undefined)}
          >
            {saveMut.pending ? t("drawer.submitting") : t("common.save")}
          </button>
        </footer>
      </div>
    </div>
  );
}

function ResetPasswordDrawer({
  user,
  onClose,
}: {
  user: ManagedUser;
  onClose: () => void;
}) {
  const { t } = useI18n();
  const [password, setPassword] = useState("");

  const resetMut = useMutation(
    async () => {
      if (password.length < 8) {
        throw new Error(t("users.errPasswordMin"));
      }
      await actUser(user.username, "resetPassword", { password });
    },
    () => {
      notify(t("users.resetPasswordToast", { name: user.username }), "success");
      onClose();
    },
  );

  return (
    <div className="drawer-scrim" role="presentation" onClick={onClose}>
      <div className="drawer" role="dialog" aria-modal="true" onClick={(ev) => ev.stopPropagation()}>
        <div className="drawer-head">
          <div>
            <div className="eyebrow">{user.username}</div>
            <h2>{t("users.resetPasswordBtn")}</h2>
          </div>
          <button type="button" className="icon-btn ghost" onClick={onClose} aria-label={t("common.close")}>
            <CloseIcon />
          </button>
        </div>
        <div className="drawer-body">
          {resetMut.error ? <Notice kind="error" message={errorLine(resetMut.error)} /> : null}
          <div className="field">
            <label>{t("users.newPasswordLabel")}</label>
            <input
              type="password"
              placeholder={t("users.passwordPlaceholder")}
              autoComplete="new-password"
              value={password}
              onChange={(ev) => setPassword(ev.target.value)}
            />
          </div>
        </div>
        <footer className="drawer-foot">
          <button type="button" className="btn" onClick={onClose}>
            {t("common.cancel")}
          </button>
          <button
            type="button"
            className="btn primary"
            disabled={resetMut.pending}
            onClick={() => resetMut.run("reset", undefined)}
          >
            {resetMut.pending ? t("drawer.submitting") : t("common.confirm")}
          </button>
        </footer>
      </div>
    </div>
  );
}
