import { useEffect, useRef, useState, type ReactNode } from "react";
import {
  authMethods,
  describe,
  login,
  logout,
  storeKey,
  storedKey,
  subscribeKey,
  verifyToken,
  type AuthMethods,
  type VersionInfo,
} from "../api";
import { navigate } from "../router";
import type { ViewProps } from "../viewprops";
import { Notice, PageHeader, Pill, SegmentedControl } from "../ui";
import { DetailGrid, DetailItem } from "@/components/console/detail";
import { Page, PageBody, PageSection } from "@/components/console/page";
import { Avatar, AvatarFallback } from "@/components/ui/avatar";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Tabs, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { detectSystemTheme, useTheme, type ThemeMode } from "../theme";
import { useI18n, type LangMode } from "../i18n";
import {
  isAccountExpired,
  markAccountInvalid,
  removeAccount,
  upsertAccount,
  useSavedAccounts,
  type SavedAccount,
} from "../accounts";
import { copyText, notify } from "../toast";
import { startOIDCLogin, OIDC_ERROR_KEY } from "../oidc";
import { CloseIcon, CopyIcon, DocBookIcon, GearGlyph, NavBadge, TerminalIcon, resourceVisual } from "../icons";

function landingRoute(_version?: VersionInfo) {
  return { view: "overview" as const };
}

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
  const zhLabel = locale === "zh";
  const savedAccounts = useSavedAccounts();
  const [mode, setMode] = useState<"account" | "apikey">("apikey");
  const [user, setUser] = useState(initialUser ?? "");
  const [password, setPassword] = useState("");
  const [apiKey, setApiKey] = useState(() => (initialApiKey !== undefined ? initialApiKey : storedKey()));
  const [error, setError] = useState("");
  const [infoNote, setInfoNote] = useState(noticeMessage ?? "");
  const [busy, setBusy] = useState(false);
  const [checkingId, setCheckingId] = useState<string | null>(null);
  const [methods, setMethods] = useState<AuthMethods | null>(null);
  const [oidcBusy, setOidcBusy] = useState(false);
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
        // Password login is the primary path once the gateway offers it; API
        // keys stay available for bootstrap accounts and scripts.
        setMode(m?.password ? "account" : "apikey");
      }
    });
    try {
      const oidcError = sessionStorage.getItem(OIDC_ERROR_KEY);
      if (oidcError) {
        sessionStorage.removeItem(OIDC_ERROR_KEY);
        setError(oidcError);
      }
    } catch {
      /* storage unavailable */
    }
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

  const submitApiKey = async () => {
    const trimmed = apiKey.trim();
    if (!trimmed) {
      return;
    }
    setBusy(true);
    setError("");
    setInfoNote("");
    try {
      await verifyToken(trimmed);
    } catch (err) {
      const d = describe(err);
      setError(d.hint ? `${d.message} — ${d.hint}` : d.message);
      setBusy(false);
      return;
    }
    storeKey(trimmed);
    setBusy(false);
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
    } catch {
      promptRelogin(account);
    } finally {
      setCheckingId(null);
    }
  };

  return (
    <Card className="overflow-hidden rounded-xl border-border/80 bg-card shadow-md">
      <Tabs
        value={mode}
        onValueChange={(next) => {
          if (next === "account" || next === "apikey") {
            setMode(next);
            setError("");
          }
        }}
      >
        {methods?.password === true ? (
          <TabsList className="grid w-full grid-cols-2 rounded-none border-b border-border bg-muted/50 p-1">
            <TabsTrigger value="account" className="w-full">
              {t("auth.tabAccount")}
            </TabsTrigger>
            <TabsTrigger value="apikey" className="w-full">
              {t("auth.tabApiKey")}
            </TabsTrigger>
          </TabsList>
        ) : null}
      </Tabs>

      <div className="flex flex-col gap-3.5 p-6">
        {infoNote ? <Notice kind="warning" message={infoNote} /> : null}
        {error ? <Notice kind="error" message={error} /> : null}

        {mode === "account" ? (
          <>
            {methods && !methods.password ? null : (
              <div className="flex flex-col gap-3">
                <div className="flex flex-col gap-1.5">
                  <Label htmlFor="login-page-user">{t("auth.account")}</Label>
                  <Input
                    id="login-page-user"
                    type="text"
                    placeholder="alice"
                    autoComplete="username"
                    spellCheck={false}
                    autoFocus
                    value={user}
                    onValueChange={setUser}
                  />
                </div>
                <div className="flex flex-col gap-1.5">
                  <Label htmlFor="login-page-password">{t("auth.password")}</Label>
                  <Input
                    ref={passwordInputRef}
                    id="login-page-password"
                    type="password"
                    autoComplete="current-password"
                    value={password}
                    onValueChange={setPassword}
                    onKeyDown={(ev) => {
                      if (ev.key === "Enter") {
                        void submitAccount();
                      }
                    }}
                  />
                </div>
                <Button
                  className="mt-1 h-9 w-full font-medium"
                  disabled={busy}
                  onClick={() => void submitAccount()}
                >
                  {busy ? t("auth.signingIn") : t("auth.signIn")}
                </Button>
              </div>
            )}

            <p className="m-0 text-xs leading-relaxed text-muted-foreground">
              {t("settings.signInHelp")}
            </p>
          </>
        ) : (
          <div className="flex flex-col gap-3">
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="login-page-apikey">{t("settings.apiKeyLabel")}</Label>
              <Input
                ref={apiKeyInputRef}
                id="login-page-apikey"
                type="password"
                placeholder="kp_sk_…"
                autoComplete="off"
                spellCheck={false}
                autoFocus
                value={apiKey}
                onValueChange={setApiKey}
                onKeyDown={(ev) => {
                  if (ev.key === "Enter") {
                    void submitApiKey();
                  }
                }}
              />
            </div>
            <Button
              className="mt-1 h-9 w-full font-medium"
              disabled={!apiKey.trim() || busy}
              onClick={() => void submitApiKey()}
            >
              {t("auth.signIn")}
            </Button>
            {methods?.oidc?.enabled && methods.oidc.issuer && methods.oidc.clientId ? (
              <>
                <div className="flex items-center gap-2 text-[11px] text-muted-foreground">
                  <span className="h-px flex-1 bg-border" />
                  <span>{zhLabel ? "或" : "or"}</span>
                  <span className="h-px flex-1 bg-border" />
                </div>
                <Button
                  variant="outline"
                  className="h-9 w-full font-medium"
                  disabled={oidcBusy || busy}
                  onClick={async () => {
                    setError("");
                    setOidcBusy(true);
                    try {
                      await startOIDCLogin(methods.oidc!);
                    } catch (err) {
                      setError(`${t("auth.oidcError")}: ${err instanceof Error ? err.message : String(err)}`);
                      setOidcBusy(false);
                    }
                  }}
                >
                  {t("auth.ssoBtn")}
                </Button>
              </>
            ) : null}
            <p className="m-0 text-xs leading-relaxed text-muted-foreground">
              {t("settings.apiKeyHelp")}
            </p>
          </div>
        )}

        {showSavedAccounts && savedAccounts.length > 0 ? (
          <div className="flex flex-col gap-1.5 border-t border-border/70 pt-3.5">
            <div className="text-[11.5px] font-medium text-muted-foreground">
              {t("auth.savedAccounts")}
            </div>
            <div className="flex flex-col gap-1">
              {savedAccounts.map((acc) => {
                const needsRelogin = acc.invalid || isAccountExpired(acc);
                const checking = checkingId === acc.id;
                return (
                  <div
                    key={acc.id}
                    className="flex items-center gap-1 rounded-lg px-1 py-0.5 transition-colors hover:bg-accent/60"
                  >
                    <button
                      type="button"
                      className="account-item-btn"
                      disabled={Boolean(checkingId)}
                      onClick={() => void pickSaved(acc)}
                    >
                      <Avatar className="h-7 w-7">
                        <AvatarFallback>
                          {(acc.principal.charAt(0) || "K").toUpperCase()}
                        </AvatarFallback>
                      </Avatar>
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
    </Card>
  );
}

export function SettingsView({ fleet, embedded }: ViewProps & { embedded?: boolean }) {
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
          <IdentityCard id="cfg-signin" fleet={fleet} />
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
        { id: "cfg-prefs", label: t("settings.prefsCard") },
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
    <Page>
      <PageHeader
        title={t("settings.title")}
        extra={
          <Badge variant="outline" className="h-7 gap-1.5 px-2.5 text-xs">
            <DocBookIcon />
            <span>{t("layer.l1Short")}</span>
          </Badge>
        }
      />

      <PageBody>
        {bannerOpen ? (
          <Notice
            kind="info"
            message={t("settings.globalBanner")}
            onDismiss={() => setBannerOpen(false)}
          />
        ) : null}

        <div className="ve-global-config-layout">
          <div className="flex flex-col gap-4">
            <IdentityCard id="cfg-signin" fleet={fleet} />
            <APIKeyCard id="cfg-apikey" fleet={fleet} />
            <PreferencesCard id="cfg-prefs" />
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
      </PageBody>
    </Page>
  );
}

function ConfigSection({
  id,
  visualId,
  title,
  configured,
  statusLabel,
  actions,
  children,
}: {
  id: string;
  visualId: string;
  title: string;
  configured?: boolean;
  statusLabel?: string;
  actions?: ReactNode;
  children: ReactNode;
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
    <PageSection
      id={id}
      title={
        <span className="inline-flex flex-wrap items-center gap-2">
          <NavBadge color={color}>{glyph}</NavBadge>
          <span>{title}</span>
          {badgeText ? <Pill label={badgeText} tone={configured ? "ready" : ""} /> : null}
        </span>
      }
      actions={actions}
    >
      {children}
    </PageSection>
  );
}

function PreferencesCard({ id }: { id: string }) {
  const [theme, setTheme] = useTheme();
  const { langMode, systemLocale, setLangMode, t } = useI18n();
  const osTheme = detectSystemTheme();

  return (
    <ConfigSection id={id} visualId="settings" title={t("settings.prefsCard")} configured>
      <div className="grid grid-cols-1 gap-5 sm:grid-cols-2">
        <div className="flex flex-col gap-2">
          <Label>{t("theme.label")}</Label>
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
          <p className="m-0 text-xs leading-relaxed text-muted-foreground">
            {t("settings.themeHelp")} ({osTheme === "dark" ? t("theme.dark") : t("theme.light")})
          </p>
        </div>

        <div className="flex flex-col gap-2">
          <Label>{t("lang.label")}</Label>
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
          <p className="m-0 text-xs leading-relaxed text-muted-foreground">
            {t("settings.langHelp", { detected: systemLocale === "zh" ? "中文" : "English" })}
          </p>
        </div>
      </div>
    </ConfigSection>
  );
}

function IdentityCard({ id, fleet }: { id: string; fleet: ViewProps["fleet"] }) {
  const { t, tRole, locale } = useI18n();
  const zh = locale === "zh";
  const [methods, setMethods] = useState<AuthMethods | null>(null);
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    let live = true;
    void authMethods().then((m) => {
      if (live) setMethods(m);
    });
    return () => {
      live = false;
    };
  }, []);

  const who = fleet.whoami;
  const signedIn = Boolean(who?.principal || who?.user);
  const credentialMode =
    methods?.oidc?.enabled
      ? "OIDC / API Key"
      : methods?.anonymous
        ? zh
          ? "匿名（未开启鉴权）"
          : "Anonymous"
        : "API Key";

  const signOut = async () => {
    setBusy(true);
    try {
      await logout();
      notify(t("auth.signOut"), "info");
      navigate({ view: "overview" });
    } finally {
      setBusy(false);
    }
  };

  return (
    <ConfigSection
      id={id}
      visualId="tenants"
      title={t("settings.signInCard")}
      configured={signedIn}
      actions={
        signedIn ? (
          <Button variant="outline" size="sm" disabled={busy} onClick={() => void signOut()}>
            {t("auth.signOut")}
          </Button>
        ) : null
      }
    >
      <DetailGrid>
        <DetailItem
          label={zh ? "当前认证主体" : "Principal"}
          mono
          value={who?.principal || who?.user || "—"}
        />
        <DetailItem label={zh ? "角色" : "Role"} value={who ? tRole(fleet.capabilities.role) : "—"} />
        <DetailItem label={zh ? "网关认证方式" : "Gateway auth"} value={credentialMode} />
        <DetailItem
          label={zh ? "工作空间范围" : "Workspace scope"}
          mono
          value={
            who?.isClusterAdmin
              ? zh
                ? "全部命名空间（集群管理员）"
                : "All namespaces (cluster admin)"
              : (who?.workspaces ?? []).join(", ") || "—"
          }
        />
      </DetailGrid>
      <p className="m-0 text-xs leading-relaxed text-muted-foreground">
        {zh
          ? "kubeport 是无状态网关：凭据只保存在当前浏览器，并以 Authorization: Bearer 发送；不存在服务端会话或 Cookie。"
          : "kubeport is stateless: the credential lives only in this browser and is sent as Authorization: Bearer. There are no server sessions or cookies."}
      </p>
    </ConfigSection>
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
    <ConfigSection
      id={id}
      visualId="sshkeys"
      title={t("settings.apiKeyCard")}
      configured={Boolean(value)}
      actions={
        <>
          {value ? (
            <Button variant="outline" size="sm" onClick={() => void clear()}>
              {t("common.clear")}
            </Button>
          ) : null}
          <Button size="sm" onClick={() => save(value)}>
            {t("common.save")}
          </Button>
        </>
      }
    >
      <div className="flex flex-col gap-2.5">
        <div className="flex max-w-[520px] flex-col gap-1.5">
          <Label htmlFor="api-key">{t("settings.apiKeyLabel")}</Label>
          <Input
            id="api-key"
            type="password"
            placeholder="kp_sk_…"
            aria-label={t("settings.apiKeyLabel")}
            value={value}
            autoComplete="off"
            spellCheck={false}
            onValueChange={setValue}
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
        <p className="m-0 text-xs leading-relaxed text-muted-foreground">
          {t("settings.apiKeyHelp")}
        </p>
      </div>
    </ConfigSection>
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
    <ConfigSection
      id={id}
      visualId="resourcepools"
      title={t("settings.gatewayCard")}
      configured={Boolean(version && !authRejected)}
      statusLabel={version ? t("layer.l1Short") : t("settings.gwNotReached")}
    >
      {error && !version ? (
        <APIServerError message={error} />
      ) : version ? (
        <DetailGrid columns={3}>
          <DetailItem label={t("settings.gwCluster")} value={clusterLabel} mono />
          <DetailItem label={t("settings.gwVersion")} value={version.version ?? "—"} mono />
          {localCluster?.kubernetesVersion ? (
            <DetailItem
              label={zh ? "Kubernetes 版本" : "Kubernetes"}
              value={localCluster.kubernetesVersion}
              mono
            />
          ) : null}
          {localCluster?.region ? (
            <DetailItem label={zh ? "地域" : "Region"} value={localCluster.region} mono />
          ) : null}
          <DetailItem
            label={t("settings.gwSession")}
            value={whoami ? whoami.principal || whoami.user || "authenticated" : t("settings.gwSignInReq")}
            mono
          />
          {whoami ? (
            <>
              <DetailItem
                label={t("settings.roleLabel")}
                value={<Pill label={tRole(capabilities.role)} tone={roleTone} />}
              />
              <DetailItem label={t("settings.wsScope")} value={wsList} mono />
            </>
          ) : null}
        </DetailGrid>
      ) : (
        <p className="m-0 text-xs leading-relaxed text-muted-foreground">
          {t("settings.gwNotReachedHelp")}
        </p>
      )}
    </ConfigSection>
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
    <ConfigSection
      id={id}
      visualId="overview"
      title={t("settings.capCard")}
      configured
      statusLabel={t("layer.l1Short")}
    >
      <div className="divide-y divide-border/60">
        {rows.map((r) => (
          <div key={r.label} className="flex items-center justify-between gap-3 py-2.5 first:pt-0 last:pb-0">
            <span className="text-[13px] text-foreground">{r.label}</span>
            <Pill label={r.badge} tone={r.tone} />
          </div>
        ))}
      </div>
    </ConfigSection>
  );
}

function CLICard({ id }: { id: string }) {
  const { t, locale } = useI18n();
  const zh = locale === "zh";
  const snippet =
    "kpctl auth login --server " +
    window.location.origin +
    " --api-key kp_sk_…\nkpctl auth whoami\nkpctl auth sts -w <workspace> --audience ssh-gateway";
  return (
    <PageSection
      id={id}
      title={
        <span className="inline-flex items-center gap-2">
          <span className="nav-icon">
            <TerminalIcon />
          </span>
          <span>{t("settings.cliCard")}</span>
          <GearGlyph size={13} />
        </span>
      }
      actions={
        <Button
          variant="outline"
          size="sm"
          onClick={() => void copyText(snippet, zh ? "已复制 kpctl 命令" : "Copied kpctl snippet")}
        >
          <CopyIcon />
          <span>{t("common.copy")}</span>
        </Button>
      }
    >
      <pre className="m-0 overflow-x-auto rounded-lg border border-border bg-muted/40 p-3 font-mono text-xs leading-relaxed">
        {snippet}
      </pre>
    </PageSection>
  );
}

function APIServerError({ message }: { message: string }) {
  const e = describe(new Error(message));
  return <Notice kind="error" message={e.message} hint={e.hint ?? e.code} />;
}
