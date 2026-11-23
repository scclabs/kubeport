/**
 * Settings: credentials for this browser.
 *
 * Two kinds of credential, both held client-side because the console has no
 * server session:
 *
 *   - The API key, in localStorage and sent as a bearer header. "Log out" here
 *     is a local wipe, and the page says so — an operator who assumes a cookie
 *     was cleared would be wrong.
 *   - SSH public keys, which the workspace CRD injects into the tenant's
 *     `authorized_keys` secret (wellknown.DevBoxAuthorizedKeysSecret) for every
 *     DevBox and sandbox this browser's operator opens. The console records
 *     them and prints the exact `sshPublicKeys` stanza to put on the
 *     Workspace; it does not apply the CRD.
 */

import { useEffect, useState } from "react";
import {
  authMethods,
  describe,
  isSession,
  login,
  logout,
  ssoURL,
  storeKey,
  storedKey,
  subscribeKey,
  type AuthMethods,
  type VersionInfo,
} from "../api";
import { navigate } from "../router";
import { ssoFailure } from "../document";
import type { ViewProps } from "../viewprops";
import { Notice, Pill, SegmentedControl, ViewToolbar } from "../ui";
import { detectSystemTheme, useTheme, type ThemeMode } from "../theme";
import { useI18n, type LangMode } from "../i18n";
import { notify } from "../toast";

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
    /* storage unavailable; the list just does not survive a reload */
  }
}

/** isValidSSHKey checks the shape of an OpenSSH public key, not its algorithm. */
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

export function SettingsView({ fleet, workspace, embedded }: ViewProps & { embedded?: boolean }) {
  const { t } = useI18n();
  useEffect(() => {
    if (!embedded) {
      fleet.shell.setStatusText(
        `${t("settings.title")} · ${fleet.whoami?.user || fleet.whoami?.principal || t("shell.notSignedIn")}`,
      );
    }
  }, [embedded, fleet.whoami?.user, fleet.whoami?.principal, fleet.shell, t]);

  const content = (
    <div className="detail-grid">
      <div className="stack">
        <SignInCard fleet={fleet} />
        <APIKeyCard fleet={fleet} />
        <SSHKeyCard workspace={workspace} />
        <CLICard />
      </div>
      <div className="stack">
        <PreferencesCard />
        {fleet.whoami ? <RoleCard fleet={fleet} /> : null}
        <HubCard fleet={fleet} />
        {!embedded ? <PlatformCapabilitiesCard fleet={fleet} /> : null}
      </div>
    </div>
  );
  if (embedded) {
    return content;
  }
  return (
    <>
      <ViewToolbar
        title={t("settings.title")}
        subtitle={t("settings.subtitle")}
        fleet={fleet}
      />
      <div className="pane-scroll">
        <div className="pane-pad">{content}</div>
      </div>
    </>
  );
}

function PreferencesCard() {
  const [theme, setTheme] = useTheme();
  const { langMode, systemLocale, setLangMode, t } = useI18n();
  const osTheme = detectSystemTheme();

  return (
    <div className="card">
      <div className="eyebrow" style={{ marginBottom: 12 }}>
        {t("settings.prefsCard")}
      </div>
      <div className="stack" style={{ gap: 14 }}>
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
          <p className="mono muted" style={{ margin: "6px 0 0", fontSize: 11.5 }}>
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
          <p className="mono muted" style={{ margin: "6px 0 0", fontSize: 11.5 }}>
            {t("settings.langHelp", { detected: systemLocale === "zh" ? "中文" : "English" })}
          </p>
        </div>
      </div>
    </div>
  );
}

function RoleCard({ fleet }: { fleet: ViewProps["fleet"] }) {
  const { t, tRole } = useI18n();
  const caps = fleet.capabilities;
  const roleTone = caps.isPlatformAdmin ? "live" : caps.isTenantAdmin ? "ready" : "";
  const tenantList = caps.isPlatformAdmin
    ? t("settings.allScope")
    : caps.adminTenants.length > 0
      ? caps.adminTenants.join(", ")
      : caps.homeTenant || "—";
  const wsList = caps.isPlatformAdmin
    ? t("settings.allScope")
    : (fleet.whoami?.workspaces?.length ?? 0) > 0
      ? fleet.whoami!.workspaces!.join(", ")
      : fleet.workspaces.length > 0
        ? fleet.workspaces.join(", ")
        : "—";

  return (
    <div className="card">
      <div className="eyebrow" style={{ marginBottom: 10 }}>
        {t("settings.roleCard")}
      </div>
      <div className="spread" style={{ padding: "6px 0" }}>
        <span className="muted">{t("settings.roleLabel")}</span>
        <Pill label={tRole(caps.role)} tone={roleTone} />
      </div>
      <p className="mono muted" style={{ margin: "4px 0 10px", fontSize: 11.5 }}>
        {t(`role.${caps.role}.desc`)}
      </p>
      <div className="spread" style={{ padding: "6px 0", borderTop: "1px solid var(--hairline-soft)" }}>
        <span className="muted">{t("settings.tenantScope")}</span>
        <span className="mono">{tenantList}</span>
      </div>
      <div className="spread" style={{ padding: "6px 0", borderTop: "1px solid var(--hairline-soft)" }}>
        <span className="muted">{t("settings.wsScope")}</span>
        <span className="mono">{wsList}</span>
      </div>
    </div>
  );
}

