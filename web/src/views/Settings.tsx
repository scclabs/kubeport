import type { ReactNode } from "react";
import { ExternalLinkIcon, LanguagesIcon, MonitorIcon, MoonIcon, SunIcon } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { DetailGrid, DetailItem } from "@/components/console/detail";
import { Page, PageBody, PageHeader, PageSection } from "@/components/console/page";
import { useI18n, type Lang } from "@/i18n";
import { useTheme, type ThemeMode } from "@/theme";
import { useSession } from "@/session";
import { accountLabel, listAccounts, removeAccount, setActiveAccount } from "@/auth";
import { cn } from "@/lib/utils";

export function SettingsPage() {
  const { t, lang, setLang } = useI18n();
  const [theme, setTheme] = useTheme();
  const session = useSession();
  const accounts = listAccounts();

  return (
    <Page>
      <PageHeader title={t("settings.title")} description={t("settings.description")} />
      <PageBody>
        <PageSection title={t("settings.appearance")}>
          <div className="flex flex-col gap-4">
            <div className="flex flex-wrap items-center justify-between gap-3">
              <span className="text-[13px] text-foreground">{t("settings.theme")}</span>
              <div className="flex items-center gap-1.5">
                {(
                  [
                    ["system", t("settings.theme.system"), <MonitorIcon key="s" className="h-3.5 w-3.5" />],
                    ["light", t("settings.theme.light"), <SunIcon key="l" className="h-3.5 w-3.5" />],
                    ["dark", t("settings.theme.dark"), <MoonIcon key="d" className="h-3.5 w-3.5" />],
                  ] as Array<[ThemeMode, string, ReactNode]>
                ).map(([mode, label, icon]) => (
                  <Button
                    key={mode}
                    variant={theme === mode ? "default" : "outline"}
                    size="sm"
                    onClick={() => setTheme(mode)}
                  >
                    {icon}
                    {label}
                  </Button>
                ))}
              </div>
            </div>
            <div className="flex flex-wrap items-center justify-between gap-3">
              <span className="flex items-center gap-1.5 text-[13px] text-foreground">
                <LanguagesIcon className="h-3.5 w-3.5 text-muted-foreground" />
                {t("settings.language")}
              </span>
              <div className="flex items-center gap-1.5">
                {(
                  [
                    ["zh", "简体中文"],
                    ["en", "English"],
                  ] as Array<[Lang, string]>
                ).map(([value, label]) => (
                  <Button
                    key={value}
                    variant={lang === value ? "default" : "outline"}
                    size="sm"
                    onClick={() => setLang(value)}
                  >
                    {label}
                  </Button>
                ))}
              </div>
            </div>
          </div>
        </PageSection>

        <PageSection title={t("settings.identity")}>
          <DetailGrid columns={3}>
            <DetailItem label={t("common.name")} value={session.whoami.user} mono />
            <DetailItem label={t("settings.principal")} value={session.whoami.principal} mono />
            <DetailItem label={t("settings.keyId")} value={session.whoami.keyID} mono />
            <DetailItem
              label={t("settings.namespaces")}
              value={
                session.whoami.namespaces && session.whoami.namespaces.length > 0
                  ? session.whoami.namespaces.join(", ")
                  : session.whoami.isClusterAdmin
                    ? "* (cluster admin)"
                    : "—"
              }
              mono
            />
            <DetailItem
              label={t("settings.scopes")}
              value={session.whoami.scopes && session.whoami.scopes.length > 0 ? session.whoami.scopes.join(", ") : "—"}
              mono
            />
            <DetailItem
              label={t("overview.clusterAdmin")}
              value={session.whoami.isClusterAdmin ? t("common.yes") : t("common.no")}
            />
          </DetailGrid>

          <div className="mt-4 flex flex-col gap-2 border-t border-border/60 pt-4">
            <span className="text-[11.5px] font-medium text-muted-foreground">{t("login.chooseAccount")}</span>
            <div className="flex flex-col divide-y divide-border/60">
              {accounts.items.map((account) => (
                <div key={account.id} className="flex items-center justify-between gap-3 py-2 first:pt-0 last:pb-0">
                  <div className="flex min-w-0 items-center gap-2">
                    <span className="truncate text-[13px] font-medium text-foreground">{accountLabel(account)}</span>
                    <Badge variant="outline" className="text-[10.5px]">
                      {t(`login.accountKind.${account.kind}`)}
                    </Badge>
                    {account.id === accounts.activeId ? <Badge variant="success">active</Badge> : null}
                  </div>
                  <div className="flex items-center gap-1.5">
                    {account.id !== accounts.activeId ? (
                      <Button variant="ghost" size="sm" onClick={() => { setActiveAccount(account.id); session.reloadIdentity(); }}>
                        {t("login.switchAccount")}
                      </Button>
                    ) : null}
                    <Button
                      variant="ghost"
                      size="sm"
                      className={cn("text-muted-foreground hover:text-destructive")}
                      onClick={() => { removeAccount(account.id); session.reloadIdentity(); }}
                    >
                      {t("common.delete")}
                    </Button>
                  </div>
                </div>
              ))}
              {accounts.items.length === 0 ? <span className="text-xs text-muted-foreground">{t("common.empty")}</span> : null}
            </div>
          </div>
        </PageSection>

        <PageSection title={t("settings.cluster")}>
          <DetailGrid columns={3}>
            <DetailItem label={t("overview.cluster")} value={session.version?.cluster ?? session.capabilities?.cluster} mono />
            <DetailItem label={t("settings.version")} value={session.version?.version} mono />
            <DetailItem label={t("settings.commit")} value={session.version?.commit} mono />
            <DetailItem label={t("settings.buildDate")} value={session.version?.buildDate} mono />
            <DetailItem label="brand" value={session.version?.brand} />
          </DetailGrid>
          <div className="mt-4 flex flex-wrap gap-2 border-t border-border/60 pt-4">
            <Button variant="outline" size="sm" onClick={() => window.open("/docs", "_blank", "noreferrer")}>
              <ExternalLinkIcon className="h-3.5 w-3.5" />
              {t("settings.docs")}
            </Button>
            <Button variant="outline" size="sm" onClick={() => window.open("/v1/openapi.json?installed=true", "_blank", "noreferrer")}>
              <ExternalLinkIcon className="h-3.5 w-3.5" />
              {t("settings.api")}
            </Button>
          </div>
        </PageSection>

        <PageSection title={t("settings.modules")}>
          <div className="flex flex-wrap gap-1.5">
            {Object.entries(session.capabilities?.modules ?? {})
              .sort(([a], [b]) => a.localeCompare(b))
              .map(([name, enabled]) => (
                <Badge key={name} variant={enabled ? "success" : "outline"} className="font-mono text-[11px]">
                  {name}
                </Badge>
              ))}
          </div>
        </PageSection>

        <PageSection title={t("settings.defaults")}>
          <DetailGrid columns={3}>
            <DetailItem label="storageClass" value={session.capabilities?.defaults.storageClass} mono />
            <DetailItem label="sharedStorageClass" value={session.capabilities?.defaults.sharedStorageClass} mono />
            <DetailItem label="registry" value={session.capabilities?.defaults.registry} mono />
            <DetailItem label="ingressDomain" value={session.capabilities?.defaults.ingressDomain} mono />
            <DetailItem label="trashRetention" value={session.capabilities?.defaults.trashRetention} mono />
            <DetailItem label="sshGateway" value={session.capabilities?.defaults.sshGatewayName} mono />
          </DetailGrid>
        </PageSection>
      </PageBody>
    </Page>
  );
}
