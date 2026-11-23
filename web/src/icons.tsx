/**
 * macOS-style vector icons and rounded-square ("squircle") sidebar badges.
 *
 * Every icon is a lightweight inline SVG on a 16x16 grid with crisp 1.4px
 * strokes so the console ships zero icon font dependencies and stays sharp
 * on Retina/HiDPI displays.
 */

import type { ReactNode } from "react";

export type BadgeColor =
  | "blue"
  | "green"
  | "pink"
  | "orange"
  | "teal"
  | "indigo"
  | "purple"
  | "amber"
  | "red"
  | "gray";

/**
 * NavBadge renders a crisp monochrome Volcengine MLP sidebar icon by default,
 * or a soft-tinted icon tile when `variant="tile"` is passed (e.g. quick-action
 * cards). Active items inherit Volcengine primary blue (`#1664ff`).
 */
export function NavBadge({
  color,
  active,
  variant = "icon",
  children,
}: {
  color: BadgeColor;
  active?: boolean;
  variant?: "icon" | "tile";
  children: ReactNode;
}) {
  if (variant === "tile") {
    return (
      <span
        className={`nav-tile nav-tile-${color} ${active ? "on-active" : ""}`.trim()}
        aria-hidden="true"
      >
        {children}
      </span>
    );
  }
  return (
    <span
      className={`nav-icon ${active ? "on-active" : ""}`.trim()}
      data-tone={color}
      aria-hidden="true"
    >
      {children}
    </span>
  );
}

/** Semantic color + glyph mapping for every navigation / resource id. */
export function resourceVisual(id: string): { color: BadgeColor; glyph: ReactNode } {
  switch (id) {
    case "overview":
      return { color: "blue", glyph: <GridGlyph /> };
    case "resourcepools":
      return { color: "green", glyph: <ChipGlyph /> };
    case "devboxes":
      return { color: "blue", glyph: <CodeBoxGlyph /> };
    case "trainjobs":
    case "trainingjobs":
    case "traingroups":
    case "trainjobgroups":
      return { color: "indigo", glyph: <BoltGlyph /> };
    case "inferservices":
    case "inferenceservices":
      return { color: "teal", glyph: <SparkGlyph /> };
    case "experiments":
      return { color: "purple", glyph: <FlaskGlyph /> };
    case "rljobs":
      return { color: "purple", glyph: <NodesGlyph /> };
    case "evaljobs":
    case "benchmarksuites":
      return { color: "amber", glyph: <GaugeGlyph /> };
    case "sandboxpools":
      return { color: "teal", glyph: <LayersGlyph /> };
    case "sandboxclaims":
      return { color: "blue", glyph: <TicketGlyph /> };
    case "sandboxes":
      return { color: "indigo", glyph: <CubeGlyph /> };
    case "models":
    case "modelversions":
    case "models_data":
      return { color: "purple", glyph: <BrainGlyph /> };
    case "datasets":
    case "datasetversions":
    case "publicdatasets":
    case "publicdata":
      return { color: "teal", glyph: <DatabaseGlyph /> };
    case "clusterimages":
    case "imageregistries":
    case "imagerepositories":
    case "imagebuilds":
    case "images":
      return { color: "orange", glyph: <BoxImageGlyph /> };
    case "sharedvolumes":
    case "clouddisks":
    case "objectmounts":
    case "storage":
      return { color: "amber", glyph: <DriveGlyph /> };
    case "tenants":
      return { color: "indigo", glyph: <OrgGlyph /> };
    case "workspaces":
      return { color: "blue", glyph: <FolderGlyph /> };
    case "resourcegroups":
      return { color: "green", glyph: <ChipGlyph /> };
    case "instancetypes":
      return { color: "green", glyph: <SlidersGlyph /> };
    case "queues":
      return { color: "blue", glyph: <ListGlyph /> };
    case "sshkeys":
    case "gateway":
      return { color: "gray", glyph: <KeyGlyph /> };
    case "metering":
    case "usagerecords":
      return { color: "amber", glyph: <MeterGlyph /> };
    case "sshgateways":
    case "sshroutes":
    case "gatewayroutes":
    case "routes":
      return { color: "teal", glyph: <GlobeGlyph /> };
    case "settings":
      return { color: "gray", glyph: <GearGlyph /> };
    default:
      return { color: "blue", glyph: <CubeGlyph /> };
  }
}