/**
 * SignInCard is the human path: a "name@tenant" password exchanged for a
 * short-lived session token.
 *
 * The token it receives is stored exactly like an API key, so nothing else in
 * the console changes. It is shown last, after the form, because a session
 * expiring is the one thing a user cannot discover from a 401 alone.
 */
function SignInCard({ fleet }: { fleet: ViewProps["fleet"] }) {
  const { t } = useI18n();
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

  return (
    <div className="card">
      <div className="eyebrow" style={{ marginBottom: 12 }}>
        {t("settings.signInCard")}
      </div>
      {ssoErr ? <Notice kind="error" message={"single sign-on failed: " + ssoErr} /> : null}
      {methods?.oidc ? (
        <div className="field">
          <button
            className="btn primary"
            onClick={() => {
              window.location.href = ssoURL;
            }}
          >
            {t("auth.ssoBtn")}
          </button>
          <p className="mono muted" style={{ margin: "8px 0 0", maxWidth: "60ch" }}>
            Your identity provider signs you in and returns here. The tenant comes from the provider: a
            `tenant` claim, or the domain of your email.
          </p>
        </div>
      ) : null}
      {methods?.oidc && methods.password ? (
        <div className="eyebrow muted" style={{ margin: "16px 0 12px" }}>
          {t("auth.orAccount")}
        </div>
      ) : null}
      {methods && !methods.password ? null : (
        <>
          <div className="field">
            <label htmlFor="login-user">{t("auth.account")}</label>
            <input
              id="login-user"
              type="text"
              placeholder="name@tenant"
              autoComplete="username"
              spellCheck={false}
              value={user}
              style={{ width: 340 }}
              onChange={(ev) => setUser(ev.target.value)}
            />
          </div>
          <div className="field">
            <label htmlFor="login-password">{t("auth.password")}</label>
            <div className="row">
              <input
                id="login-password"
                type="password"
                autoComplete="current-password"
                value={password}
                style={{ width: 340 }}
                onChange={(ev) => setPassword(ev.target.value)}
                onKeyDown={(ev) => {
                  if (ev.key === "Enter") {
                    void submit();
                  }
                }}
              />
              <button className="btn primary" disabled={busy} onClick={() => void submit()}>
                {busy ? t("auth.signingIn") : t("auth.signIn")}
              </button>
            </div>
          </div>
        </>
      )}
      {error ? <Notice kind="error" message={"sign-in failed: " + error} /> : null}
      <div style={{ marginTop: 12 }}>
        {hasSession && fleet.authRejected ? (
          <>
            <Pill label={t("auth.expiredBadge")} tone="degraded" />
            <div style={{ marginTop: 10 }}>
              <button className="btn" onClick={() => void signOut()}>
                {t("auth.clearExpired")}
              </button>
            </div>
          </>
        ) : verifiedPrincipal && hasSession ? (
          <>
            <Pill label={t("auth.signedInAs", { principal: verifiedPrincipal })} tone="ready" />
            {session?.expiresAt ? (
              <p className="mono muted" style={{ margin: "10px 0 0" }}>
                session expires {session.expiresAt}
              </p>
            ) : null}
            <div className="row" style={{ marginTop: 10 }}>
              <button className="btn primary" onClick={() => navigate(landingRoute(fleet.version))}>
                {t("auth.openConsole")}
              </button>
              <button className="btn" onClick={() => void signOut()}>
                {t("auth.signOut")}
              </button>
            </div>
          </>
        ) : null}
      </div>
      <p className="mono muted" style={{ margin: "14px 0 0", maxWidth: "60ch" }}>
        Signing in needs kp-hub started with `--accounts-file` (or `--oidc-issuer` for SSO). A session expires; an API key does not.
      </p>
    </div>
  );
}

