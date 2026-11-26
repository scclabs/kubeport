/**
 * Volcengine Machine Learning Platform (MLP) Global Config View (`全局配置`):
 *   - Dismissible soft-blue `ⓘ` capability notice banner
 *   - Stacked Volcengine Service Configuration Cards (`.ve-config-card`) with
 *     monochrome icon, bold service title, `已配置`/`未配置` status pill, header
 *     action buttons, and clean body / `EMPTY` state
 *   - Right-hand sticky Anchor TOC rail (`.ve-anchor-rail`) matching logged-in
 *     Volcengine MLP `/globalConfig`.
 */

import { useEffect, useMemo, useRef, useState } from "react";
import {
  authMethods,
  createKind,
  deleteKind,
  describe,
  isSession,
  listFleetKind,
  login,
  logout,
  ssoURL,
  storeKey,
  storedKey,
  subscribeKey,
  verifyToken,
  type AuthMethods,
  type VersionInfo,
} from "../api";
import { getPath, metaOf } from "../resources/definitions";
import { navigate } from "../router";
import { ssoFailure } from "../document";
import type { ViewProps } from "../viewprops";
import { Empty, Notice, PageHeader, Pill, SegmentedControl } from "../ui";
import { detectSystemTheme, useTheme, type ThemeMode } from "../theme";
import { useI18n, type LangMode } from "../i18n";
import { useExperimentalFeatures, type ExperimentalFeatureKey } from "../features";
import {
  isAccountExpired,
  markAccountInvalid,
  removeAccount,
  upsertAccount,
  useSavedAccounts,
  type SavedAccount,
} from "../accounts";
import { copyText, notify } from "../toast";
import { CloseIcon, CopyIcon, DocBookIcon, GearGlyph, NavBadge, TerminalIcon, resourceVisual } from "../icons";

const SSH_STORAGE = "kp.sshPublicKeys";

function storedSSHKeys(): string[] {
  try {
    const raw = localStorage.getItem(SSH_STORAGE);
    if (!raw) {
      return [];
    }
    const parsed: unknown = JSON.parse(raw);
    return Array.isArray(parsed) ? parsed.filter((k): k is string => typeof k === "string") : [];
  } catch {
    return [];
  }
}

function storeSSHKeys(keys: string[]): void {
  try {
    if (keys.length > 0) {
      localStorage.setItem(SSH_STORAGE, JSON.stringify(keys));
    } else {
      localStorage.removeItem(SSH_STORAGE);
    }
  } catch {
    /* storage unavailable */
  }
}

function isValidSSHKey(key: string): boolean {
  const parts = key.trim().split(/\s+/);
  if (parts.length < 2) {
    return false;
  }
  const [algorithm, blob] = parts as [string, string];
  return /^[A-Za-z0-9@._-]+$/.test(algorithm) && /^AAAA[0-9A-Za-z+/]+=*$/.test(blob);
}

function landingRoute(_version?: VersionInfo) {
  return { view: "overview" as const };
}

