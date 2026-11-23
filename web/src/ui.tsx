/**
 * Shared Volcengine Machine Learning Platform (Arco Design) UI primitives:
 *   - PageHeader & ViewToolbar
 *   - CardSubTabs (Arco card-style sub-tabs with 2px #1664ff top active bar)
 *   - ActionFilterBar, InlineFilterTabs & CompositeSearch (`[名称 ▾ | 搜索… 🔍]`)
 *   - StatusBadge (icon + localized phase text) & flat Arco Pill tags
 *   - VolcEmptyState (`EMPTY` illustration + lightbulb helper box)
 *   - TablePagination (`共 N 条  < [1] >  [10 条/页 ▾]`)
 *   - Notices, KPI Metric cards, and capacity Meters.
 */

import type { ReactNode } from "react";
import type { Cluster } from "./api";
import type { Fleet } from "./viewprops";
import {
  EmptyDocIcon,
  HamburgerIcon,
  LightbulbIcon,
  PauseIcon,
  PlayIcon,
  RefreshIcon,
  SearchIcon,
  StatusGlyph,
} from "./icons";
import { useI18n } from "./i18n";

export type Tone = "ready" | "degraded" | "failed" | "live" | "";

/** phaseTone maps a ManagedCluster phase onto a visual tone. */
export function phaseTone(phase: string): Tone {
  switch (phase) {
    case "Ready":
      return "ready";
    case "Degraded":
    case "Pending":
      return "degraded";
    case "Unhealthy":
    case "Failed":
      return "failed";
    default:
      return "";
  }
}

/** phaseToneForObject maps a CRD's `status.phase` onto a semantic tone. */
export function phaseToneForObject(phase: string): Tone {
  switch (phase.toLowerCase()) {
    case "running":
    case "ready":
    case "succeeded":
    case "bound":
    case "active":
    case "healthy":
    case "online":
      return "ready";
    case "pending":
    case "queued":
    case "starting":
    case "suspended":
    case "stopped":
    case "paused":
    case "building":
    case "provisioning":
    case "draining":
      return "degraded";
    case "failed":
    case "error":
    case "unhealthy":
    case "terminated":
    case "offline":
      return "failed";
    default:
      return "";
  }
}

/**
 * StatusBadge renders Volcengine MLP's table status cell:
 * a solid semantic status icon (`#1664ff` for Running, `#00b42a` for Ready/Active,
 * `#ff7d00` for Pending/Suspended, `#f53f3f` for Failed) + localized text.
 */
export function StatusBadge({ phase, label }: { phase: string; label?: string }) {
  const { tPhase } = useI18n();
  const low = phase.toLowerCase();
  const isRunning = low === "running" || low === "inprogress";
  const objTone = phaseToneForObject(phase);
  const glyphTone = isRunning ? "running" : objTone;
  const text = label ?? tPhase(phase);
  return (
    <span className={`ve-status ${glyphTone}`.trim()}>
      <StatusGlyph tone={glyphTone} />
      <span>{text}</span>
    </span>
  );
}

/** Flat Volcengine Arco tag (`border-radius: 2px~4px`, soft semantic surface). */
export function Pill({ label, tone = "" }: { label: string; tone?: Tone }) {
  return (
    <span className={`pill ${tone}`.trim()}>
      <span className="dot" />
      {label}
    </span>
  );
}

/** ClusterPill prefers live agent state over the last probed phase. */
export function ClusterPill({ cluster }: { cluster: Cluster }) {
  const { locale } = useI18n();
  if (cluster.connectMode === "Tunnel" && !cluster.agentConnected) {
    return <Pill label={locale === "zh" ? "隧道离线" : "agent offline"} tone="degraded" />;
  }
  if (cluster.connectMode === "Tunnel" && cluster.agentConnected) {
    return <Pill label={locale === "zh" ? "隧道在线" : "agent live"} tone="live" />;
  }
  return <Pill label={cluster.phase || "Unknown"} tone={phaseTone(cluster.phase)} />;
}

export function Notice({
  message,
  hint,
  kind = "warning",
  onDismiss,
}: {
  message: string;
  hint?: string;
  kind?: "info" | "warning" | "error";
  onDismiss?: () => void;
}) {
  return (
    <div className={`notice ${kind}`.trim()}>
      <div className="notice-row">
        <span className="notice-dot" aria-hidden="true">
          {kind === "info" ? "i" : "!"}
        </span>
        <div className="notice-content">
          <div className="notice-msg">{message}</div>
          {hint ? <div className="mono muted notice-hint">{hint}</div> : null}
        </div>
        {onDismiss ? (
          <button
            type="button"
            className="notice-close"
            onClick={onDismiss}
            aria-label="Dismiss notice"
          >
            ×
          </button>
        ) : null}
      </div>
    </div>
  );
}