function FlaskGlyph() {
  return (
    <svg width="12" height="12" viewBox="0 0 16 16" fill="none">
      <path
        d="M6 2.2h4M6.8 2.2v3.6L3.2 12.2A1.4 1.4 0 0 0 4.4 14h7.2a1.4 1.4 0 0 0 1.2-1.8L9.2 5.8V2.2"
        stroke="currentColor"
        strokeWidth="1.4"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
      <path d="M4.8 10.2h6.4" stroke="currentColor" strokeWidth="1.3" strokeLinecap="round" />
    </svg>
  );
}

/* ---- small glyphs (12x12 inside 20x20 squircle) ------------------------- */

function GridGlyph() {
  return (
    <svg width="12" height="12" viewBox="0 0 16 16" fill="none">
      <rect x="2" y="2" width="5" height="5" rx="1.2" stroke="currentColor" strokeWidth="1.6" />
      <rect x="9" y="2" width="5" height="5" rx="1.2" stroke="currentColor" strokeWidth="1.6" />
      <rect x="2" y="9" width="5" height="5" rx="1.2" stroke="currentColor" strokeWidth="1.6" />
      <rect x="9" y="9" width="5" height="5" rx="1.2" stroke="currentColor" strokeWidth="1.6" />
    </svg>
  );
}

function ChipGlyph() {
  return (
    <svg width="12" height="12" viewBox="0 0 16 16" fill="none">
      <rect x="4" y="4" width="8" height="8" rx="1.5" stroke="currentColor" strokeWidth="1.5" />
      <path d="M6 1.5v2M10 1.5v2M6 12.5v2M10 12.5v2M1.5 6h2M1.5 10h2M12.5 6h2M12.5 10h2" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" />
    </svg>
  );
}

function CodeBoxGlyph() {
  return (
    <svg width="12" height="12" viewBox="0 0 16 16" fill="none">
      <rect x="1.8" y="2.6" width="12.4" height="10.8" rx="2" stroke="currentColor" strokeWidth="1.5" />
      <path d="M5 6.5 7 8.2 5 9.9M8.5 10h2.5" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" />
    </svg>
  );
}

function BoltGlyph() {
  return (
    <svg width="12" height="12" viewBox="0 0 16 16" fill="none">
      <path d="M9 1.5 3.2 9h4.6L7 14.5 12.8 7H8.2L9 1.5Z" stroke="currentColor" strokeWidth="1.5" strokeLinejoin="round" />
    </svg>
  );
}

function SparkGlyph() {
  return (
    <svg width="12" height="12" viewBox="0 0 16 16" fill="none">
      <path d="M8 1.8 9.6 6.4 14.2 8 9.6 9.6 8 14.2 6.4 9.6 1.8 8 6.4 6.4 8 1.8Z" stroke="currentColor" strokeWidth="1.4" strokeLinejoin="round" />
    </svg>
  );
}

function NodesGlyph() {
  return (
    <svg width="12" height="12" viewBox="0 0 16 16" fill="none">
      <circle cx="8" cy="3.2" r="1.8" stroke="currentColor" strokeWidth="1.4" />
      <circle cx="3.2" cy="12" r="1.8" stroke="currentColor" strokeWidth="1.4" />
      <circle cx="12.8" cy="12" r="1.8" stroke="currentColor" strokeWidth="1.4" />
      <path d="M7 4.8 4.2 10.2M9 4.8l2.8 5.4M5.2 12h5.6" stroke="currentColor" strokeWidth="1.3" />
    </svg>
  );
}