/** Focused standalone login form used when the console has no active session or adding another account. */
export function LoginPanel({
  fleet,
  onAuthenticated,
  showSavedAccounts = true,
  initialApiKey,
  initialUser,
  noticeMessage,
}: {
  fleet: ViewProps["fleet"];
  onAuthenticated?: () => void;
  showSavedAccounts?: boolean;
  initialApiKey?: string;
  initialUser?: string;
  noticeMessage?: string;
}) {
  const { t, tRole, locale } = useI18n();
  const zh = locale === "zh";
  const savedAccounts = useSavedAccounts();
  const [mode, setMode] = useState<"account" | "apikey">("account");
  const [user, setUser] = useState(initialUser ?? "");
  const [password, setPassword] = useState("");
  const [apiKey, setApiKey] = useState(() => (initialApiKey !== undefined ? initialApiKey : storedKey()));
  const [error, setError] = useState("");
  const [infoNote, setInfoNote] = useState(noticeMessage ?? "");
  const [busy, setBusy] = useState(false);
  const [checkingId, setCheckingId] = useState<string | null>(null);
  const [methods, setMethods] = useState<AuthMethods | null>(null);
  const [ssoErr] = useState(() => ssoFailure() ?? "");
  const passwordInputRef = useRef<HTMLInputElement | null>(null);
  const apiKeyInputRef = useRef<HTMLInputElement | null>(null);

  useEffect(() => {
    if (initialUser) {
      setUser(initialUser);
      setMode("account");
      window.setTimeout(() => passwordInputRef.current?.focus(), 0);
    }
  }, [initialUser]);

  useEffect(() => {
    if (noticeMessage) {
      setInfoNote(noticeMessage);
    }
  }, [noticeMessage]);

  useEffect(() => {
    let live = true;
    void authMethods().then((m) => {
      if (live) {
        setMethods(m);
        if (m && !m.password && !m.oidc) {
          setMode("apikey");
        }
      }
    });
    return () => {
      live = false;
    };
  }, []);

  const submitAccount = async () => {
    if (!user.trim() || !password) {
      setError(t("auth.enterAccountErr"));
      return;
    }
    setBusy(true);
    setError("");
    setInfoNote("");
    try {
      await login(user.trim(), password);
      setPassword("");
      if (onAuthenticated) {
        onAuthenticated();
      } else {
        navigate(landingRoute(fleet.version));
      }
    } catch (err) {
      const d = describe(err);
      setError(d.hint ? `${d.message} — ${d.hint}` : d.message);
    } finally {
      setBusy(false);
    }
  };

  const submitApiKey = () => {
    const trimmed = apiKey.trim();
    if (!trimmed) {
      return;
    }
    setError("");
    setInfoNote("");
    storeKey(trimmed);
    if (onAuthenticated) {
      onAuthenticated();
    } else {
      navigate(landingRoute(fleet.version));
    }
  };

  const promptRelogin = (account: SavedAccount) => {
    markAccountInvalid(account.id);
    setError("");
    if (account.kind === "apikey") {
      setMode("apikey");
      setApiKey("");
      setInfoNote(t("auth.apiKeyInvalidPrompt", { principal: account.principal }));
      window.setTimeout(() => apiKeyInputRef.current?.focus(), 0);
      return;
    }
    setMode("account");
    setUser(account.loginName || account.principal);
    setPassword("");
    setInfoNote(t("auth.sessionInvalidPrompt", { principal: account.principal }));
    window.setTimeout(() => passwordInputRef.current?.focus(), 0);
  };

  const pickSaved = async (account: SavedAccount) => {
    if (checkingId) return;
    if (account.invalid || isAccountExpired(account)) {
      promptRelogin(account);
      return;
    }
    setCheckingId(account.id);
    setError("");
    setInfoNote("");
    try {
      const verified = await verifyToken(account.token);
      if (!verified) {
        promptRelogin(account);
        return;
      }
      upsertAccount({
        ...account,
        principal: verified.principal || verified.user || account.principal,
        role: verified.platformAdmin ? "platform_admin" : "user",
        workspaces: verified.workspaces,
        invalid: false,
      });
      storeKey(account.token);
      notify(t("auth.switchedToast", { principal: account.principal }), "info");
      if (onAuthenticated) {
        onAuthenticated();
      } else {
        navigate(landingRoute(fleet.version));
      }
    } finally {
      setCheckingId(null);
    }
  };

  return (
    <div className="login-card">
      <div className="login-tabs" role="tablist">
        <button
          type="button"
          role="tab"
          aria-selected={mode === "account"}
          className={`login-tab ${mode === "account" ? "active" : ""}`.trim()}
          onClick={() => {
            setMode("account");
            setError("");
          }}
        >
          {t("auth.tabAccount")}
        </button>
        <button
          type="button"
          role="tab"
          aria-selected={mode === "apikey"}
          className={`login-tab ${mode === "apikey" ? "active" : ""}`.trim()}
          onClick={() => {
            setMode("apikey");
            setError("");
          }}
        >
          {t("auth.tabApiKey")}
        </button>
      </div>

      <div className="login-card-body stack" style={{ gap: 14 }}>
        {ssoErr ? (
          <Notice
            kind="error"
            message={(zh ? "单点登录失败：" : "Single sign-on failed: ") + ssoErr}
          />
        ) : null}
        {infoNote ? <Notice kind="warning" message={infoNote} /> : null}
        {error ? <Notice kind="error" message={error} /> : null}

        {mode === "account" ? (
          <>
            {methods && !methods.password ? null : (
              <div className="stack" style={{ gap: 12 }}>
                <div className="field">
                  <label htmlFor="login-page-user">{t("auth.account")}</label>
                  <input
                    id="login-page-user"
                    type="text"
                    placeholder="alice"
                    autoComplete="username"
                    spellCheck={false}
                    autoFocus
                    value={user}
                    onChange={(ev) => setUser(ev.target.value)}
                  />
                </div>
                <div className="field">
                  <label htmlFor="login-page-password">{t("auth.password")}</label>
                  <input
                    ref={passwordInputRef}
                    id="login-page-password"
                    type="password"
                    autoComplete="current-password"
                    value={password}
                    onChange={(ev) => setPassword(ev.target.value)}
                    onKeyDown={(ev) => {
                      if (ev.key === "Enter") {
                        void submitAccount();
                      }
                    }}
                  />
                </div>
                <button
                  type="button"
                  className="btn primary login-submit"
                  disabled={busy}
                  onClick={() => void submitAccount()}
                >
                  {busy ? t("auth.signingIn") : t("auth.signIn")}
                </button>
              </div>
            )}

            {methods?.oidc ? (
              <button
                type="button"
                className="btn login-submit"
                onClick={() => {
                  window.location.href = ssoURL;
                }}
              >
                {t("auth.ssoBtn")}
              </button>
            ) : null}

            <p className="muted settings-help" style={{ margin: 0 }}>
              {t("settings.signInHelp")}
            </p>
          </>
        ) : (
          <div className="stack" style={{ gap: 12 }}>
            <div className="field">
              <label htmlFor="login-page-apikey">{t("settings.apiKeyLabel")}</label>
              <input
                ref={apiKeyInputRef}
                id="login-page-apikey"
                type="password"
                placeholder="kp_sk_…"
                autoComplete="off"
                spellCheck={false}
                autoFocus
                value={apiKey}
                onChange={(ev) => setApiKey(ev.target.value)}
                onKeyDown={(ev) => {
                  if (ev.key === "Enter") {
                    submitApiKey();
                  }
                }}
              />
            </div>
            <button
              type="button"
              className="btn primary login-submit"
              disabled={!apiKey.trim()}
              onClick={submitApiKey}
            >
              {t("auth.signIn")}
            </button>
            <p className="muted settings-help" style={{ margin: 0 }}>
              {t("settings.apiKeyHelp")}
            </p>
          </div>
        )}

        {showSavedAccounts && savedAccounts.length > 0 ? (
          <div className="login-saved-section">
            <div className="login-saved-title">{t("auth.savedAccounts")}</div>
            <div className="login-saved-list">
              {savedAccounts.map((acc) => {
                const needsRelogin = acc.invalid || isAccountExpired(acc);
                const checking = checkingId === acc.id;
                return (
                  <div key={acc.id} className="account-item-row">
                    <button
                      type="button"
                      className="account-item-btn"
                      disabled={Boolean(checkingId)}
                      onClick={() => void pickSaved(acc)}
                    >
                      <span className="avatar-circle" aria-hidden="true">
                        {(acc.principal.charAt(0) || "K").toUpperCase()}
                      </span>
                      <span className="account-item-copy">
                        <span className="account-item-name">
                          {acc.principal}
                          {checking ? " …" : ""}
                        </span>
                        <span className="account-item-meta">
                          {acc.role ? (
                            <span className={`role-pill role-${acc.role}`}>{tRole(acc.role)}</span>
                          ) : null}
                          {needsRelogin ? (
                            <span className="account-expired-tag">{t("auth.expiredShort")}</span>
                          ) : null}
                        </span>
                      </span>
                    </button>
                    <button
                      type="button"
                      className="account-remove-btn"
                      title={t("auth.removeSaved")}
                      aria-label={t("auth.removeSaved")}
                      onClick={() => {
                        removeAccount(acc.id);
                        notify(t("auth.removedToast", { principal: acc.principal }), "info");
                      }}
                    >
                      <CloseIcon />
                    </button>
                  </div>
                );
              })}
            </div>
          </div>
        ) : null}
      </div>
    </div>
  );
}