/**
 * Empty renders Volcengine MLP's signature empty state:
 * `EMPTY` folded document illustration + `暂无数据` + optional `💡 您可尝试以下操作` guide box.
 */
export function Empty({
  title,
  body,
  tips,
  action,
  flat,
}: {
  title: string;
  body?: string;
  tips?: ReactNode[];
  action?: ReactNode;
  flat?: boolean;
}) {
  const { t } = useI18n();
  return (
    <div className={`empty ${flat ? "is-flat" : ""}`.trim()}>
      <div className="empty-icon">
        <EmptyDocIcon />
      </div>
      <div className="empty-title">{title}</div>
      {tips && tips.length > 0 ? (
        <div className="ve-empty-guide">
          <div className="ve-empty-guide-head">
            <LightbulbIcon />
            <span>{t("empty.tryFollowing")}</span>
          </div>
          <ul className="ve-empty-guide-list">
            {tips.map((tip, idx) => (
              <li key={idx}>{tip}</li>
            ))}
          </ul>
        </div>
      ) : body ? (
        <div className="empty-tip">{body}</div>
      ) : null}
      {action ? <div className="empty-action">{action}</div> : null}
    </div>
  );
}

export function Metric({
  label,
  value,
  foot,
  accent,
}: {
  label: string;
  value: string;
  foot?: string;
  accent?: "blue" | "indigo" | "green" | "teal";
}) {
  return (
    <div className={`card metric-card ${accent ? `accent-${accent}` : ""}`.trim()}>
      <div className="metric-label eyebrow">{label}</div>
      <div className="metric-value">{value}</div>
      {foot ? <div className="mono faint metric-foot">{foot}</div> : null}
    </div>
  );
}

export function Meter({ label, used, total }: { label: string; used: number; total: number }) {
  const pct = total > 0 ? Math.min(100, Math.round((used / total) * 100)) : 0;
  return (
    <div>
      <div className="meter-row">
        <span className="label">{label}</span>
        <span className="value">
          {used}/{total}
        </span>
      </div>
      <div className="meter">
        <span style={{ width: `${pct}%` }} />
      </div>
    </div>
  );
}

export function timeAgo(iso?: string): string {
  if (!iso) {
    return "—";
  }
  const then = new Date(iso).getTime();
  if (Number.isNaN(then)) {
    return "—";
  }
  const seconds = Math.max(0, Math.round((Date.now() - then) / 1000));
  if (seconds < 60) {
    return `${seconds}s`;
  }
  if (seconds < 3600) {
    return `${Math.round(seconds / 60)}m`;
  }
  if (seconds < 86400) {
    return `${Math.round(seconds / 3600)}h`;
  }
  return `${Math.round(seconds / 86400)}d`;
}

/**
 * PageHeader renders Volcengine MLP's clean inner-page title row:
 * 18px title (+ optional breadcrumb / badge) on the left, lightweight helper
 * links (`集群详情`, `帮助文档`) on the right.
 */
export function PageHeader({
  title,
  breadcrumb,
  badges,
  subtitle,
  extra,
}: {
  title: string;
  breadcrumb?: { label: string; onClick?: () => void; hrefUrl?: string };
  badges?: ReactNode;
  subtitle?: string;
  extra?: ReactNode;
}) {
  return (
    <header className="ve-page-header">
      <div className="ve-page-header-left">
        <div className="ve-page-title-row">
          {breadcrumb ? (
            <>
              {breadcrumb.hrefUrl ? (
                <a href={breadcrumb.hrefUrl} className="ve-breadcrumb-link">
                  {breadcrumb.label}
                </a>
              ) : (
                <button type="button" className="ve-breadcrumb-link" onClick={breadcrumb.onClick}>
                  {breadcrumb.label}
                </button>
              )}
              <span className="ve-breadcrumb-sep">/</span>
            </>
          ) : null}
          <h1 className="ve-page-title">{title}</h1>
          {badges}
        </div>
        {subtitle ? <div className="ve-page-sub">{subtitle}</div> : null}
      </div>
      {extra ? <div className="ve-page-header-right">{extra}</div> : null}
    </header>
  );
}

/**
 * CardSubTabs renders Volcengine MLP's Arco card sub-tabs (`镜像列表`: `预置镜像` | `自定义镜像`):
 * `#f6f8fa` inactive tabs, `#ffffff` active tab with 2px `#1664ff` top border.
 */