function GaugeGlyph() {
  return (
    <svg width="12" height="12" viewBox="0 0 16 16" fill="none">
      <path d="M2.5 11.5a6 6 0 1 1 11 0" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" />
      <path d="M8 10 11 6.2" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" />
      <circle cx="8" cy="10.2" r="1.1" fill="currentColor" />
    </svg>
  );
}

function LayersGlyph() {
  return (
    <svg width="12" height="12" viewBox="0 0 16 16" fill="none">
      <path d="M8 2.2 14 5.5 8 8.8 2 5.5 8 2.2Z" stroke="currentColor" strokeWidth="1.4" strokeLinejoin="round" />
      <path d="M2.5 8.5 8 11.5l5.5-3M2.5 11.3 8 14.2l5.5-2.9" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round" />
    </svg>
  );
}

function TicketGlyph() {
  return (
    <svg width="12" height="12" viewBox="0 0 16 16" fill="none">
      <rect x="2" y="3.5" width="12" height="9" rx="1.8" stroke="currentColor" strokeWidth="1.5" />
      <path d="M6 3.5v9M9 6.8h2.5M9 9.3h2.5" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" />
    </svg>
  );
}

function CubeGlyph() {
  return (
    <svg width="12" height="12" viewBox="0 0 16 16" fill="none">
      <path d="M8 2 13.5 5v6L8 14 2.5 11V5L8 2Z" stroke="currentColor" strokeWidth="1.4" strokeLinejoin="round" />
      <path d="M8 8v6M8 8 2.5 5M8 8l5.5-3" stroke="currentColor" strokeWidth="1.3" />
    </svg>
  );
}

function BrainGlyph() {
  return (
    <svg width="12" height="12" viewBox="0 0 16 16" fill="none">
      <circle cx="8" cy="8" r="5.5" stroke="currentColor" strokeWidth="1.5" />
      <path d="M5.5 8h5M8 5.5v5" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" />
    </svg>
  );
}

function DatabaseGlyph() {
  return (
    <svg width="12" height="12" viewBox="0 0 16 16" fill="none">
      <ellipse cx="8" cy="4" rx="5" ry="2" stroke="currentColor" strokeWidth="1.4" />
      <path d="M3 4v8c0 1.1 2.2 2 5 2s5-.9 5-2V4M3 8c0 1.1 2.2 2 5 2s5-.9 5-2" stroke="currentColor" strokeWidth="1.4" />
    </svg>
  );
}

function BoxImageGlyph() {
  return (
    <svg width="12" height="12" viewBox="0 0 16 16" fill="none">
      <rect x="2.2" y="2.2" width="11.6" height="11.6" rx="2" stroke="currentColor" strokeWidth="1.5" />
      <path d="M2.5 6h11M6.5 6v7.5" stroke="currentColor" strokeWidth="1.4" />
    </svg>
  );
}

function DriveGlyph() {
  return (
    <svg width="12" height="12" viewBox="0 0 16 16" fill="none">
      <rect x="2" y="3.5" width="12" height="9" rx="2" stroke="currentColor" strokeWidth="1.5" />
      <path d="M2.2 9.5h11.6" stroke="currentColor" strokeWidth="1.4" />
      <circle cx="11.2" cy="11.1" r="0.8" fill="currentColor" />
    </svg>
  );
}

function OrgGlyph() {
  return (
    <svg width="12" height="12" viewBox="0 0 16 16" fill="none">
      <rect x="2.5" y="2.5" width="7" height="11" rx="1.2" stroke="currentColor" strokeWidth="1.4" />
      <path d="M9.5 6.5h4v7h-4M5 5.5h2M5 8h2M5 10.5h2" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" />
    </svg>
  );
}

function FolderGlyph() {
  return (
    <svg width="12" height="12" viewBox="0 0 16 16" fill="none">
      <path d="M2 4.5A1.5 1.5 0 0 1 3.5 3h3l1.4 1.5h4.6A1.5 1.5 0 0 1 14 6v5.5A1.5 1.5 0 0 1 12.5 13h-9A1.5 1.5 0 0 1 2 11.5v-7Z" stroke="currentColor" strokeWidth="1.4" strokeLinejoin="round" />
    </svg>
  );
}