function APIKeyCard({ fleet }: { fleet: ViewProps["fleet"] }) {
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
    <div className="card">
      <div className="eyebrow" style={{ marginBottom: 12 }}>
        {t("settings.apiKeyCard")}
      </div>
      <div className="field">
        <label htmlFor="api-key">API key</label>
        <div className="row">
          <input
            id="api-key"
            type="password"
            placeholder="kp_sk_…"
            aria-label="API key"
            value={value}
            autoComplete="off"
            spellCheck={false}
            style={{ width: 340 }}
            onChange={(ev) => setValue(ev.target.value)}
            onKeyDown={(ev) => {
              if (ev.key === "Enter") {
                save(value);
              }
            }}
          />
          <button className="btn primary" onClick={() => save(value)}>
            {t("common.save")}
          </button>
          <button className="btn" onClick={() => void clear()}>
            {t("common.clear")}
          </button>
        </div>
      </div>
      <p className="mono muted" style={{ margin: "14px 0 0", maxWidth: "60ch" }}>
        Stored in localStorage, sent only to this origin as `Authorization: Bearer`. No cookie is set, so closing the tab
        is not a logout — use Clear.
      </p>
      <div style={{ marginTop: 12 }}>
        {saved === "stored" ? <Pill label="key stored for this browser" tone="ready" /> : null}
        {saved === "cleared" ? <Pill label="key cleared" tone="degraded" /> : null}
      </div>
    </div>
  );
}

function SSHKeyCard({ workspace }: { workspace: string }) {
  const [keys, setKeys] = useState<string[]>(() => storedSSHKeys());
  const [draft, setDraft] = useState("");
  const [error, setError] = useState("");

  // The list is per browser, so another tab closing a key should be visible
  // here without a reload.
  useEffect(() => {
    const sync = (ev: StorageEvent) => {
      if (ev.key === SSH_STORAGE) {
        setKeys(storedSSHKeys());
      }
    };
    window.addEventListener("storage", sync);
    return () => window.removeEventListener("storage", sync);
  }, []);

  const add = () => {
    const key = draft.trim();
    if (!isValidSSHKey(key)) {
      setError("an OpenSSH public key looks like `<type> AAAA… you@host` — paste the whole line from `cat ~/.ssh/id_<algo>.pub`");
      return;
    }
    setError("");
    const next = keys.includes(key) ? keys : [...keys, key];
    setKeys(next);
    storeSSHKeys(next);
    setDraft("");
  };
  const remove = (key: string) => {
    const next = keys.filter((k) => k !== key);
    setKeys(next);
    storeSSHKeys(next);
  };

  const stanza = JSON.stringify({ spec: { members: [{ name: "<you@tenant>", role: "member", sshPublicKeys: keys }] } }, null, 2);

  return (
    <div className="card">
      <div className="eyebrow" style={{ marginBottom: 12 }}>
        ssh public keys
      </div>
      <div className="field">
        <label htmlFor="ssh-key">Add a key</label>
        <div className="row">
          <input
            id="ssh-key"
            type="text"
            placeholder="<type> AAAA… you@laptop"
            aria-label="SSH public key"
            value={draft}
            autoComplete="off"
            spellCheck={false}
            style={{ flex: "1 1 340px" }}
            onChange={(ev) => setDraft(ev.target.value)}
            onKeyDown={(ev) => {
              if (ev.key === "Enter") {
                add();
              }
            }}
          />
          <button className="btn" onClick={add}>
            Add
          </button>
        </div>
        {error ? (
          <div className="mono" style={{ color: "var(--warning-deep)" }}>
            {error}
          </div>
        ) : null}
      </div>

      {keys.length > 0 ? (
        <div style={{ marginTop: 14 }}>
          {keys.map((key) => {
            const parts = key.split(/\s+/);
            return (
              <div key={key} className="spread" style={{ padding: "8px 0", borderBottom: "1px solid var(--hairline-soft)" }}>
                <span className="mono" style={{ wordBreak: "break-all" }}>
                  {parts[0]} …{key.slice(-24)}
                  {parts[2] ? <span className="muted"> {parts[2]}</span> : null}
                </span>
                <button className="btn" onClick={() => remove(key)} aria-label={`Remove ${parts[0]} key`}>
                  Remove
                </button>
              </div>
            );
          })}
        </div>
      ) : (
        <p className="mono muted" style={{ margin: "14px 0 0" }}>
          No keys yet. Keys are injected into the workspace authorized_keys secret, so a DevBox or sandbox started from
          this tenant accepts `ssh root@&lt;devbox&gt;` without a password.
        </p>
      )}

      <p className="mono muted" style={{ margin: "14px 0 0", maxWidth: "64ch" }}>
        Tenant: {workspace || "— none selected"}. Keys are recorded in this browser only; the cluster reads them from
        the Workspace object. The workspace page manages membership and roles, not key lists, so paste the stanza
        below into the object with `kpctl apply`.
      </p>
      {keys.length > 0 ? (
        <pre className="mono" style={{ margin: "8px 0 0", whiteSpace: "pre-wrap", wordBreak: "break-all", color: "var(--ink)" }}>
          {stanza}
        </pre>
      ) : null}
    </div>
  );
}