export function CardSubTabs({
  ariaLabel,
  items,
}: {
  ariaLabel: string;
  items: Array<{ id: string; label: string; hrefUrl: string; active: boolean }>;
}) {
  return (
    <nav className="ve-card-tabs" role="tablist" aria-label={ariaLabel}>
      {items.map((item) => (
        <a
          key={item.id}
          role="tab"
          aria-selected={item.active}
          className={`ve-card-tab ${item.active ? "active" : ""}`.trim()}
          href={item.hrefUrl}
        >
          {item.label}
        </a>
      ))}
    </nav>
  );
}

/**
 * InlineFilterTabs renders Volcengine MLP's inline divider filter row
 * (`全部  |  运行中  |  等待中  |  异常`) placed right beside the primary `+ 创建...` button.
 */
export function InlineFilterTabs<T extends string>({
  value,
  options,
  onChange,
  ariaLabel = "Filter",
}: {
  value: T;
  options: Array<{ id: T; label: string; count?: number }>;
  onChange: (next: T) => void;
  ariaLabel?: string;
}) {
  return (
    <div className="ve-inline-filters" role="tablist" aria-label={ariaLabel}>
      {options.map((opt) => {
        const active = opt.id === value;
        return (
          <button
            key={opt.id}
            type="button"
            role="tab"
            aria-selected={active}
            className={`ve-inline-filter ${active ? "active" : ""}`.trim()}
            onClick={() => onChange(opt.id)}
          >
            <span>{opt.label}</span>
            {opt.count !== undefined && opt.count > 0 ? (
              <span className="ve-inline-filter-count">({opt.count})</span>
            ) : null}
          </button>
        );
      })}
    </div>
  );
}

/**
 * CompositeSearch renders Volcengine MLP's signature `32px` composite search input:
 * `[ 名称 ▾ | 输入…名称以搜索 🔍 ]`.
 */
export function CompositeSearch({
  value,
  onChange,
  placeholder,
  ariaLabel,
  fieldLabel,
}: {
  value: string;
  onChange: (next: string) => void;
  placeholder?: string;
  ariaLabel?: string;
  fieldLabel?: string;
}) {
  const { t } = useI18n();
  const prefix = fieldLabel ?? t("common.name");
  return (
    <div className="ve-composite-search">
      <span className="ve-search-prefix">
        <span>{prefix}</span>
        <span className="ve-search-caret" aria-hidden="true">
          ▾
        </span>
      </span>
      <div className="ve-search-input-wrap">
        <input
          type="text"
          value={value}
          placeholder={placeholder ?? t("common.search")}
          aria-label={ariaLabel ?? placeholder ?? t("common.search")}
          spellCheck={false}
          autoComplete="off"
          onChange={(ev) => onChange(ev.target.value)}
        />
        {value ? (
          <button
            type="button"
            className="search-pill-clear"
            onClick={() => onChange("")}
            aria-label={t("common.clear")}
          >
            ×
          </button>
        ) : null}
        <span className="ve-search-suffix" aria-hidden="true">
          <SearchIcon />
        </span>
      </div>
    </div>
  );
}

/**
 * ActionFilterBar renders Volcengine MLP's standard list-page action row:
 * primary CTA + inline filters on the left, composite search + refresh on the right.
 */
export function ActionFilterBar({
  left,
  right,
  onRefresh,
  refreshing,
}: {
  left?: ReactNode;
  right?: ReactNode;
  onRefresh?: () => void;
  refreshing?: boolean;
}) {
  const { t } = useI18n();
  return (
    <div className="ve-action-bar">
      <div className="ve-action-left">{left}</div>
      <div className="ve-action-right">
        {right}
        {onRefresh ? (
          <button
            type="button"
            className="ve-refresh-btn"
            disabled={refreshing}
            onClick={onRefresh}
            title={t("common.refresh")}
            aria-label={t("common.refresh")}
          >
            <RefreshIcon spin={refreshing} />
          </button>
        ) : null}
      </div>
    </div>
  );
}

/**
 * TablePagination renders Volcengine MLP's right-aligned Arco pagination bar:
 * `共 N 条   < [1] [2] >   [10 条/页 ▾]`.
 */
