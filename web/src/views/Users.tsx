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
              {t("users.backToWorkloads")}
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

  if (creating) {
    return (
      <UserCreatePage
        initial={editing}
        fleet={fleet}
        defaultWorkspace={workspace}
        onCancel={() => {
          setCreating(false);
          setEditing(null);
        }}
        onSaved={() => {
          setCreating(false);
          setEditing(null);
          list.reload();
        }}
      />
    );
  }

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

      {resetTarget ? (
        <ResetPasswordDrawer
          user={resetTarget}
          onClose={() => setResetTarget(null)}
        />
      ) : null}
    </div>
  );
}

/**
 * Full-page User create/edit flow aligned 1:1 with the DevBox WorkloadCreatePage
 * (`ve-create-page` / `ve-create-topbar` / `ve-create-section` / sticky footer).
 */
function UserCreatePage({
  initial,
  fleet,
  defaultWorkspace,
  onCancel,
  onSaved,
}: {
  initial: ManagedUser | null;
  fleet: ViewProps["fleet"];
  defaultWorkspace: string;
  onCancel: () => void;
  onSaved: () => void;
}) {
  const { t, tRole, locale } = useI18n();
  const zh = locale === "zh";
  const [mode, setMode] = useState<"form" | "json">("form");
  const [username, setUsername] = useState(initial?.username ?? "");
  const [displayName, setDisplayName] = useState(initial?.displayName ?? "");
  const [email, setEmail] = useState(initial?.email ?? "");
  const [role, setRole] = useState<ManagedUserRole>(
    initial?.role === "platform_admin" ? "platform_admin" : "user",
  );
  const [selectedWorkspaces, setSelectedWorkspaces] = useState<string[]>(() =>
    initial?.workspaces
      ? [...initial.workspaces]
      : defaultWorkspace
        ? [defaultWorkspace]
        : [],
  );
  const [customWorkspaces, setCustomWorkspaces] = useState("");
  const [password, setPassword] = useState("");
  const [jsonText, setJsonText] = useState("");
  const [formError, setFormError] = useState("");

  const availableWorkspaces = useMemo(
    () => fleet.allWorkspaces.map((w) => w.name),
    [fleet.allWorkspaces],
  );

  const resolvedWorkspaces = useMemo(() => {
    if (role === "platform_admin") return [];
    const extra = customWorkspaces
      .split(/[,\s]+/)
      .map((s) => s.trim())
      .filter(Boolean);
    return Array.from(new Set([...selectedWorkspaces, ...extra]));
  }, [role, selectedWorkspaces, customWorkspaces]);

  const toggleWorkspace = (ws: string) => {
    setSelectedWorkspaces((prev) =>
      prev.includes(ws) ? prev.filter((item) => item !== ws) : [...prev, ws],
    );
  };

  const buildPayload = () => {
    const cleanedUser = username.trim().toLowerCase();
    if (initial) {
      return {
        displayName: displayName.trim(),
        email: email.trim(),
        role,
        workspaces: resolvedWorkspaces,
        ...(password ? { password } : {}),
      };
    }
    return {
      username: cleanedUser,
      displayName: displayName.trim() || undefined,
      email: email.trim() || undefined,
      role,
      workspaces: resolvedWorkspaces,
      password,
    };
  };

  const switchToJSON = () => {
    const payload = buildPayload();
    setJsonText(JSON.stringify(payload, null, 2));
    setFormError("");
    setMode("json");
  };

  const saveMut = useMutation(
    async () => {
      if (mode === "json") {
        let parsed: Record<string, unknown>;
        try {
          parsed = JSON.parse(jsonText) as Record<string, unknown>;
        } catch (err) {
          throw new Error(
            zh
              ? `JSON 格式错误：${err instanceof Error ? err.message : String(err)}`
              : `Invalid JSON: ${err instanceof Error ? err.message : String(err)}`,
          );
        }
        if (initial) {
          return updateUser(initial.username, parsed);
        }
        const parsedUser = String(parsed.username ?? "").trim().toLowerCase();
        if (!parsedUser) {
          throw new Error(t("users.errUsernameRequired"));
        }
        return upsertUser({
          username: parsedUser,
          displayName: typeof parsed.displayName === "string" ? parsed.displayName : undefined,
          email: typeof parsed.email === "string" ? parsed.email : undefined,
          role: parsed.role === "platform_admin" ? "platform_admin" : "user",
          workspaces: Array.isArray(parsed.workspaces)
            ? parsed.workspaces.map(String).filter(Boolean)
            : [],
          password: typeof parsed.password === "string" ? parsed.password : "",
        });
      }

      const cleanedUser = username.trim().toLowerCase();
      if (!cleanedUser) {
        throw new Error(t("users.errUsernameRequired"));
      }
      if (!initial && password.length < 8) {
        throw new Error(t("users.errPasswordMin"));
      }
      if (initial && password && password.length < 8) {
        throw new Error(t("users.errPasswordMin"));
      }
      if (initial) {
        return updateUser(initial.username, {
          displayName: displayName.trim(),
          email: email.trim(),
          role,
          workspaces: resolvedWorkspaces,
          password: password || undefined,
        });
      }
      return upsertUser({
        username: cleanedUser,
        displayName: displayName.trim() || undefined,
        email: email.trim() || undefined,
        role,
        workspaces: resolvedWorkspaces,
        password,
      });
    },
    (saved) => {
      notify(t("users.savedToast", { name: saved.username }), "success");
      onSaved();
    },
  );

  const handleSubmit = () => {
    setFormError("");
    if (mode === "form") {
      if (!username.trim()) {
        setFormError(t("users.errUsernameRequired"));
        return;
      }
      if ((!initial || password) && password.length < 8) {
        setFormError(t("users.errPasswordMin"));
        return;
      }
    }
    saveMut.run("save", undefined);
  };

  const titleLabel = initial ? `${t("users.editTitle")} · ${initial.username}` : t("users.createTitle");
  const endpointLabel = initial ? `PATCH /v1/users/${initial.username}` : "POST /v1/users";

  return (
    <div className="ve-create-page">
      <div className="ve-create-topbar">
        <div className="row" style={{ gap: 12 }}>
          <button type="button" className="ve-create-back" onClick={onCancel}>
            <span aria-hidden="true">‹</span>
            <span>{titleLabel}</span>
          </button>
          <span className="ve-endpoint-pill mono">{endpointLabel}</span>
        </div>
        <div className="ve-mode-switch" role="tablist" aria-label="Creation mode">
          <button
            type="button"
            role="tab"
            aria-selected={mode === "form"}
            className={`ve-mode-btn ${mode === "form" ? "active" : ""}`.trim()}
            onClick={() => setMode("form")}
          >
            {t("drawer.modeForm")}
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={mode === "json"}
            className={`ve-mode-btn ${mode === "json" ? "active" : ""}`.trim()}
            onClick={switchToJSON}
          >
            API JSON
          </button>
        </div>
      </div>

      <div className="ve-create-scroll">
        <div className="ve-create-shell">
          {mode === "json" ? (
            <section className="ve-create-section">
              <div className="ve-create-section-head">
                <div>
                  <h3 className="ve-create-section-title">
                    {zh ? "kp-apiserver 用户管理 API JSON 请求体" : "kp-apiserver Users API JSON Payload"}
                  </h3>
                  <p className="ve-create-section-sub">{t("users.createSub")}</p>
                </div>
              </div>
              <textarea
                className="mono"
                rows={14}
                style={{ width: "100%", fontFamily: "var(--font-mono)" }}
                value={jsonText}
                spellCheck={false}
                onChange={(ev) => setJsonText(ev.target.value)}
              />
            </section>
          ) : (
            <>
              <section className="ve-create-section">
                <div className="ve-create-section-head">
                  <div>
                    <h3 className="ve-create-section-title">{t("users.basicSection")}</h3>
                    <p className="ve-create-section-sub">{t("users.createSub")}</p>
                  </div>
                </div>

                <div className="ve-form-row">
                  <div className="ve-form-label">
                    <span>{t("users.usernameLabel")}</span>
                    <span className="req-star">*</span>
                  </div>
                  <div className="ve-form-control">
                    <input
                      type="text"
                      className="ve-input-md mono"
                      placeholder="alice"
                      autoComplete="off"
                      spellCheck={false}
                      value={username}
                      disabled={Boolean(initial)}
                      onChange={(ev) => setUsername(ev.target.value)}
                    />
                    <span className="field-hint">{t("users.usernameHint")}</span>
                  </div>
                </div>

                <div className="ve-form-row">
                  <div className="ve-form-label">{t("common.displayName")}</div>
                  <div className="ve-form-control">
                    <input
                      type="text"
                      className="ve-input-md"
                      placeholder={zh ? "例如：张敏 / Alice" : "e.g. Alice Zhang"}
                      value={displayName}
                      onChange={(ev) => setDisplayName(ev.target.value)}
                    />
                  </div>
                </div>

                <div className="ve-form-row">
                  <div className="ve-form-label">{t("users.emailLabel")}</div>
                  <div className="ve-form-control">
                    <input
                      type="email"
                      className="ve-input-md"
                      placeholder="alice@example.com"
                      value={email}
                      onChange={(ev) => setEmail(ev.target.value)}
                    />
                  </div>
                </div>
              </section>

              <section className="ve-create-section">
                <h3 className="ve-create-section-title">{t("users.roleSection")}</h3>

                <div className="ve-form-row">
                  <div className="ve-form-label">
                    <span>{t("users.colRole")}</span>
                    <span className="req-star">*</span>
                  </div>
                  <div className="ve-form-control">
                    <div className="ve-pill-group">
                      <button
                        type="button"
                        className={`ve-pill-btn ${role === "user" ? "active" : ""}`.trim()}
                        onClick={() => setRole("user")}
                      >
                        <span>{tRole("user")}</span>
                        <span className="ve-pill-meta">user</span>
                      </button>
                      <button
                        type="button"
                        className={`ve-pill-btn ${role === "platform_admin" ? "active" : ""}`.trim()}
                        onClick={() => setRole("platform_admin")}
                      >
                        <span>{tRole("platform_admin")}</span>
                        <span className="ve-pill-meta">platform_admin</span>
                      </button>
                    </div>
                    <span className="field-hint">
                      {role === "platform_admin"
                        ? t("role.platform_admin.desc")
                        : t("role.user.desc")}
                    </span>
                  </div>
                </div>

                {role === "user" ? (
                  <div className="ve-form-row">
                    <div className="ve-form-label">{t("users.workspacesLabel")}</div>
                    <div className="ve-form-control stack" style={{ gap: 8 }}>
                      {availableWorkspaces.length > 0 ? (
                        <div className="ve-pill-group" style={{ flexWrap: "wrap" }}>
                          {availableWorkspaces.map((ws) => {
                            const active = selectedWorkspaces.includes(ws);
                            return (
                              <button
                                key={ws}
                                type="button"
                                className={`ve-pill-btn ${active ? "active" : ""}`.trim()}
                                onClick={() => toggleWorkspace(ws)}
                              >
                                <span className="mono">{ws}</span>
                              </button>
                            );
                          })}
                        </div>
                      ) : (
                        <input
                          type="text"
                          className="ve-input-wide mono"
                          placeholder="team-a, team-b"
                          value={customWorkspaces}
                          onChange={(ev) => setCustomWorkspaces(ev.target.value)}
                        />
                      )}
                      <span className="field-hint">{t("users.workspacesHint")}</span>
                    </div>
                  </div>
                ) : null}
              </section>

              <section className="ve-create-section">
                <h3 className="ve-create-section-title">{t("users.securitySection")}</h3>

                <div className="ve-form-row">
                  <div className="ve-form-label">
                    <span>{initial ? t("users.passwordOptionalLabel") : t("users.passwordLabel")}</span>
                    {!initial ? <span className="req-star">*</span> : null}
                  </div>
                  <div className="ve-form-control">
                    <input
                      type="password"
                      className="ve-input-md"
                      placeholder={t("users.passwordPlaceholder")}
                      autoComplete="new-password"
                      value={password}
                      onChange={(ev) => setPassword(ev.target.value)}
                    />
                  </div>
                </div>
              </section>
            </>
          )}

          {formError ? (
            <div className="field-hint error" role="alert" style={{ marginTop: 8 }}>
              {formError}
            </div>
          ) : null}
          {saveMut.error ? (
            <Notice kind="error" message={errorLine(saveMut.error)} />
          ) : null}
        </div>
      </div>

      <footer className="ve-create-footer">
        <div className="ve-create-summary">
          <span className="ve-summary-chip">
            <span className="faint">{t("auth.account")}:</span>{" "}
            <strong className="mono">{username.trim() || "—"}</strong>
          </span>
          <span className="ve-summary-chip">
            <span className="faint">{t("users.colRole")}:</span>{" "}
            <strong>{tRole(role)}</strong>
          </span>
          <span className="ve-summary-chip">
            <span className="faint">{t("users.colWorkspaces")}:</span>{" "}
            <strong>
              {role === "platform_admin"
                ? t("common.all")
                : resolvedWorkspaces.length > 0
                  ? resolvedWorkspaces.join(", ")
                  : "—"}
            </strong>
          </span>
        </div>
        <div className="row" style={{ gap: 10 }}>
          <button type="button" className="btn" disabled={saveMut.pending} onClick={onCancel}>
            {t("common.cancel")}
          </button>
          <button
            type="button"
            className="btn primary"
            disabled={saveMut.pending}
            onClick={handleSubmit}
          >
            {saveMut.pending
              ? t("drawer.submitting")
              : initial
                ? t("drawer.saveChanges")
                : t("drawer.submitCreate")}
          </button>
        </div>
      </footer>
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