function CLICard() {
  return (
    <div className="card">
      <div className="eyebrow" style={{ marginBottom: 10 }}>
        equivalent CLI
      </div>
      <pre className="mono" style={{ margin: 0, whiteSpace: "pre-wrap" }}>
        {"kpctl auth login --hub " + window.location.origin + " --user name@tenant --password …"}
      </pre>
      <pre className="mono" style={{ margin: "8px 0 0", whiteSpace: "pre-wrap" }}>
        {"kpctl auth sts --cluster <name> --workspace <ws>"}
      </pre>
    </div>
  );
}

function HubCard({ fleet }: { fleet: ViewProps["fleet"] }) {
  const { version, error, whoami, authRejected, clusters } = fleet;
  const standalone = version?.mode === "standalone";
  const localCluster = clusters[0];
  const clusterLabel = localCluster
    ? localCluster.displayName
      ? `${localCluster.displayName} (${localCluster.name})`
      : localCluster.name
    : version?.cluster ?? "local";

  return (
    <div className="card">
      <div className="eyebrow">{standalone ? "cluster gateway" : "hub"}</div>
      <div style={{ marginTop: 10 }}>
        {error && !version ? (
          <HubError message={error} />
        ) : version ? (
          <>
            <div className="spread" style={{ padding: "6px 0" }}>
              <span className="muted">mode</span>
              <span className="mono">{version.mode ?? "fleet"}</span>
            </div>
            {standalone ? (
              <div className="spread" style={{ padding: "6px 0" }}>
                <span className="muted">cluster</span>
                <span className="mono">{clusterLabel}</span>
              </div>
            ) : (
              <div className="spread" style={{ padding: "6px 0" }}>
                <span className="muted">live agents</span>
                <span className="mono">{version.agents ?? 0}</span>
              </div>
            )}
            <div className="spread" style={{ padding: "6px 0" }}>
              <span className="muted">version</span>
              <span className="mono">{version.version ?? "—"}</span>
            </div>
            <div className="spread" style={{ padding: "6px 0" }}>
              <span className="muted">session</span>
              {whoami ? (
                <Pill label={whoami.principal || whoami.user || "authenticated"} tone="ready" />
              ) : authRejected ? (
                <Pill label="expired / rejected" tone="degraded" />
              ) : (
                <Pill label="sign in required" tone="degraded" />
              )}
            </div>
            {error && authRejected ? (
              <div style={{ marginTop: 10 }}>
                <HubError message={error} />
              </div>
            ) : null}
          </>
        ) : (
          // Not an error state: the page must be usable before the key is set,
          // and the only "failure" at this point is that load() has not
          // resolved yet.
          <>
            <div className="row">
              <Pill label="no gateway reached yet" tone="degraded" />
            </div>
            <p className="mono muted" style={{ margin: "10px 0 0" }}>
              Sign in or save an API key to contact the gateway.
            </p>
          </>
        )}
      </div>
    </div>
  );
}

function PlatformCapabilitiesCard({ fleet }: { fleet: ViewProps["fleet"] }) {
  const { t } = useI18n();
  const isFleet = fleet.version?.mode === "fleet";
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
      badge: isFleet ? t("layer.l2Short") : t("layer.l1Short"),
      tone: isFleet ? "live" : "ready",
    },
    {
      label: t("settings.capRow3"),
      badge: isFleet ? t("settings.capActive") : t("settings.capL2Only"),
      tone: isFleet ? "ready" : undefined,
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
      tone: undefined,
    },
  ];

  return (
    <div className="card">
      <div className="spread" style={{ marginBottom: 10 }}>
        <div className="eyebrow" style={{ margin: 0 }}>
          {t("settings.capCard")}
        </div>
        <Pill label={isFleet ? t("layer.l2Short") : t("layer.l1Short")} tone="live" />
      </div>
      <div className="cap-matrix">
        {rows.map((r) => (
          <div key={r.label} className="cap-row">
            <span className="cap-label">{r.label}</span>
            <Pill label={r.badge} tone={r.tone} />
          </div>
        ))}
      </div>
    </div>
  );
}

function HubError({ message }: { message: string }) {
  const e = describe(new Error(message));
  return <Notice kind="error" message={e.message} hint={e.hint ?? e.code} />;
}
