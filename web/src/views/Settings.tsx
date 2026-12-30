import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { UploadIcon } from "lucide-react";
import {
  authMethods,
  describe,
  logout,
  mintSTSToken,
  storeKey,
  storedKey,
  subscribeKey,
  verifyToken,
  type AuthMethods,
  type STSTokenResponse,
  type VersionInfo,
} from "../api";
import {
  decodeJwtClaims,
  extractCredentialFromInput,
  storedAccountKind,
} from "../auth";
import { getRoleCapabilities } from "../rbac";
import { navigate } from "../router";
import { storeWorkspace } from "../workspace";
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
import { NativeSelect } from "@/components/ui/native-select";
import { Textarea } from "@/components/ui/textarea";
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
import {
  addSshKey,
  removeSshKey,
  sshKeyDisplay,
  storedSshKeys,
  subscribeSshKeys,
} from "../mlPrefs";
import { CloseIcon, CopyIcon, DocBookIcon, GearGlyph, NavBadge, TerminalIcon, resourceVisual } from "../icons";

function landingRoute(_version?: VersionInfo) {
  return { view: "overview" as const };
}

function formatEpoch(expSeconds: number | undefined, locale: string): string | undefined {
  if (!expSeconds || !Number.isFinite(expSeconds)) return undefined;
  const date = new Date(expSeconds * 1000);
  if (Number.isNaN(date.getTime())) return undefined;
  return date.toLocaleString(locale === "zh" ? "zh-CN" : undefined, {
    year: "numeric",
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
  });
}