function SlidersGlyph() {
  return (
    <svg width="12" height="12" viewBox="0 0 16 16" fill="none">
      <path d="M2.5 4.5h11M2.5 8h11M2.5 11.5h11" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" />
      <circle cx="5.5" cy="4.5" r="1.4" fill="currentColor" />
      <circle cx="10.5" cy="8" r="1.4" fill="currentColor" />
      <circle cx="6.5" cy="11.5" r="1.4" fill="currentColor" />
    </svg>
  );
}

function ListGlyph() {
  return (
    <svg width="12" height="12" viewBox="0 0 16 16" fill="none">
      <path d="M5.5 4h8M5.5 8h8M5.5 12h8" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" />
      <circle cx="3" cy="4" r="1" fill="currentColor" />
      <circle cx="3" cy="8" r="1" fill="currentColor" />
      <circle cx="3" cy="12" r="1" fill="currentColor" />
    </svg>
  );
}

function KeyGlyph() {
  return (
    <svg width="12" height="12" viewBox="0 0 16 16" fill="none">
      <circle cx="5.5" cy="8" r="2.6" stroke="currentColor" strokeWidth="1.4" />
      <path d="M8.1 8H14M11.6 8v2.4M13.6 8v1.8" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" />
    </svg>
  );
}

function MeterGlyph() {
  return (
    <svg width="12" height="12" viewBox="0 0 16 16" fill="none">
      <path d="M3 13V8.5M6.3 13V5.5M9.7 13V7M13 13V3" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" />
    </svg>
  );
}

function GlobeGlyph() {
  return (
    <svg width="12" height="12" viewBox="0 0 16 16" fill="none">
      <circle cx="8" cy="8" r="5.5" stroke="currentColor" strokeWidth="1.4" />
      <path d="M2.5 8h11M8 2.5c1.8 1.7 1.8 9.3 0 11M8 2.5c-1.8 1.7-1.8 9.3 0 11" stroke="currentColor" strokeWidth="1.2" />
    </svg>
  );
}

export function GearGlyph({ size = 14 }: { size?: number }) {
  return (
    <svg width={size} height={size} viewBox="0 0 16 16" fill="none" aria-hidden="true">
      <circle cx="8" cy="8" r="2.3" stroke="currentColor" strokeWidth="1.4" />
      <path
        d="M8 1.8v1.5M8 12.7v1.5M1.8 8h1.5M12.7 8h1.5M3.6 3.6l1.1 1.1M11.3 11.3l1.1 1.1M12.4 3.6l-1.1 1.1M4.7 11.3l-1.1 1.1"
        stroke="currentColor"
        strokeWidth="1.4"
        strokeLinecap="round"
      />
    </svg>
  );
}

/* ---- toolbar & chrome icons (14x14) ------------------------------------- */

export function SidebarToggleIcon() {
  return (
    <svg width="15" height="15" viewBox="0 0 16 16" fill="none" aria-hidden="true">
      <rect x="1.8" y="2.6" width="12.4" height="10.8" rx="2" stroke="currentColor" strokeWidth="1.3" />
      <path d="M5.8 2.8v10.4" stroke="currentColor" strokeWidth="1.3" />
      <path d="M3.4 5.5h1M3.4 7.7h1M3.4 9.9h1" stroke="currentColor" strokeWidth="1.2" strokeLinecap="round" />
    </svg>
  );
}

export function SearchIcon() {
  return (
    <svg width="13" height="13" viewBox="0 0 16 16" fill="none" aria-hidden="true">
      <circle cx="7.2" cy="7.2" r="4.6" stroke="currentColor" strokeWidth="1.5" />
      <path d="M10.8 10.8 14 14" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" />
    </svg>
  );
}