export function SettingsView({ fleet, workspace, embedded }: ViewProps & { embedded?: boolean }) {
  const { t } = useI18n();
  const [bannerOpen, setBannerOpen] = useState(true);
  const [activeAnchor, setActiveAnchor] = useState("cfg-signin");

  useEffect(() => {
    if (!embedded) {
      fleet.shell.setStatusText(
        `${t("settings.title")} · ${fleet.whoami?.user || fleet.whoami?.principal || t("shell.notSignedIn")}`,
      );
    }
  }, [embedded, fleet.whoami?.user, fleet.whoami?.principal, fleet.shell, t]);

  if (embedded) {
    return (
      <div className="detail-grid">
        <div className="stack">
          <SignInCard id="cfg-signin" fleet={fleet} />
          <APIKeyCard id="cfg-apikey" fleet={fleet} />
        </div>
        <div className="stack">
          <PreferencesCard id="cfg-prefs" />
          <APIServerCard id="cfg-gateway" fleet={fleet} />
        </div>
      </div>
    );
  }

  const anchors = [
    { id: "cfg-signin", label: t("settings.signInCard") },
    { id: "cfg-apikey", label: t("settings.apiKeyCard") },
    { id: "cfg-ssh", label: t("settings.sshCard") },
    { id: "cfg-prefs", label: t("settings.prefsCard") },
    { id: "cfg-experimental", label: t("settings.expCard") },
    { id: "cfg-gateway", label: t("settings.gatewayCard") },
    { id: "cfg-caps", label: t("settings.capCard") },
    { id: "cfg-cli", label: t("settings.cliCard") },
  ];

  const jumpTo = (id: string) => {
    setActiveAnchor(id);
    const el = document.getElementById(id);
    el?.scrollIntoView({ behavior: "smooth", block: "start" });
  };

  return (
    <div className="pane-scroll">
      <PageHeader
        title={t("settings.title")}
        extra={
          <span className="ve-doc-link" style={{ cursor: "default" }}>
            <DocBookIcon />
            <span>{t("layer.l1Short")}</span>
          </span>
        }
      />

      <div className="ve-page-body stack" style={{ gap: 16 }}>
        {bannerOpen ? (
          <Notice
            kind="info"
            message={t("settings.globalBanner")}
            onDismiss={() => setBannerOpen(false)}
          />
        ) : null}

        <div className="ve-global-config-layout">
          <div className="stack" style={{ gap: 16 }}>
            <SignInCard id="cfg-signin" fleet={fleet} />
            <APIKeyCard id="cfg-apikey" fleet={fleet} />
            <SSHKeyCard id="cfg-ssh" fleet={fleet} workspace={workspace} />
            <PreferencesCard id="cfg-prefs" />
            <ExperimentalFeaturesCard id="cfg-experimental" />
            <APIServerCard id="cfg-gateway" fleet={fleet} />
            <PlatformCapabilitiesCard id="cfg-caps" fleet={fleet} />
            <CLICard id="cfg-cli" />
          </div>

          <nav className="ve-anchor-rail" aria-label={t("settings.title")}>
            {anchors.map((a) => (
              <button
                key={a.id}
                type="button"
                className={`ve-anchor-item ${activeAnchor === a.id ? "active" : ""}`.trim()}
                onClick={() => jumpTo(a.id)}
              >
                {a.label}
              </button>
            ))}
          </nav>
        </div>
      </div>
    </div>
  );
}

function ConfigCardHeader({
  visualId,
  title,
  configured,
  statusLabel,
  actions,
}: {
  visualId: string;
  title: string;
  configured?: boolean;
  statusLabel?: string;
  actions?: React.ReactNode;
}) {
  const { t } = useI18n();
  const { color, glyph } = resourceVisual(visualId);
  const badgeText =
    statusLabel ??
    (configured === undefined
      ? undefined
      : configured
        ? t("settings.configured")
        : t("settings.notConfigured"));
  return (
    <div className="ve-config-card-head">
      <div className="ve-config-card-title-group">
        <NavBadge color={color}>{glyph}</NavBadge>
        <span className="ve-config-card-title">{title}</span>
        {badgeText ? (
          <Pill label={badgeText} tone={configured ? "ready" : ""} />
        ) : null}
      </div>
      {actions ? <div className="row" style={{ gap: 8 }}>{actions}</div> : null}
    </div>
  );
}