export function TablePagination({
  total,
  page,
  pageSize,
  onPageChange,
  onPageSizeChange,
}: {
  total: number;
  page: number;
  pageSize: number;
  onPageChange: (next: number) => void;
  onPageSizeChange: (next: number) => void;
}) {
  const { t } = useI18n();
  const totalPages = Math.max(1, Math.ceil(total / pageSize));
  const safePage = Math.min(Math.max(1, page), totalPages);

  const pages: number[] = [];
  const start = Math.max(1, safePage - 2);
  const end = Math.min(totalPages, start + 4);
  for (let p = Math.max(1, end - 4); p <= end; p++) {
    pages.push(p);
  }

  return (
    <div className="ve-pagination" aria-label="Pagination">
      <span className="ve-page-total">{t("page.total", { n: total })}</span>
      <button
        type="button"
        className="ve-page-btn"
        disabled={safePage <= 1}
        onClick={() => onPageChange(safePage - 1)}
        aria-label="Previous page"
      >
        ‹
      </button>
      {pages.map((p) => (
        <button
          key={p}
          type="button"
          className={`ve-page-btn ${p === safePage ? "active" : ""}`.trim()}
          onClick={() => onPageChange(p)}
        >
          {p}
        </button>
      ))}
      <button
        type="button"
        className="ve-page-btn"
        disabled={safePage >= totalPages}
        onClick={() => onPageChange(safePage + 1)}
        aria-label="Next page"
      >
        ›
      </button>
      <select
        className="ve-page-size"
        aria-label="Items per page"
        value={pageSize}
        onChange={(ev) => {
          onPageSizeChange(Number(ev.target.value));
          onPageChange(1);
        }}
      >
        {[10, 20, 50].map((sz) => (
          <option key={sz} value={sz}>
            {t("page.perPage", { n: sz })}
          </option>
        ))}
      </select>
    </div>
  );
}

/** ViewToolbar remains available for auth / connecting states and custom headers. */
export function ViewToolbar({
  title,
  subtitle,
  fleet,
  controls,
}: {
  title: string;
  subtitle?: string;
  fleet?: Fleet;
  controls?: ReactNode;
}) {
  const { t } = useI18n();
  return (
    <header className="view-toolbar">
      <div className="toolbar-left">
        {fleet && !fleet.shell.sidebarOpen ? (
          <button
            type="button"
            className="icon-btn ghost"
            onClick={fleet.shell.toggleSidebar}
            title={t("shell.showSidebar")}
            aria-label={t("shell.showSidebar")}
          >
            <HamburgerIcon />
          </button>
        ) : null}
        <div className="toolbar-title-group">
          <h1 className="toolbar-title">{title}</h1>
          {subtitle ? <div className="toolbar-sub">{subtitle}</div> : null}
        </div>
      </div>

      <div className="toolbar-right">
        {controls}
        {fleet ? (
          <button
            type="button"
            className={`icon-btn ${fleet.telemetry.paused ? "is-paused" : ""}`.trim()}
            onClick={fleet.telemetry.togglePause}
            title={fleet.telemetry.paused ? t("shell.resumeRefresh") : t("shell.pauseRefresh")}
            aria-label={fleet.telemetry.paused ? t("shell.resumeRefresh") : t("shell.pauseRefresh")}
          >
            {fleet.telemetry.paused ? <PlayIcon /> : <PauseIcon />}
          </button>
        ) : null}
      </div>
    </header>
  );
}

/** SearchPill forwards to CompositeSearch or compact input for compatibility. */
export function SearchPill({
  value,
  onChange,
  placeholder = "Search…",
  ariaLabel = "Search",
}: {
  value: string;
  onChange: (value: string) => void;
  placeholder?: string;
  ariaLabel?: string;
}) {
  return (
    <CompositeSearch
      value={value}
      onChange={onChange}
      placeholder={placeholder}
      ariaLabel={ariaLabel}
    />
  );
}

/** SegmentedControl renders an Arco segmented radio group (e.g. appearance/language). */
export function SegmentedControl<T extends string>({
  value,
  options,
  onChange,
  ariaLabel = "Filter",
}: {
  value: T;
  options: Array<{ id: T; label: string; count?: number }>;
  onChange: (next: T) => void;
  ariaLabel?: string;
}) {
  return (
    <div className="segmented" role="tablist" aria-label={ariaLabel}>
      {options.map((opt) => {
        const active = opt.id === value;
        return (
          <button
            key={opt.id}
            type="button"
            role="tab"
            aria-selected={active}
            className={active ? "active" : undefined}
            onClick={() => onChange(opt.id)}
          >
            <span>{opt.label}</span>
            {opt.count !== undefined && opt.count > 0 ? (
              <span className="seg-count">{opt.count}</span>
            ) : null}
          </button>
        );
      })}
    </div>
  );
}

/** PageHead remains exported for embedded sections. */
export function PageHead({
  title,
  lede,
  actions,
}: {
  title: string;
  lede: string;
  actions?: ReactNode;
}) {
  return (
    <header className="page-head">
      <div>
        <h2>{title}</h2>
        <p className="lede">{lede}</p>
      </div>
      {actions ? <div className="row">{actions}</div> : null}
    </header>
  );
}