export function RefreshIcon({ spin }: { spin?: boolean }) {
  return (
    <svg
      width="14"
      height="14"
      viewBox="0 0 16 16"
      fill="none"
      className={spin ? "icon-spin" : undefined}
      aria-hidden="true"
    >
      <path d="M13.2 8a5.2 5.2 0 1 1-1.4-3.5" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" />
      <path d="M12.6 2.2v2.8H9.8" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round" />
    </svg>
  );
}

export function PauseIcon() {
  return (
    <svg width="12" height="12" viewBox="0 0 16 16" fill="none" aria-hidden="true">
      <rect x="4" y="3" width="2.8" height="10" rx="1" fill="currentColor" />
      <rect x="9.2" y="3" width="2.8" height="10" rx="1" fill="currentColor" />
    </svg>
  );
}

export function PlayIcon() {
  return (
    <svg width="12" height="12" viewBox="0 0 16 16" fill="none" aria-hidden="true">
      <path d="M4.5 3.2 12.8 8l-8.3 4.8V3.2Z" fill="currentColor" />
    </svg>
  );
}

export function TerminalIcon() {
  return (
    <svg width="14" height="14" viewBox="0 0 16 16" fill="none" aria-hidden="true">
      <rect x="1.8" y="2.6" width="12.4" height="10.8" rx="2" stroke="currentColor" strokeWidth="1.3" />
      <path d="M4.6 6.4 6.9 8.3 4.6 10.2M8.4 10.2h2.8" stroke="currentColor" strokeWidth="1.3" strokeLinecap="round" strokeLinejoin="round" />
    </svg>
  );
}

export function PlusIcon() {
  return (
    <svg width="13" height="13" viewBox="0 0 16 16" fill="none" aria-hidden="true">
      <path d="M8 3.2v9.6M3.2 8h9.6" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" />
    </svg>
  );
}

export function InfoIcon() {
  return (
    <svg width="14" height="14" viewBox="0 0 16 16" fill="none" aria-hidden="true">
      <circle cx="8" cy="8" r="5.8" stroke="currentColor" strokeWidth="1.3" />
      <path d="M8 7.2v3.6" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" />
      <circle cx="8" cy="5.1" r="0.8" fill="currentColor" />
    </svg>
  );
}

export function RowGlyph({ id }: { id: string }) {
  const { glyph } = resourceVisual(id);
  return <span className="row-glyph">{glyph}</span>;
}

export function SunIcon() {
  return (
    <svg width="14" height="14" viewBox="0 0 16 16" fill="none" aria-hidden="true">
      <circle cx="8" cy="8" r="2.8" stroke="currentColor" strokeWidth="1.35" />
      <path
        d="M8 1.6v1.4M8 13v1.4M1.6 8H3M13 8h1.4M3.5 3.5l1 1M11.5 11.5l1 1M12.5 3.5l-1 1M4.5 11.5l-1 1"
        stroke="currentColor"
        strokeWidth="1.35"
        strokeLinecap="round"
      />
    </svg>
  );
}

export function MoonIcon() {
  return (
    <svg width="14" height="14" viewBox="0 0 16 16" fill="none" aria-hidden="true">
      <path
        d="M12.6 10.2A5.2 5.2 0 0 1 5.8 3.4a5.4 5.4 0 1 0 6.8 6.8Z"
        stroke="currentColor"
        strokeWidth="1.35"
        strokeLinejoin="round"
      />
    </svg>
  );
}

export function MonitorIcon() {
  return (
    <svg width="14" height="14" viewBox="0 0 16 16" fill="none" aria-hidden="true">
      <rect x="2" y="2.6" width="12" height="8.2" rx="1.6" stroke="currentColor" strokeWidth="1.35" />
      <path d="M5.5 13.4h5M8 10.8v2.6" stroke="currentColor" strokeWidth="1.35" strokeLinecap="round" />
    </svg>
  );
}