function PreferencesCard({ id }: { id: string }) {
  const [theme, setTheme] = useTheme();
  const { langMode, systemLocale, setLangMode, t } = useI18n();
  const osTheme = detectSystemTheme();

  return (
    <section id={id} className="ve-config-card">
      <ConfigCardHeader
        visualId="settings"
        title={t("settings.prefsCard")}
        configured
      />
      <div className="ve-config-card-body">
        <div className="form-grid" style={{ alignItems: "start" }}>
          <div className="field">
            <label>{t("theme.label")}</label>
            <div>
              <SegmentedControl<ThemeMode>
                value={theme}
                onChange={(next) => {
                  setTheme(next);
                  const label =
                    next === "system" ? t("theme.system") : next === "dark" ? t("theme.dark") : t("theme.light");
                  notify(t("theme.toast", { mode: label }), "info");
                }}
                ariaLabel={t("theme.label")}
                options={[
                  { id: "system", label: t("theme.system") },
                  { id: "light", label: t("theme.light") },
                  { id: "dark", label: t("theme.dark") },
                ]}
              />
            </div>
            <p className="muted settings-help">
              {t("settings.themeHelp")} ({osTheme === "dark" ? t("theme.dark") : t("theme.light")})
            </p>
          </div>

          <div className="field">
            <label>{t("lang.label")}</label>
            <div>
              <SegmentedControl<LangMode>
                value={langMode}
                onChange={(next) => {
                  setLangMode(next);
                  const label =
                    next === "auto" ? t("lang.autoLong") : next === "zh" ? t("lang.zh") : t("lang.en");
                  notify(t("lang.toast", { mode: label }), "info");
                }}
                ariaLabel={t("lang.label")}
                options={[
                  { id: "auto", label: t("lang.autoLong") },
                  { id: "zh", label: t("lang.zh") },
                  { id: "en", label: t("lang.en") },
                ]}
              />
            </div>
            <p className="muted settings-help">
              {t("settings.langHelp", { detected: systemLocale === "zh" ? "中文" : "English" })}
            </p>
          </div>
        </div>
      </div>
    </section>
  );
}

function ExperimentalFeaturesCard({ id }: { id: string }) {
  const { t } = useI18n();
  const [features, setFeature] = useExperimentalFeatures();
  const enabledCount = (features.rljobs ? 1 : 0) + (features.sandboxes ? 1 : 0);

  const items: Array<{
    key: ExperimentalFeatureKey;
    title: string;
    desc: string;
  }> = [
    {
      key: "rljobs",
      title: t("settings.expRlTitle"),
      desc: t("settings.expRlDesc"),
    },
    {
      key: "sandboxes",
      title: t("settings.expSandboxTitle"),
      desc: t("settings.expSandboxDesc"),
    },
  ];

  const toggle = (item: { key: ExperimentalFeatureKey; title: string }) => {
    const next = !features[item.key];
    setFeature(item.key, next);
    notify(
      next
        ? t("settings.expEnabledToast", { name: item.title })
        : t("settings.expDisabledToast", { name: item.title }),
      "info",
    );
  };

  return (
    <section id={id} className="ve-config-card">
      <ConfigCardHeader
        visualId="experiments"
        title={t("settings.expCard")}
        configured={enabledCount > 0}
        statusLabel={
          enabledCount > 0
            ? t("settings.expEnabledCount", { n: enabledCount })
            : t("settings.expNoneEnabled")
        }
      />
      <div className="ve-config-card-body stack" style={{ gap: 12 }}>
        <p className="muted settings-help" style={{ marginTop: 0 }}>
          {t("settings.expDesc")}
        </p>
        <div className="ve-exp-list">
          {items.map((item) => {
            const on = features[item.key];
            return (
              <div key={item.key} className="ve-exp-row">
                <div className="ve-exp-copy">
                  <div className="ve-exp-title-line">
                    <span className="ve-exp-title">{item.title}</span>
                    <span className="nav-experimental-tag">{t("nav.experimental")}</span>
                  </div>
                  <p className="muted ve-exp-desc">{item.desc}</p>
                </div>
                <button
                  type="button"
                  role="switch"
                  aria-checked={on}
                  aria-label={item.title}
                  className={`ve-toggle-switch ${on ? "is-on" : ""}`.trim()}
                  onClick={() => toggle(item)}
                >
                  <span className="ve-toggle-thumb" />
                </button>
              </div>
            );
          })}
        </div>
      </div>
    </section>
  );
}

