import { useEffect, useState } from "react";
import { KeyRoundIcon, LoaderCircleIcon, ShieldCheckIcon, UserRoundIcon } from "lucide-react";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import type { AuthConfig, VersionInfo } from "@/api";
import { keyAccountId, saveAccount } from "@/auth";
import { useI18n } from "@/i18n";
import { startOIDCLogin, verifyToken } from "@/oidc";

export function LoginPage({
  config,
  version,
  initialError,
  onSignedIn,
}: {
  config?: AuthConfig;
  version?: VersionInfo;
  initialError?: string;
  onSignedIn: () => void;
}) {
  const { t } = useI18n();
  const [token, setToken] = useState("");
  const [label, setLabel] = useState("");
  const [busy, setBusy] = useState<"key" | "oidc" | "anonymous" | null>(null);
  const [error, setError] = useState<string | undefined>(initialError);
  const oidc = config?.oidc;

  useEffect(() => {
    try {
      const stored = sessionStorage.getItem("kp.oidc.error");
      if (stored) {
        sessionStorage.removeItem("kp.oidc.error");
        setError((current) => current ?? t("login.oidcError", { message: stored }));
      }
    } catch {
      /* ignore */
    }
  }, [t]);

  async function submitKey() {
    const trimmed = token.trim();
    if (!trimmed) {
      return;
    }
    setBusy("key");
    setError(undefined);
    try {
      const who = await verifyToken(trimmed);
      saveAccount({
        id: keyAccountId(trimmed),
        label: label.trim() || who.user,
        kind: "key",
        token: trimmed,
        user: who.user,
      });
      onSignedIn();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(null);
    }
  }

  async function startOIDC() {
    if (!oidc) {
      return;
    }
    setBusy("oidc");
    setError(undefined);
    try {
      await startOIDCLogin(oidc);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
      setBusy(null);
    }
  }

  function enterAnonymous() {
    saveAccount({
      id: "anonymous",
      label: t("login.accountKind.anonymous"),
      kind: "anonymous",
    });
    onSignedIn();
  }

  return (
    <div className="flex min-h-dvh flex-col bg-background">
      <div className="flex flex-1 items-center justify-center px-4 py-10">
        <div className="w-full max-w-[420px]">
          <div className="mb-6 flex flex-col items-center gap-2 text-center">
            <div className="flex h-11 w-11 items-center justify-center rounded-xl border border-border bg-card shadow-xs">
              <ShieldCheckIcon className="h-5 w-5 text-primary" aria-hidden="true" />
            </div>
            <h1 className="text-[17px] font-semibold tracking-tight text-foreground">
              {t("login.title")}
            </h1>
            <p className="max-w-sm text-xs leading-relaxed text-muted-foreground">
              {t("login.description")}
            </p>
          </div>

          <Card className="gap-0 overflow-hidden p-0">
            <div className="flex flex-col gap-4 p-5">
              {error ? (
                <Alert variant="destructive">
                  <AlertTitle>{t("common.error")}</AlertTitle>
                  <AlertDescription className="break-words">{error}</AlertDescription>
                </Alert>
              ) : null}

              <div className="flex flex-col gap-1.5">
                <Label htmlFor="kp-api-key">{t("login.apiKey")}</Label>
                <Input
                  id="kp-api-key"
                  type="password"
                  autoComplete="off"
                  spellCheck={false}
                  placeholder={t("login.apiKeyPlaceholder")}
                  value={token}
                  onChange={(event) => setToken(event.target.value)}
                  onKeyDown={(event) => {
                    if (event.key === "Enter") {
                      void submitKey();
                    }
                  }}
                />
                <p className="text-[11.5px] leading-relaxed text-muted-foreground">
                  {t("login.apiKeyHint")}
                </p>
              </div>

              <div className="flex flex-col gap-1.5">
                <Label htmlFor="kp-api-label">{t("login.labelOptional")}</Label>
                <Input
                  id="kp-api-label"
                  value={label}
                  onChange={(event) => setLabel(event.target.value)}
                  placeholder="platform-admin"
                />
              </div>

              <Button
                className="w-full"
                disabled={!token.trim() || busy !== null}
                onClick={() => void submitKey()}
              >
                {busy === "key" ? (
                  <LoaderCircleIcon className="h-4 w-4 animate-spin" />
                ) : (
                  <KeyRoundIcon className="h-4 w-4" />
                )}
                {busy === "key" ? t("login.signingIn") : t("login.signIn")}
              </Button>

              {oidc?.enabled ? (
                <Button variant="outline" className="w-full" disabled={busy !== null} onClick={() => void startOIDC()}>
                  {busy === "oidc" ? (
                    <LoaderCircleIcon className="h-4 w-4 animate-spin" />
                  ) : (
                    <UserRoundIcon className="h-4 w-4" />
                  )}
                  {t("login.oidc")}
                </Button>
              ) : null}

              {config?.anonymous ? (
                <div className="flex flex-col gap-2 border-t border-border/60 pt-4">
                  <Button variant="ghost" className="w-full" disabled={busy !== null} onClick={enterAnonymous}>
                    {t("login.anonymous")}
                  </Button>
                  <p className="text-center text-[11.5px] leading-relaxed text-muted-foreground">
                    {t("login.anonymousHint")}
                  </p>
                </div>
              ) : null}
            </div>
          </Card>

          <p className="mt-5 text-center text-[11.5px] text-muted-foreground">
            {version?.brand || "kubeport"} {version?.version ? `· ${version.version}` : ""}
            {version?.cluster ? ` · ${version.cluster}` : ""}
          </p>
        </div>
      </div>
    </div>
  );
}