export function LoginPanel({
  fleet,
  onAuthenticated,
  showSavedAccounts = true,
  initialApiKey,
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
  const [credentialInput, setCredentialInput] = useState(() =>
    initialApiKey !== undefined ? initialApiKey : storedKey(),
  );
  const [error, setError] = useState("");
  const [infoNote, setInfoNote] = useState(noticeMessage ?? "");
  const [busy, setBusy] = useState(false);
  const [checkingId, setCheckingId] = useState<string | null>(null);
  const [methods, setMethods] = useState<AuthMethods | null>(null);
  const [oidcBusy, setOidcBusy] = useState(false);
  const fileInputRef = useRef<HTMLInputElement | null>(null);
  const textareaRef = useRef<HTMLTextAreaElement | null>(null);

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

  const parsedPreview = useMemo(() => {
    if (!credentialInput.trim()) return null;
    try {
      return extractCredentialFromInput(credentialInput);
    } catch {
      return null;
    }
  }, [credentialInput]);

  const submitCredential = async (rawOverride?: string) => {
    const raw = (rawOverride ?? credentialInput).trim();
    if (!raw) {
      setError(t("auth.enterAccountErr"));
      return;
    }
    setBusy(true);
    setError("");
    setInfoNote("");
    try {
      const extracted = extractCredentialFromInput(raw);
      if (!extracted) {
        setError(t("auth.enterAccountErr"));
        setBusy(false);
        return;
      }
      const verified = await verifyToken(extracted.token);
      if (!verified) {
        setError(
          zh
            ? "网关启用了匿名模式或未识别该凭证，请确认已配置鉴权。"
            : "The gateway did not authenticate this credential.",
        );
        setBusy(false);
        return;
      }
      const caps = getRoleCapabilities(verified);
      const principal = verified.principal || verified.user || extracted.claims?.saName || "authenticated";
      const expiresAt =
        extracted.claims?.exp && Number.isFinite(extracted.claims.exp)
          ? new Date(extracted.claims.exp * 1000).toISOString()
          : undefined;
      upsertAccount({
        principal,
        token: extracted.token,
        kind: extracted.kind === "workspace" ? "workspace" : "apikey",
        role: caps.role,
        workspaces: verified.workspaces,
        expiresAt,
        invalid: false,
      });
      if (!caps.canViewAllScopes) {
        const preferredNs =
          extracted.namespace && verified.workspaces?.includes(extracted.namespace)
            ? extracted.namespace
            : verified.workspaces?.[0] ?? "";
        storeWorkspace(preferredNs);
      }
      storeKey(extracted.token);
      setBusy(false);
      if (onAuthenticated) {
        onAuthenticated();
      } else {
        navigate(landingRoute(fleet.version));
      }
    } catch (err) {
      const d = describe(err);
      setError(d.hint ? `${d.message} — ${d.hint}` : d.message);
      setBusy(false);
    }
  };

  const handleFileUpload = async (file: File | undefined) => {
    if (!file) return;
    try {
      const text = await file.text();
      setCredentialInput(text);
      await submitCredential(text);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    }
  };

  const promptRelogin = (account: SavedAccount) => {
    markAccountInvalid(account.id);
    setError("");
    setCredentialInput("");
    setInfoNote(
      account.kind === "apikey"
        ? t("auth.apiKeyInvalidPrompt", { principal: account.principal })
        : t("auth.sessionInvalidPrompt", { principal: account.principal }),
    );
    window.setTimeout(() => textareaRef.current?.focus(), 0);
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
      const caps = getRoleCapabilities(verified);
      upsertAccount({
        ...account,
        principal: verified.principal || verified.user || account.principal,
        role: caps.role,
        workspaces: verified.workspaces,
        invalid: false,
      });
      if (!caps.canViewAllScopes) {
        storeWorkspace(verified.workspaces?.[0] ?? "");
      }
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

  const accountsNs = methods?.workspace?.accountsNamespace || "workspace-accounts";
  const cliExample = `kubectl ws access kubeconfig -n <workspace> <subject>\n# ${
    zh ? "或直接签发短期 Token：" : "or mint a bound token directly:"
  }\nkubectl -n ${accountsNs} create token wsn-<workspace>-<subject> --duration=12h`;

  return (
    <Card className="overflow-hidden rounded-xl border-border/80 bg-card shadow-md">
      <div className="flex flex-col gap-3.5 p-6">
        {infoNote ? <Notice kind="warning" message={infoNote} /> : null}
        {error ? <Notice kind="error" message={error} /> : null}

        <div className="flex flex-col gap-3">
          <div className="flex items-center justify-between gap-2">
            <Label htmlFor="login-page-credential">{t("settings.apiKeyLabel")}</Label>
            <input
              ref={fileInputRef}
              type="file"
              accept=".kubeconfig,.yaml,.yml,.json,.txt,.token,*"
              className="hidden"
              onChange={(ev) => {
                const file = ev.target.files?.[0];
                ev.target.value = "";
                void handleFileUpload(file);
              }}
            />
            <Button
              type="button"
              variant="outline"
              size="sm"
              disabled={busy}
              onClick={() => fileInputRef.current?.click()}
            >
              <UploadIcon className="h-3.5 w-3.5" aria-hidden="true" />
              <span>{zh ? "上传 Kubeconfig" : "Upload kubeconfig"}</span>
            </Button>
          </div>

          <Textarea
            ref={textareaRef}
            id="login-page-credential"
            rows={4}
            className="font-mono text-xs"
            placeholder={
              zh
                ? "粘贴 kubectl ws 导出的 kubeconfig YAML/JSON、ServiceAccount Token (eyJhbG...) 或静态 API Key (kp_sk_...)"
                : "Paste a kubeconfig YAML/JSON from `kubectl ws`, a ServiceAccount JWT (eyJhbG...), or an API key (kp_sk_...)"
            }
            autoComplete="off"
            spellCheck={false}
            autoFocus
            value={credentialInput}
            onChange={(ev) => setCredentialInput(ev.target.value)}
            onKeyDown={(ev) => {
              if ((ev.metaKey || ev.ctrlKey) && ev.key === "Enter") {
                ev.preventDefault();
                void submitCredential();
              }
            }}
          />

          {parsedPreview ? (
            <div className="flex flex-wrap items-center gap-1.5 text-[11.5px] text-muted-foreground">
              <Badge variant="secondary">
                {parsedPreview.source === "kubeconfig"
                  ? "Kubeconfig"
                  : parsedPreview.kind === "workspace"
                    ? "Workspace JWT"
                    : "Bearer Token"}
              </Badge>
              {parsedPreview.claims?.saNamespace && parsedPreview.claims?.saName ? (
                <code className="rounded bg-muted px-1.5 py-0.5 font-mono text-[11px]">
                  {parsedPreview.claims.saNamespace}/{parsedPreview.claims.saName}
                </code>
              ) : null}
              {parsedPreview.namespace ? (
                <span>
                  {zh ? "默认空间" : "Namespace"}: <code>{parsedPreview.namespace}</code>
                </span>
              ) : null}
              {parsedPreview.claims?.exp ? (
                <span>
                  {zh ? "到期" : "Expires"}: {formatEpoch(parsedPreview.claims.exp, locale)}
                </span>
              ) : null}
            </div>
          ) : null}

          <Button
            className="mt-0.5 h-9 w-full font-medium"
            disabled={!credentialInput.trim() || busy}
            onClick={() => void submitCredential()}
          >
            {busy ? t("auth.signingIn") : t("auth.signIn")}
          </Button>

          {methods?.oidc?.enabled && methods.oidc.issuer && methods.oidc.clientId ? (
            <>
              <div className="flex items-center gap-2 text-[11px] text-muted-foreground">
                <span className="h-px flex-1 bg-border" />
                <span>{zh ? "或" : "or"}</span>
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

          <div className="rounded-lg border border-border/70 bg-muted/30 p-2.5">
            <div className="mb-1 flex items-center justify-between gap-2 text-[11px] font-medium text-muted-foreground">
              <span>{zh ? "通过 workspace 获取登录凭证" : "Obtain a credential via workspace"}</span>
              <button
                type="button"
                className="inline-flex items-center gap-1 text-[11px] text-primary hover:underline"
                onClick={() => void copyText(cliExample, zh ? "已复制命令" : "Copied command")}
              >
                <CopyIcon />
                <span>{t("common.copy")}</span>
              </button>
            </div>
            <pre className="m-0 overflow-x-auto font-mono text-[11px] leading-relaxed text-muted-foreground">
              {cliExample}
            </pre>
          </div>

          <p className="m-0 text-xs leading-relaxed text-muted-foreground">
            {t("settings.signInHelp")}
          </p>
        </div>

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
                            <Badge
                              variant={
                                acc.role === "platform_admin"
                                  ? "info"
                                  : acc.role === "workspace_admin"
                                    ? "success"
                                    : "secondary"
                              }
                              className="h-4 px-1.5 text-[10px]"
                            >
                              {tRole(acc.role)}
                            </Badge>
                          ) : null}
                          {needsRelogin ? (
                            <Badge variant="warning" className="h-4 px-1.5 text-[10px]">
                              {t("auth.expiredShort")}
                            </Badge>
                          ) : null}
                        </span>
                      </span>
                    </button>
                    <Button
                      variant="ghost"
                      size="icon-sm"
                      className="size-6 shrink-0 text-muted-foreground hover:text-destructive"
                      title={t("auth.removeSaved")}
                      aria-label={t("auth.removeSaved")}
                      onClick={() => {
                        removeAccount(acc.id);
                        notify(t("auth.removedToast", { principal: acc.principal }), "info");
                      }}
                    >
                      <CloseIcon />
                    </Button>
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
    { id: "cfg-ssh", label: t("settings.sshCard") },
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
            <SSHKeysCard id="cfg-ssh" />
            <PreferencesCard id="cfg-prefs" />
            <APIServerCard id="cfg-gateway" fleet={fleet} />
            <PlatformCapabilitiesCard id="cfg-caps" fleet={fleet} />
            <CLICard id="cfg-cli" fleet={fleet} workspace={workspace} />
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

function SSHKeysCard({ id }: { id: string }) {
  const { t, locale } = useI18n();
  const zh = locale === "zh";
  const [keys, setKeys] = useState<string[]>(() => storedSshKeys());
  const [draft, setDraft] = useState("");
  const [error, setError] = useState("");

  useEffect(() => subscribeSshKeys(() => setKeys(storedSshKeys())), []);

  const handleAdd = () => {
    setError("");
    const res = addSshKey(draft, zh);
    if (res.error) {
      setError(res.error);
      return;
    }
    setKeys(res.keys);
    setDraft("");
    notify(
      res.added > 0
        ? zh
          ? `已保存 ${res.added} 条 SSH 公钥，新建开发机将自动填充`
          : `Saved ${res.added} SSH public key(s) for DevBox auto-fill`
        : zh
          ? "该 SSH 公钥已在列表中"
          : "SSH public key already saved",
      "success",
    );
  };

  return (
    <ConfigSection
      id={id}
      visualId="sshgateways"
      title={t("settings.sshCard")}
      configured={keys.length > 0}
      statusLabel={
        keys.length > 0
          ? zh
            ? `已保存 ${keys.length} 条公钥`
            : `${keys.length} saved`
          : t("settings.notConfigured")
      }
    >
      <div className="flex flex-col gap-3">
        <p className="m-0 text-xs leading-relaxed text-muted-foreground">
          {zh
            ? "在此保存您的常用 OpenSSH 公钥（仅存于当前浏览器 localStorage，绝不上传私钥）。每次新建 DevBox 时会自动填入 SSH 公钥栏，实现创建即支持本地 SSH / VS Code / Cursor 免密直连。"
            : "Store your OpenSSH public key(s) locally in browser localStorage (never paste private keys). Every new DevBox form automatically pre-fills them for instant SSH, VS Code, and Cursor Remote-SSH access."}
        </p>

        {error ? <Notice kind="error" message={error} /> : null}

        <div className="flex flex-col gap-1.5">
          <Label htmlFor="ssh-pubkey-input">{t("settings.sshAddLabel")}</Label>
          <div className="flex flex-col gap-2 sm:flex-row sm:items-start">
            <Textarea
              id="ssh-pubkey-input"
              rows={2}
              className="flex-1 font-mono text-xs"
              spellCheck={false}
              placeholder="ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAI... alice@macbook"
              value={draft}
              onChange={(ev) => setDraft(ev.target.value)}
            />
            <Button size="sm" disabled={!draft.trim()} onClick={handleAdd}>
              {t("settings.sshAddBtn")}
            </Button>
          </div>
        </div>

        {keys.length === 0 ? (
          <div className="rounded-lg border border-dashed border-border/80 bg-muted/20 px-3 py-2.5 text-xs text-muted-foreground">
            {zh
              ? "暂未保存公钥。可在本地终端运行 `cat ~/.ssh/id_ed25519.pub` 复制并粘贴到上方。"
              : "No keys saved yet. Run `cat ~/.ssh/id_ed25519.pub` locally and paste above."}
          </div>
        ) : (
          <div className="flex flex-col gap-1.5">
            {keys.map((k) => {
              const info = sshKeyDisplay(k);
              return (
                <div
                  key={k}
                  className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-border/70 bg-muted/25 px-3 py-2 text-xs"
                >
                  <div className="flex flex-wrap items-center gap-2 min-w-0">
                    <Badge variant="secondary" className="font-mono text-[10.5px]">
                      {info.algo}
                    </Badge>
                    <span className="font-mono text-muted-foreground">{info.preview}</span>
                    {info.comment ? (
                      <span className="truncate font-medium text-foreground">{info.comment}</span>
                    ) : null}
                  </div>
                  <div className="flex items-center gap-1.5">
                    <Button
                      variant="ghost"
                      size="sm"
                      onClick={() => void copyText(k, zh ? "已复制公钥" : "Copied public key")}
                    >
                      <CopyIcon />
                    </Button>
                    <Button
                      variant="ghost"
                      size="sm"
                      className="text-destructive"
                      onClick={() => {
                        setKeys(removeSshKey(k));
                        notify(zh ? "已移除 SSH 公钥" : "Removed SSH public key", "info");
                      }}
                    >
                      {t("settings.sshRemoveBtn")}
                    </Button>
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </div>
    </ConfigSection>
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
  const activeKind = storedAccountKind();
  const activeClaims = decodeJwtClaims(storedKey());

  const supportedModes: string[] = [];
  if (methods?.workspace?.enabled !== false) {
    supportedModes.push("Workspace TokenReview");
  }
  if (methods?.oidc?.enabled) {
    supportedModes.push("OIDC SSO");
  }
  if (methods?.key !== false) {
    supportedModes.push("API Key");
  }
  if (methods?.anonymous) {
    supportedModes.push(zh ? "匿名" : "Anonymous");
  }
  const credentialMode = supportedModes.join(" · ") || "Workspace TokenReview";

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
      visualId="users"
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
        <DetailItem
          label={zh ? "当前凭证类型" : "Active credential"}
          mono
          value={
            activeClaims?.saNamespace && activeClaims?.saName
              ? `${activeClaims.saNamespace}/${activeClaims.saName}`
              : activeKind === "oidc"
                ? "OIDC JWT"
                : storedKey()
                  ? "API Key / Bearer"
                  : methods?.anonymous
                    ? "anonymous"
                    : "—"
          }
        />
        <DetailItem label={zh ? "网关认证通道" : "Gateway auth"} value={credentialMode} />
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
        {activeClaims?.exp ? (
          <DetailItem
            label={zh ? "Token 到期时间" : "Token expires"}
            mono
            value={formatEpoch(activeClaims.exp, locale) ?? "—"}
          />
        ) : null}
      </DetailGrid>
      <p className="m-0 text-xs leading-relaxed text-muted-foreground">
        {zh
          ? "kubeport 是纯无状态网关：不自建用户库或会话表，直接通过 Kubernetes TokenReview + ServiceAccount UID 实时校验 workspace 子项目签发的 Tier-1/Tier-2 身份令牌。"
          : "kubeport is strictly stateless: it maintains no user database or session store, verifying workspace Tier-1/Tier-2 ServiceAccount tokens directly via Kubernetes TokenReview and live SA UID checks."}
      </p>
    </ConfigSection>
  );
}

function APIKeyCard({ id, fleet }: { id: string; fleet: ViewProps["fleet"] }) {
  const { t, locale } = useI18n();
  const zh = locale === "zh";
  const [value, setValue] = useState(() => storedKey());
  const [saved, setSaved] = useState<"none" | "stored" | "cleared">("none");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const fileRef = useRef<HTMLInputElement | null>(null);

  useEffect(
    () =>
      subscribeKey(() => {
        setValue(storedKey());
      }),
    [],
  );

  const save = async (raw: string) => {
    setError("");
    const trimmed = raw.trim();
    if (!trimmed) {
      setValue("");
      storeKey("");
      setSaved("cleared");
      return;
    }
    setBusy(true);
    try {
      const extracted = extractCredentialFromInput(trimmed);
      if (!extracted) {
        setError(t("auth.enterAccountErr"));
        return;
      }
      const verified = await verifyToken(extracted.token);
      if (!verified) {
        setError(
          zh
            ? "网关未识别该凭证，请确认已配置鉴权。"
            : "The gateway did not authenticate this credential.",
        );
        return;
      }
      const caps = getRoleCapabilities(verified);
      const principal = verified.principal || verified.user || extracted.claims?.saName || "authenticated";
      const expiresAt =
        extracted.claims?.exp && Number.isFinite(extracted.claims.exp)
          ? new Date(extracted.claims.exp * 1000).toISOString()
          : undefined;
      upsertAccount({
        principal,
        token: extracted.token,
        kind: extracted.kind === "workspace" ? "workspace" : "apikey",
        role: caps.role,
        workspaces: verified.workspaces,
        expiresAt,
        invalid: false,
      });
      if (!caps.canViewAllScopes) {
        const preferredNs =
          extracted.namespace && verified.workspaces?.includes(extracted.namespace)
            ? extracted.namespace
            : verified.workspaces?.[0] ?? "";
        storeWorkspace(preferredNs);
      }
      setValue(extracted.token);
      storeKey(extracted.token);
      setSaved("stored");
      navigate(landingRoute(fleet.version));
    } catch (err) {
      const d = describe(err);
      setError(d.hint ? `${d.message} — ${d.hint}` : d.message);
    } finally {
      setBusy(false);
    }
  };

  const clear = async () => {
    setError("");
    setValue("");
    await logout();
    setSaved("cleared");
  };

  return (
    <ConfigSection
      id={id}
      visualId="users"
      title={t("settings.apiKeyCard")}
      configured={Boolean(value)}
      actions={
        <>
          <input
            ref={fileRef}
            type="file"
            accept=".kubeconfig,.yaml,.yml,.json,.txt,.token,*"
            className="hidden"
            onChange={async (ev) => {
              const file = ev.target.files?.[0];
              ev.target.value = "";
              if (!file) return;
              const text = await file.text();
              await save(text);
            }}
          />
          <Button variant="outline" size="sm" disabled={busy} onClick={() => fileRef.current?.click()}>
            <UploadIcon className="h-3.5 w-3.5" aria-hidden="true" />
            <span>{zh ? "导入 Kubeconfig" : "Import kubeconfig"}</span>
          </Button>
          {value ? (
            <Button variant="outline" size="sm" disabled={busy} onClick={() => void clear()}>
              {t("common.clear")}
            </Button>
          ) : null}
          <Button size="sm" disabled={busy} onClick={() => void save(value)}>
            {busy ? t("auth.signingIn") : t("common.save")}
          </Button>
        </>
      }
    >
      <div className="flex flex-col gap-2.5">
        {error ? <Notice kind="error" message={error} /> : null}
        <div className="flex max-w-[640px] flex-col gap-1.5">
          <Label htmlFor="api-key">{t("settings.apiKeyLabel")}</Label>
          <Textarea
            id="api-key"
            rows={3}
            className="font-mono text-xs"
            placeholder="eyJhbGciOi... / apiVersion: v1 (kubeconfig) / kp_sk_…"
            aria-label={t("settings.apiKeyLabel")}
            value={value}
            autoComplete="off"
            spellCheck={false}
            onChange={(ev) => setValue(ev.target.value)}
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
      actions={
        version ? (
          <div className="flex items-center gap-2">
            <Button variant="outline" size="sm" render={<a href="/docs" target="_blank" rel="noreferrer" />}>
              <DocBookIcon />
              <span>{zh ? "OpenAPI 文档" : "API Docs"}</span>
            </Button>
            <Button variant="ghost" size="sm" render={<a href="/v1/openapi.json" target="_blank" rel="noreferrer" />}>
              <span className="font-mono text-xs">openapi.json</span>
            </Button>
          </div>
        ) : undefined
      }
    >
      {error && !version ? (
        <APIServerError message={error} />
      ) : version ? (
        <DetailGrid columns={3}>
          <DetailItem label={t("settings.gwCluster")} value={clusterLabel} mono />
          <DetailItem label={t("settings.gwVersion")} value={version.version ?? "—"} mono />
          {version.commit ? (
            <DetailItem label="Commit" value={version.commit.slice(0, 12)} mono />
          ) : null}
          {version.buildDate ? (
            <DetailItem label={zh ? "构建时间" : "Built"} value={version.buildDate} mono />
          ) : null}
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

function PlatformCapabilitiesCard({ id, fleet }: { id: string; fleet?: ViewProps["fleet"] }) {
  const { t, locale } = useI18n();
  const zh = locale === "zh";
  const clusterCaps = fleet?.clusterCapabilities;
  const moduleEntries = useMemo(
    () =>
      clusterCaps
        ? Object.entries(clusterCaps.modules).sort(([a], [b]) => a.localeCompare(b))
        : [],
    [clusterCaps],
  );
  const featureEntries = useMemo(
    () =>
      clusterCaps
        ? Object.entries(clusterCaps.features).sort(([a], [b]) => a.localeCompare(b))
        : [],
    [clusterCaps],
  );
  const defaults = clusterCaps?.defaults;
  const installedCount = moduleEntries.filter(([, on]) => on).length;

  return (
    <ConfigSection
      id={id}
      visualId="overview"
      title={t("settings.capCard")}
      configured={Boolean(clusterCaps)}
      statusLabel={
        clusterCaps
          ? zh
            ? `已探测 ${installedCount}/${moduleEntries.length} 模块`
            : `${installedCount}/${moduleEntries.length} modules`
          : t("layer.l1Short")
      }
    >
      {clusterCaps ? (
        <div className="flex flex-col gap-4">
          <div className="flex flex-col gap-1.5">
            <div className="text-xs font-medium text-muted-foreground">
              {zh ? "集群算子与生态模块 (/v1/capabilities · modules)" : "Installed Operator & Ecosystem Modules"}
            </div>
            <div className="flex flex-wrap gap-1.5">
              {moduleEntries.map(([name, active]) => (
                <Badge
                  key={name}
                  variant={active ? "secondary" : "outline"}
                  className={`font-mono text-[11px] ${active ? "" : "opacity-50"}`.trim()}
                >
                  {active ? "● " : "○ "}
                  {name}
                </Badge>
              ))}
            </div>
          </div>

          <div className="flex flex-col gap-1.5">
            <div className="text-xs font-medium text-muted-foreground">
              {zh ? "网关特性开关 (features)" : "Enabled Gateway Features"}
            </div>
            <div className="flex flex-wrap gap-1.5">
              {featureEntries.map(([name, active]) => (
                <Badge
                  key={name}
                  variant={active ? "info" : "outline"}
                  className={`font-mono text-[11px] ${active ? "" : "opacity-50"}`.trim()}
                >
                  {name}
                </Badge>
              ))}
            </div>
          </div>

          {defaults &&
          (defaults.storageClass ||
            defaults.sharedStorageClass ||
            defaults.registry ||
            defaults.trashRetention ||
            defaults.ingressDomain ||
            defaults.sshGatewayName) ? (
            <div className="flex flex-col gap-1.5">
              <div className="text-xs font-medium text-muted-foreground">
                {zh ? "平台默认值 (defaults)" : "Platform Defaults"}
              </div>
              <DetailGrid columns={3}>
                {defaults.storageClass ? (
                  <DetailItem label={zh ? "默认存储类" : "StorageClass"} value={defaults.storageClass} mono />
                ) : null}
                {defaults.sharedStorageClass ? (
                  <DetailItem label={zh ? "共享存储类" : "Shared StorageClass"} value={defaults.sharedStorageClass} mono />
                ) : null}
                {defaults.registry ? (
                  <DetailItem label={zh ? "镜像仓库" : "Registry"} value={defaults.registry} mono />
                ) : null}
                {defaults.trashRetention ? (
                  <DetailItem label={zh ? "回收站保留期" : "Trash Retention"} value={defaults.trashRetention} mono />
                ) : null}
                {defaults.ingressDomain ? (
                  <DetailItem
                    label={zh ? "入口域名" : "Ingress Domain"}
                    value={
                      defaults.ingressPort
                        ? `${defaults.ingressDomain}:${defaults.ingressPort}`
                        : defaults.ingressDomain
                    }
                    mono
                  />
                ) : null}
                {defaults.sshGatewayName ? (
                  <DetailItem
                    label={zh ? "SSH 网关" : "SSH Gateway"}
                    value={
                      defaults.sshGatewayNamespace
                        ? `${defaults.sshGatewayNamespace}/${defaults.sshGatewayName}`
                        : defaults.sshGatewayName
                    }
                    mono
                  />
                ) : null}
              </DetailGrid>
            </div>
          ) : null}
        </div>
      ) : (
        <div className="divide-y divide-border/60">
          {[
            { label: t("settings.capRow1"), badge: t("settings.capActive"), tone: "ready" as const },
            { label: t("settings.capRow2"), badge: t("settings.capActive"), tone: "ready" as const },
            { label: t("settings.capRow4"), badge: t("settings.capActive"), tone: "ready" as const },
            { label: t("settings.capRow5"), badge: t("settings.capEdge"), tone: "live" as const },
            { label: t("settings.capRow6"), badge: t("settings.capL3"), tone: "live" as const },
          ].map((r) => (
            <div key={r.label} className="flex items-center justify-between gap-3 py-2.5 first:pt-0 last:pb-0">
              <span className="text-[13px] text-foreground">{r.label}</span>
              <Pill label={r.badge} tone={r.tone} />
            </div>
          ))}
        </div>
      )}
    </ConfigSection>
  );
}

function CLICard({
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
  const [stsWs, setStsWs] = useState(() => workspace || fleet.workspaces[0] || "");
  const [stsAudience, setStsAudience] = useState("ssh-gateway");
  const [stsScope, setStsScope] = useState("ssh:connect");
  const [stsTTL, setStsTTL] = useState("900");
  const [stsBusy, setStsBusy] = useState(false);
  const [stsError, setStsError] = useState("");
  const [stsResult, setStsResult] = useState<STSTokenResponse | null>(null);

  useEffect(() => {
    if (!stsWs && (workspace || fleet.workspaces[0])) {
      setStsWs(workspace || fleet.workspaces[0] || "");
    }
  }, [stsWs, workspace, fleet.workspaces]);

  const handleMintSTS = async () => {
    setStsError("");
    setStsBusy(true);
    try {
      const ttl = Number.parseInt(stsTTL, 10);
      const res = await mintSTSToken(stsWs, {
        audience: stsAudience.trim() || undefined,
        scope: stsScope.trim() || undefined,
        ttlSeconds: Number.isFinite(ttl) && ttl > 0 ? ttl : undefined,
      });
      setStsResult(res);
      notify(zh ? "已签发短期数据面 STS 令牌" : "Minted short-lived data-plane STS token", "success");
    } catch (err) {
      const d = describe(err);
      setStsError(d.hint ? `${d.message} — ${d.hint}` : d.message);
    } finally {
      setStsBusy(false);
    }
  };

  const snippet =
    "# 1. Export kubeconfig or mint a bound Workspace ServiceAccount token via kubectl ws\n" +
    "kubectl ws access kubeconfig -n <workspace> <subject> > ~/.kube/kubeport.yaml\n" +
    "TOKEN=$(kubectl -n workspace-accounts create token wsn-<workspace>-<subject> --duration=12h)\n\n" +
    "# 2. Query kp-apiserver OpenAPI 3.1 REST endpoints directly\n" +
    'curl -sS -H "Authorization: Bearer $TOKEN" ' +
    window.location.origin +
    "/v1/whoami\n" +
    'curl -sS -X POST -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \\\n' +
    '  -d \'{"namespace":"<workspace>","audience":"ssh-gateway","scope":"ssh:connect"}\' \\\n  ' +
    window.location.origin +
    "/v1/sts/token";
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
          onClick={() => void copyText(snippet, zh ? "已复制 CLI 命令" : "Copied CLI snippet")}
        >
          <CopyIcon />
          <span>{t("common.copy")}</span>
        </Button>
      }
    >
      <div className="flex flex-col gap-4">
        <pre className="m-0 overflow-x-auto rounded-lg border border-border bg-muted/40 p-3 font-mono text-xs leading-relaxed">
          {snippet}
        </pre>

        <div className="rounded-lg border border-border/80 bg-muted/20 p-3.5">
          <div className="mb-2 text-xs font-medium text-foreground">
            {zh
              ? "签发短期数据面 STS 令牌 (POST /v1/sts/token · Ed25519 JWT)"
              : "Mint Short-Lived Data-Plane STS Token (POST /v1/sts/token · Ed25519 JWT)"}
          </div>
          <div className="grid grid-cols-1 items-end gap-2.5 sm:grid-cols-2 lg:grid-cols-5">
            <div className="flex flex-col gap-1">
              <Label htmlFor="sts-ws" className="text-xs">
                {zh ? "工作空间" : "Workspace"}
              </Label>
              {fleet.workspaces.length > 0 ? (
                <NativeSelect
                  id="sts-ws"
                  value={stsWs}
                  disabled={stsBusy}
                  onChange={(e) => setStsWs(e.target.value)}
                >
                  {fleet.capabilities.isPlatformAdmin ? (
                    <option value="">{zh ? "（不限定命名空间）" : "(cluster-wide)"}</option>
                  ) : null}
                  {fleet.workspaces.map((ws) => (
                    <option key={ws} value={ws}>
                      {ws}
                    </option>
                  ))}
                </NativeSelect>
              ) : (
                <Input
                  id="sts-ws"
                  className="h-8 font-mono text-xs"
                  placeholder="team-a"
                  value={stsWs}
                  disabled={stsBusy}
                  onChange={(e) => setStsWs(e.target.value)}
                />
              )}
            </div>
            <div className="flex flex-col gap-1">
              <Label htmlFor="sts-aud" className="text-xs">
                {zh ? "受众 (audience)" : "Audience"}
              </Label>
              <Input
                id="sts-aud"
                className="h-8 font-mono text-xs"
                placeholder="ssh-gateway / fileserver / metrics"
                value={stsAudience}
                disabled={stsBusy}
                onChange={(e) => setStsAudience(e.target.value)}
              />
            </div>
            <div className="flex flex-col gap-1">
              <Label htmlFor="sts-scope" className="text-xs">
                {zh ? "作用域 (scope)" : "Scope"}
              </Label>
              <Input
                id="sts-scope"
                className="h-8 font-mono text-xs"
                placeholder={fleet.capabilities.isWorkspaceViewer ? "files:ro / metrics:read" : "files:rw / ssh:connect"}
                value={stsScope}
                disabled={stsBusy}
                onChange={(e) => setStsScope(e.target.value)}
              />
            </div>
            <div className="flex flex-col gap-1">
              <Label htmlFor="sts-ttl" className="text-xs">
                {zh ? "有效期（秒）" : "TTL (seconds)"}
              </Label>
              <Input
                id="sts-ttl"
                type="number"
                min={60}
                max={3600}
                className="h-8 font-mono text-xs"
                value={stsTTL}
                disabled={stsBusy}
                onChange={(e) => setStsTTL(e.target.value)}
              />
            </div>
            <div>
              <Button size="sm" className="w-full" disabled={stsBusy} onClick={() => void handleMintSTS()}>
                {stsBusy ? (zh ? "签发中…" : "Minting…") : zh ? "签发 STS JWT" : "Mint STS JWT"}
              </Button>
            </div>
          </div>

          {stsError ? (
            <div className="mt-2.5">
              <Notice kind="error" message={stsError} />
            </div>
          ) : null}

          {stsResult ? (
            <div className="mt-2.5 flex flex-col gap-1.5 rounded border border-emerald-500/40 bg-emerald-500/5 p-2.5 text-xs">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="font-mono text-[11px] text-muted-foreground">
                  {stsResult.tokenType} · {stsResult.expiresIn}s
                  {stsResult.expiresAt ? ` · ${zh ? "到期" : "expires"} ${stsResult.expiresAt}` : ""}
                  {stsResult.kid ? ` · kid=${stsResult.kid}` : ""}
                </span>
                <Button
                  variant="outline"
                  size="sm"
                  onClick={() => void copyText(stsResult.accessToken, zh ? "STS 令牌" : "STS token")}
                >
                  <CopyIcon />
                  <span>{zh ? "复制 JWT" : "Copy JWT"}</span>
                </Button>
              </div>
              <pre className="m-0 overflow-x-auto rounded bg-background/80 p-2 font-mono text-[11px] break-all whitespace-pre-wrap">
                {stsResult.accessToken}
              </pre>
            </div>
          ) : null}
        </div>
      </div>
    </PageSection>
  );
}

function APIServerError({ message }: { message: string }) {
  const e = describe(new Error(message));
  return <Notice kind="error" message={e.message} hint={e.hint ?? e.code} />;
}