function SignInCard({ id, fleet }: { id: string; fleet: ViewProps["fleet"] }) {
  const { t, locale } = useI18n();
  const zh = locale === "zh";
  const [user, setUser] = useState("");
  const [password, setPassword] = useState("");
  const [session, setSession] = useState<{ expiresAt: string; principal: string } | null>(null);
  const [hasSession, setHasSession] = useState<boolean>(() => isSession());
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [methods, setMethods] = useState<AuthMethods | null>(null);
  const [ssoErr] = useState(() => ssoFailure() ?? "");

  useEffect(() => {
    let live = true;
    void authMethods().then((m) => {
      if (live) {
        setMethods(m);
      }
    });
    return () => {
      live = false;
    };
  }, []);

  useEffect(
    () =>
      subscribeKey(() => {
        const active = isSession();
        setHasSession(active);
        if (!active) {
          setSession(null);
        }
      }),
    [],
  );

  const submit = async () => {
    if (!user.trim() || !password) {
      setError(t("auth.enterAccountErr"));
      return;
    }
    setBusy(true);
    setError("");
    try {
      const sess = await login(user.trim(), password);
      setSession({ expiresAt: sess.expiresAt, principal: sess.principal });
      setHasSession(true);
      setPassword("");
      navigate(landingRoute(fleet.version));
    } catch (err) {
      const d = describe(err);
      setError(d.hint ? `${d.message} — ${d.hint}` : d.message);
    } finally {
      setBusy(false);
    }
  };

  const signOut = async () => {
    await logout();
    setSession(null);
    setHasSession(false);
  };

  const verifiedPrincipal = session?.principal ?? fleet.whoami?.principal ?? fleet.whoami?.user;
  const signedIn = Boolean(verifiedPrincipal);

  return (
    <section id={id} className="ve-config-card">
      <ConfigCardHeader
        visualId="tenants"
        title={t("settings.signInCard")}
        configured={signedIn}
        actions={
          signedIn && hasSession ? (
            <>
              <button className="btn btn-sm" onClick={() => void signOut()}>
                {t("auth.signOut")}
              </button>
              <button className="btn primary btn-sm" onClick={() => navigate(landingRoute(fleet.version))}>
                {t("auth.openConsole")}
              </button>
            </>
          ) : methods?.oidc ? (
            <button
              className="btn primary btn-sm"
              onClick={() => {
                window.location.href = ssoURL;
              }}
            >
              {t("auth.ssoBtn")}
            </button>
          ) : null
        }
      />
      <div className="ve-config-card-body stack" style={{ gap: 12 }}>
        {ssoErr ? (
          <Notice
            kind="error"
            message={(zh ? "单点登录失败：" : "Single sign-on failed: ") + ssoErr}
          />
        ) : null}

        {methods && !methods.password ? null : (
          <div className="form-grid" style={{ maxWidth: 680 }}>
            <div className="field">
              <label htmlFor="login-user">{t("auth.account")}</label>
              <input
                id="login-user"
                type="text"
                placeholder="alice"
                autoComplete="username"
                spellCheck={false}
                value={user}
                onChange={(ev) => setUser(ev.target.value)}
              />
            </div>
            <div className="field">
              <label htmlFor="login-password">{t("auth.password")}</label>
              <input
                id="login-password"
                type="password"
                autoComplete="current-password"
                value={password}
                onChange={(ev) => setPassword(ev.target.value)}
                onKeyDown={(ev) => {
                  if (ev.key === "Enter") {
                    void submit();
                  }
                }}
              />
            </div>
            <div className="form-action">
              <button className="btn primary" disabled={busy} onClick={() => void submit()}>
                {busy ? t("auth.signingIn") : t("auth.signIn")}
              </button>
            </div>
          </div>
        )}

        {error ? (
          <Notice kind="error" message={(zh ? "登录失败：" : "Sign-in failed: ") + error} />
        ) : null}

        {hasSession && fleet.authRejected ? (
          <div className="row">
            <Pill label={t("auth.expiredBadge")} tone="degraded" />
            <button className="btn btn-sm" onClick={() => void signOut()}>
              {t("auth.clearExpired")}
            </button>
          </div>
        ) : verifiedPrincipal ? (
          <div className="row">
            <Pill label={t("auth.signedInAs", { principal: verifiedPrincipal })} tone="ready" />
            {session?.expiresAt ? (
              <span className="mono muted" style={{ fontSize: 12 }}>
                {zh ? `过期时间 ${session.expiresAt}` : `expires ${session.expiresAt}`}
              </span>
            ) : null}
          </div>
        ) : null}

        <p className="muted settings-help" style={{ marginTop: 0 }}>
          {t("settings.signInHelp")}
        </p>
      </div>
    </section>
  );
}

function APIKeyCard({ id, fleet }: { id: string; fleet: ViewProps["fleet"] }) {
  const { t } = useI18n();
  const [value, setValue] = useState(() => storedKey());
  const [saved, setSaved] = useState<"none" | "stored" | "cleared">("none");

  useEffect(
    () =>
      subscribeKey(() => {
        setValue(storedKey());
      }),
    [],
  );

  const save = (next: string) => {
    const trimmed = next.trim();
    setValue(trimmed);
    storeKey(trimmed);
    setSaved(trimmed ? "stored" : "cleared");
    if (trimmed) {
      navigate(landingRoute(fleet.version));
    }
  };

  const clear = async () => {
    setValue("");
    await logout();
    setSaved("cleared");
  };

  return (
    <section id={id} className="ve-config-card">
      <ConfigCardHeader
        visualId="sshkeys"
        title={t("settings.apiKeyCard")}
        configured={Boolean(value)}
        actions={
          <>
            {value ? (
              <button className="btn btn-sm" onClick={() => void clear()}>
                {t("common.clear")}
              </button>
            ) : null}
            <button className="btn primary btn-sm" onClick={() => save(value)}>
              {t("common.save")}
            </button>
          </>
        }
      />
      <div className="ve-config-card-body stack" style={{ gap: 10 }}>
        <div className="field" style={{ maxWidth: 520 }}>
          <label htmlFor="api-key">{t("settings.apiKeyLabel")}</label>
          <input
            id="api-key"
            type="password"
            placeholder="kp_sk_…"
            aria-label={t("settings.apiKeyLabel")}
            value={value}
            autoComplete="off"
            spellCheck={false}
            onChange={(ev) => setValue(ev.target.value)}
            onKeyDown={(ev) => {
              if (ev.key === "Enter") {
                save(value);
              }
            }}
          />
        </div>
        {saved === "stored" ? (
          <div>
            <Pill label={t("settings.apiKeyStored")} tone="ready" />
          </div>
        ) : saved === "cleared" ? (
          <div>
            <Pill label={t("settings.apiKeyCleared")} tone="degraded" />
          </div>
        ) : null}
        <p className="muted settings-help" style={{ marginTop: 0 }}>
          {t("settings.apiKeyHelp")}
        </p>
      </div>
    </section>
  );
}

interface RemoteSSHKey {
  cluster: string;
  region?: string;
  name: string;
  owner: string;
  type: string;
  publicKey: string;
  comment: string;
  fingerprint: string;
}