export function CopyIcon() {
  return (
    <svg width="13" height="13" viewBox="0 0 16 16" fill="none" aria-hidden="true">
      <rect x="5.5" y="5.5" width="8" height="8" rx="1.5" stroke="currentColor" strokeWidth="1.35" />
      <path
        d="M10.5 5.5V3.8A1.3 1.3 0 0 0 9.2 2.5H3.8A1.3 1.3 0 0 0 2.5 3.8v5.4a1.3 1.3 0 0 0 1.3 1.3h1.7"
        stroke="currentColor"
        strokeWidth="1.35"
      />
    </svg>
  );
}

export function CheckIcon() {
  return (
    <svg width="13" height="13" viewBox="0 0 16 16" fill="none" aria-hidden="true">
      <path d="M3.2 8.4 6.5 11.7 13 4.8" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round" />
    </svg>
  );
}

export function CommandIcon() {
  return (
    <svg width="13" height="13" viewBox="0 0 16 16" fill="none" aria-hidden="true">
      <path
        d="M5.8 5.8h4.4v4.4H5.8V5.8Zm0 0V4.1a1.6 1.6 0 1 0-1.6 1.7h1.6Zm4.4 0V4.1a1.6 1.6 0 1 1 1.6 1.7h-1.6Zm0 4.4v1.7a1.6 1.6 0 1 0 1.6-1.7h-1.6Zm-4.4 0v1.7a1.6 1.6 0 1 1-1.6-1.7h1.6Z"
        stroke="currentColor"
        strokeWidth="1.25"
        strokeLinejoin="round"
      />
    </svg>
  );
}

export function HomeIcon() {
  return (
    <svg width="14" height="14" viewBox="0 0 16 16" fill="none" aria-hidden="true">
      <path
        d="M2.5 7.2 8 2.6l5.5 4.6v5.7a.8.8 0 0 1-.8.8H9.8V9.8H6.2v3.9H3.3a.8.8 0 0 1-.8-.8V7.2Z"
        stroke="currentColor"
        strokeWidth="1.35"
        strokeLinejoin="round"
      />
    </svg>
  );
}

export function EmptyDocIcon() {
  return (
    <svg width="46" height="52" viewBox="0 0 46 52" fill="none" aria-hidden="true">
      <path
        d="M8 6a4 4 0 0 1 4-4h18l10 10v34a4 4 0 0 1-4 4H12a4 4 0 0 1-4-4V6Z"
        fill="var(--control-bg)"
        stroke="var(--hairline-input)"
        strokeWidth="1.4"
      />
      <path d="M30 2v8a2 2 0 0 0 2 2h8" stroke="var(--hairline-input)" strokeWidth="1.4" />
      <rect x="14" y="21" width="18" height="3" rx="1.5" fill="var(--hairline-hover)" opacity="0.65" />
      <rect x="14" y="28" width="13" height="3" rx="1.5" fill="var(--hairline-hover)" opacity="0.45" />
      <rect x="14" y="35" width="16" height="3" rx="1.5" fill="var(--hairline-hover)" opacity="0.35" />
    </svg>
  );
}

export function ProductEmblem({ size = 24 }: { size?: number }) {
  return (
    <svg width={size} height={size} viewBox="0 0 28 28" fill="none" aria-hidden="true">
      <rect width="28" height="28" rx="7" fill="url(#kp-volc-grad)" />
      <path
        d="M8.5 14a5.5 5.5 0 0 1 10.2-2.85M19.5 14a5.5 5.5 0 0 1-10.2 2.85"
        stroke="#fff"
        strokeWidth="2"
        strokeLinecap="round"
      />
      <circle cx="14" cy="14" r="2.2" fill="#fff" />
      <defs>
        <linearGradient id="kp-volc-grad" x1="2" y1="2" x2="26" y2="26" gradientUnits="userSpaceOnUse">
          <stop stopColor="#1664ff" />
          <stop offset="1" stopColor="#4c84ff" />
        </linearGradient>
      </defs>
    </svg>
  );
}