function SSHKeyCard({
  id,
  fleet,
  workspace,
}: {
  id: string;
  fleet: ViewProps["fleet"];
  workspace: string;
}) {
  const { t, locale } = useI18n();
  const zh = locale === "zh";
  const clusterOptions = useMemo(() => fleet.clusters ?? [], [fleet.clusters]);
  const clusterReady = Boolean(fleet.cluster && workspace);
  const wsRole = workspace ? fleet.whoami?.workspaceRoles?.[workspace]?.toLowerCase() : undefined;
  const canEditRemote =
    !clusterReady || fleet.capabilities.isPlatformAdmin || (wsRole !== "viewer" && Boolean(workspace));

  const [keys, setKeys] = useState<string[]>(() => storedSSHKeys());
  const [remoteKeys, setRemoteKeys] = useState<RemoteSSHKey[]>([]);
  const [loadingRemote, setLoadingRemote] = useState(false);
  const [busy, setBusy] = useState(false);
  const [refreshTick, setRefreshTick] = useState(0);
  const [targetCluster, setTargetCluster] = useState<string>(() =>
    clusterOptions.length > 1 ? "__all__" : clusterOptions[0]?.name || "",
  );
  const [draft, setDraft] = useState("");
  const [error, setError] = useState("");

  useEffect(() => {
    if (clusterOptions.length > 1 && !targetCluster) {
      setTargetCluster("__all__");
    } else if (clusterOptions.length === 1 && (!targetCluster || targetCluster === "__all__")) {
      setTargetCluster(clusterOptions[0].name);
    }
  }, [clusterOptions, targetCluster]);

  useEffect(() => {
    const sync = (ev: StorageEvent) => {
      if (ev.key === SSH_STORAGE) {
        setKeys(storedSSHKeys());
      }
    };
    window.addEventListener("storage", sync);
    return () => window.removeEventListener("storage", sync);
  }, []);

  useEffect(() => {
    if (!clusterReady) {
      setRemoteKeys([]);
      setLoadingRemote(false);
      return;
    }
    let live = true;
    setLoadingRemote(true);
    listFleetKind("sshkeys", { workspace })
      .then((res) => {
        if (!live) return;
        const parsed: RemoteSSHKey[] = (res.items ?? []).map((entry) => {
          const item = entry.object;
          const m = metaOf(item);
          return {
            cluster: entry.cluster,
            region: entry.region,
            name: m.name,
            owner: String(getPath(item, "spec.owner") ?? ""),
            type: String(getPath(item, "spec.type") ?? ""),
            publicKey: String(getPath(item, "spec.publicKey") ?? ""),
            comment: String(getPath(item, "spec.comment") ?? ""),
            fingerprint: String(getPath(item, "status.fingerprint") ?? ""),
          };
        });
        setRemoteKeys(parsed);
        setError("");
      })
      .catch((err) => {
        if (!live) return;
        setError(err instanceof Error ? err.message : String(err));
      })
      .finally(() => {
        if (live) setLoadingRemote(false);
      });
    return () => {
      live = false;
    };
  }, [clusterReady, workspace, refreshTick]);

  const add = async () => {
    const key = draft.trim();
    if (!isValidSSHKey(key)) {
      setError(
        zh
          ? "OpenSSH 公钥格式应为 `<算法> AAAA… [备注]`，请从 `~/.ssh/id_<algo>.pub` 复制完整一行。"
          : "An OpenSSH public key looks like `<type> AAAA… you@host` — paste the whole line from `cat ~/.ssh/id_<algo>.pub`.",
      );
      return;
    }
    setError("");
    if (clusterReady) {
      const parts = key.split(/\s+/);
      const comment = parts.slice(2).join(" ");
      const cleanPrefix =
        (comment || "key")
          .toLowerCase()
          .replace(/[^a-z0-9-]+/g, "-")
          .replace(/^-+|-+$/g, "")
          .slice(0, 40) || "key";
      const suffix = Date.now().toString(36);
      const crName = `ssh-${cleanPrefix}-${suffix}`.slice(0, 63).replace(/-+$/g, "");
      const needsExplicitOwner =
        fleet.capabilities.isPlatformAdmin || wsRole === "admin" || wsRole === "owner";
      const payload: Record<string, unknown> = {
        name: crName,
        publicKey: key,
        ...(comment ? { comment } : {}),
        ...(needsExplicitOwner
          ? { owner: fleet.whoami?.user || fleet.whoami?.principal || "admin" }
          : {}),
      };
      const targets =
        targetCluster === "__all__" && clusterOptions.length > 0
          ? clusterOptions.map((c) => c.name)
          : targetCluster && targetCluster !== "__all__"
            ? [targetCluster]
            : [""];
      setBusy(true);
      try {
        const results = await Promise.allSettled(
          targets.map((cl) => createKind("sshkeys", payload, workspace, cl || undefined)),
        );
        const errs: string[] = [];
        let okCount = 0;
        results.forEach((res, idx) => {
          if (res.status === "fulfilled") {
            okCount++;
          } else {
            const label = targets[idx] || "default";
            errs.push(`${label}: ${res.reason instanceof Error ? res.reason.message : String(res.reason)}`);
          }
        });
        if (okCount > 0) {
          setDraft("");
          setRefreshTick((n) => n + 1);
          notify(
            zh ? `已创建 SSH 公钥 ${crName}` : `Created SSH key ${crName}`,
            errs.length > 0 ? "info" : "success",
          );
        }
        if (errs.length > 0) {
          setError(errs.join(" · "));
        }
      } catch (err) {
        setError(err instanceof Error ? err.message : String(err));
      } finally {
        setBusy(false);
      }
      return;
    }

    const next = keys.includes(key) ? keys : [...keys, key];
    setKeys(next);
    storeSSHKeys(next);
    setDraft("");
  };

  const removeRemote = async (crName: string, cluster?: string) => {
    if (!workspace) return;
    setError("");
    setBusy(true);
    try {
      await deleteKind("sshkeys", crName, workspace, cluster || undefined);
      setRefreshTick((n) => n + 1);
      notify(
        zh ? `已移除 SSH 公钥 ${crName}` : `Removed SSH key ${crName}`,
        "info",
      );
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  };

  const remove = (key: string) => {
    const next = keys.filter((k) => k !== key);
    setKeys(next);
    storeSSHKeys(next);
  };

  const stanza = JSON.stringify(
    { spec: { members: [{ name: "<username>", role: "member", sshPublicKeys: keys }] } },
    null,
    2,
  );
  const configured = clusterReady ? remoteKeys.length > 0 : keys.length > 0;

  return (
    <section id={id} className="ve-config-card">
      <ConfigCardHeader
        visualId="gateway"
        title={t("settings.sshCard")}
        configured={configured}
        actions={
          <button
            type="button"
            className="btn primary btn-sm"
            disabled={busy || !canEditRemote}
            onClick={() => {
              void add();
            }}
          >
            {busy ? (zh ? "提交中…" : "Saving…") : t("settings.sshAddBtn")}
          </button>
        }
      />
      <div className="ve-config-card-body stack" style={{ gap: 12 }}>
        {clusterReady && clusterOptions.length > 1 ? (
          <div className="field">
            <label htmlFor="ssh-cluster">{zh ? "下发目标集群" : "Target cluster"}</label>
            <select
              id="ssh-cluster"
              value={targetCluster}
              disabled={busy || !canEditRemote}
              onChange={(ev) => setTargetCluster(ev.target.value)}
            >
              <option value="__all__">
                {zh
                  ? `全部启用集群 (${clusterOptions.length})`
                  : `All enabled clusters (${clusterOptions.length})`}
              </option>
              {clusterOptions.map((c) => (
                <option key={c.name} value={c.name}>
                  {c.region ? `[${c.region}] ` : ""}
                  {c.displayName ? `${c.displayName} (${c.name})` : c.name}
                </option>
              ))}
            </select>
          </div>
        ) : null}
        <div className="field">
          <label htmlFor="ssh-key">{t("settings.sshAddLabel")}</label>
          <input
            id="ssh-key"
            type="text"
            placeholder="ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAA… you@laptop"
            aria-label={t("settings.sshCard")}
            value={draft}
            disabled={busy || !canEditRemote}
            autoComplete="off"
            spellCheck={false}
            onChange={(ev) => setDraft(ev.target.value)}
            onKeyDown={(ev) => {
              if (ev.key === "Enter" && canEditRemote && !busy) {
                void add();
              }
            }}
          />
          {error ? (
            <div className="mono" style={{ color: "var(--warning-deep)" }}>
              {error}
            </div>
          ) : null}
        </div>

        {clusterReady ? (
          loadingRemote && remoteKeys.length === 0 ? (
            <div className="muted">{zh ? "正在加载工作空间 SSH 公钥…" : "Loading workspace SSH keys…"}</div>
          ) : remoteKeys.length > 0 ? (
            <>
              <div className="ve-table-box">
                <table className="mac-table">
                  <thead>
                    <tr>
                      <th>{t("common.name")}</th>
                      <th>{zh ? "所属集群" : "Cluster"}</th>
                      <th>{zh ? "所属账号" : "Owner"}</th>
                      <th>{zh ? "公钥" : "SSH Key"}</th>
                      <th className="ve-col-actions">{t("common.actions")}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {remoteKeys.map((item) => {
                      const pub = item.publicKey.trim();
                      const parts = pub.split(/\s+/);
                      const algo = item.type || parts[0] || "ssh";
                      return (
                        <tr key={`${item.cluster}/${item.name}`}>
                          <td className="mono">{item.name}</td>
                          <td className="mono">{item.cluster || "—"}</td>
                          <td className="mono">{item.owner || "—"}</td>
                          <td className="mono">
                            {algo} …{pub.slice(-24)}
                            {item.comment ? <span className="muted"> ({item.comment})</span> : null}
                          </td>
                          <td className="ve-col-actions">
                            <button
                              type="button"
                              className="ve-link-action danger"
                              disabled={busy || !canEditRemote}
                              onClick={() => {
                                void removeRemote(item.name, item.cluster);
                              }}
                            >
                              {t("settings.sshRemoveBtn")}
                            </button>
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
              <p className="muted settings-help" style={{ marginTop: 0 }}>
                {zh
                  ? `已同步至工作空间「${workspace}」的 SSHKey 资源，将自动注入开发机与网关 authorized_keys。`
                  : `Synced with SSHKey resources in workspace "${workspace}" for DevBox & gateway authorized_keys.`}
              </p>
            </>
          ) : (
            <Empty flat title={t("empty.noData")} body={t("settings.sshEmpty")} />
          )
        ) : keys.length > 0 ? (
          <>
            <div className="ve-table-box">
              <table className="mac-table">
                <thead>
                  <tr>
                    <th>{zh ? "公钥" : "SSH Key"}</th>
                    <th className="ve-col-actions">{t("common.actions")}</th>
                  </tr>
                </thead>
                <tbody>
                  {keys.map((key) => {
                    const parts = key.split(/\s+/);
                    return (
                      <tr key={key}>
                        <td className="mono">
                          {parts[0]} …{key.slice(-28)}
                          {parts[2] ? <span className="muted"> ({parts[2]})</span> : null}
                        </td>
                        <td className="ve-col-actions">
                          <button
                            type="button"
                            className="ve-link-action danger"
                            onClick={() => remove(key)}
                          >
                            {t("settings.sshRemoveBtn")}
                          </button>
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
            <p className="muted settings-help" style={{ marginTop: 0 }}>
              {t("settings.sshFootnote", { ws: workspace || "—" })}
            </p>
            <pre className="mono code-block">{stanza}</pre>
          </>
        ) : (
          <Empty flat title={t("empty.noData")} body={t("settings.sshEmpty")} />
        )}
      </div>
    </section>
  );
}

function APIServerCard({ id, fleet }: { id: string; fleet: ViewProps["fleet"] }) {
  const { t, tRole, locale } = useI18n();
  const zh = locale === "zh";
  const { version, error, whoami, authRejected, cluster: localCluster, capabilities } = fleet;
  const clusterLabel = localCluster
    ? localCluster.displayName
      ? `${localCluster.displayName} (${localCluster.name})`
      : localCluster.name
    : version?.cluster ?? "local";

  const roleTone = capabilities.isPlatformAdmin ? "live" : "";
  const wsList = capabilities.isPlatformAdmin
    ? t("settings.allScope")
    : (whoami?.workspaces?.length ?? 0) > 0
      ? whoami!.workspaces!.join(", ")
      : fleet.workspaces.length > 0
        ? fleet.workspaces.join(", ")
        : "—";

  return (
    <section id={id} className="ve-config-card">
      <ConfigCardHeader
        visualId="resourcepools"
        title={t("settings.gatewayCard")}
        configured={Boolean(version && !authRejected)}
        statusLabel={version ? t("layer.l1Short") : t("settings.gwNotReached")}
      />
      <div className="ve-config-card-body">
        {error && !version ? (
          <APIServerError message={error} />
        ) : version ? (
          <div className="kv-grid">
            <div className="kv-item">
              <span className="kv-label">{t("settings.gwCluster")}</span>
              <span className="kv-value mono">{clusterLabel}</span>
            </div>
            <div className="kv-item">
              <span className="kv-label">{t("settings.gwVersion")}</span>
              <span className="kv-value mono">{version.version ?? "—"}</span>
            </div>
            {localCluster?.kubernetesVersion ? (
              <div className="kv-item">
                <span className="kv-label">{zh ? "Kubernetes 版本" : "Kubernetes"}</span>
                <span className="kv-value mono">{localCluster.kubernetesVersion}</span>
              </div>
            ) : null}
            {localCluster?.region ? (
              <div className="kv-item">
                <span className="kv-label">{zh ? "地域" : "Region"}</span>
                <span className="kv-value mono">{localCluster.region}</span>
              </div>
            ) : null}
            <div className="kv-item">
              <span className="kv-label">{t("settings.gwSession")}</span>
              <span className="kv-value mono">
                {whoami ? whoami.principal || whoami.user || "authenticated" : t("settings.gwSignInReq")}
              </span>
            </div>
            {whoami ? (
              <>
                <div className="kv-item">
                  <span className="kv-label">{t("settings.roleLabel")}</span>
                  <span className="kv-value">
                    <Pill label={tRole(capabilities.role)} tone={roleTone} />
                  </span>
                </div>
                <div className="kv-item">
                  <span className="kv-label">{t("settings.wsScope")}</span>
                  <span className="kv-value mono" title={wsList}>
                    {wsList}
                  </span>
                </div>
              </>
            ) : null}
          </div>
        ) : (
          <p className="muted settings-help" style={{ marginTop: 0 }}>
            {t("settings.gwNotReachedHelp")}
          </p>
        )}
      </div>
    </section>
  );
}

function PlatformCapabilitiesCard({ id }: { id: string; fleet?: ViewProps["fleet"] }) {
  const { t } = useI18n();
  const rows: Array<{
    label: string;
    badge: string;
    tone?: "ready" | "live" | "degraded";
  }> = [
    {
      label: t("settings.capRow1"),
      badge: t("settings.capActive"),
      tone: "ready",
    },
    {
      label: t("settings.capRow2"),
      badge: t("settings.capActive"),
      tone: "ready",
    },
    {
      label: t("settings.capRow4"),
      badge: t("settings.capActive"),
      tone: "ready",
    },
    {
      label: t("settings.capRow5"),
      badge: t("settings.capEdge"),
      tone: "live",
    },
    {
      label: t("settings.capRow6"),
      badge: t("settings.capL3"),
      tone: "live",
    },
  ];

  return (
    <section id={id} className="ve-config-card">
      <ConfigCardHeader
        visualId="overview"
        title={t("settings.capCard")}
        configured
        statusLabel={t("layer.l1Short")}
      />
      <div className="ve-config-card-body">
        <div className="cap-matrix">
          {rows.map((r) => (
            <div key={r.label} className="cap-row">
              <span className="cap-label">{r.label}</span>
              <Pill label={r.badge} tone={r.tone} />
            </div>
          ))}
        </div>
      </div>
    </section>
  );
}

function CLICard({ id }: { id: string }) {
  const { t, locale } = useI18n();
  const zh = locale === "zh";
  const snippet =
    "kpctl auth login --server " +
    window.location.origin +
    " --user alice --password …\nkpctl auth sts -w <ws> --audience ssh-gateway";
  return (
    <section id={id} className="ve-config-card">
      <div className="ve-config-card-head">
        <div className="ve-config-card-title-group">
          <span className="nav-icon">
            <TerminalIcon />
          </span>
          <span className="ve-config-card-title">{t("settings.cliCard")}</span>
          <GearGlyph size={13} />
        </div>
        <button
          type="button"
          className="btn btn-sm"
          onClick={() => void copyText(snippet, zh ? "已复制 kpctl 命令" : "Copied kpctl snippet")}
        >
          <CopyIcon />
          <span>{t("common.copy")}</span>
        </button>
      </div>
      <div className="ve-config-card-body">
        <pre className="mono code-block" style={{ marginTop: 0 }}>
          {snippet}
        </pre>
      </div>
    </section>
  );
}

function APIServerError({ message }: { message: string }) {
  const e = describe(new Error(message));
  return <Notice kind="error" message={e.message} hint={e.hint ?? e.code} />;
}
