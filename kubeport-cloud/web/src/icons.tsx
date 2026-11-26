/**
 * Volcengine Machine Learning Platform (Arco Design) vector icons & emblems.
 *
 * Every icon is a lightweight inline SVG on a 16x16 grid with crisp 1.4px
 * strokes so the console ships zero icon font dependencies and stays sharp
 * on Retina/HiDPI displays.
 */

import { useId, type ReactNode } from "react";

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
      return { color: "green", glyph: <CloudNodeGlyph /> };
    case "devboxes":
      return { color: "blue", glyph: <CodeBoxGlyph /> };
    case "trainjobs":
    case "trainingjobs":
    case "training":
      return { color: "indigo", glyph: <TargetRingGlyph /> };
    case "traingroups":
    case "trainjobgroups":
      return { color: "indigo", glyph: <ElasticHexGlyph /> };
    case "inferservices":
    case "inferenceservices":
      return { color: "teal", glyph: <CloudServeGlyph /> };
    case "experiments":
      return { color: "purple", glyph: <FlaskGlyph /> };
    case "rljobs":
      return { color: "purple", glyph: <FlaskGlyph /> };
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
      return { color: "purple", glyph: <ModelHubGlyph /> };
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
      return { color: "orange", glyph: <ContainerShipGlyph /> };
    case "sharedvolumes":
    case "clouddisks":
    case "objectmounts":
    case "storage":
      return { color: "amber", glyph: <DriveGlyph /> };
    case "tenants":
      return { color: "indigo", glyph: <OrgGlyph /> };
    case "users":
      return { color: "blue", glyph: <UsersGlyph /> };
    case "clusters":
      return { color: "indigo", glyph: <ClusterNodesGlyph /> };
    case "pricing":
      return { color: "amber", glyph: <PriceTagGlyph /> };
    case "billing":
      return { color: "green", glyph: <PriceTagGlyph /> };
    case "workspaces":
      return { color: "blue", glyph: <FolderGlyph /> };
    case "resourcegroups":
      return { color: "green", glyph: <CloudNodeGlyph /> };
    case "instancetypes":
      return { color: "green", glyph: <SlidersGlyph /> };
    case "queues":
      return { color: "blue", glyph: <QueueColumnsGlyph /> };
    case "sshkeys":
      return { color: "gray", glyph: <KeyGlyph /> };
    case "network":
    case "networkaccesspolicies":
      return { color: "blue", glyph: <ShieldCheckGlyph /> };
    case "metering":
    case "usagerecords":
    case "billingrules":
      return { color: "amber", glyph: <MonitorWaveGlyph /> };
    case "gateway":
    case "sshgateways":
    case "sshroutes":
    case "routes":
      return { color: "teal", glyph: <GlobeGlyph /> };
    case "httpgateway":
    case "gatewayroutes":
    case "httpgateways":
      return { color: "indigo", glyph: <RouteSplitGlyph /> };
    case "aigateway":
      return { color: "purple", glyph: <RouteSplitGlyph /> };
    case "settings":
      return { color: "gray", glyph: <HexGearGlyph /> };
    default:
      return { color: "blue", glyph: <CubeGlyph /> };
  }
}

/* ---- Volcengine MLP Sidebar Menu Glyphs (14x14 crisp strokes) ----------- */

function GridGlyph() {
  return (
    <svg width="14" height="14" viewBox="0 0 16 16" fill="none">
      <rect x="2" y="2" width="5.2" height="5.2" rx="1" stroke="currentColor" strokeWidth="1.5" />
      <rect x="8.8" y="2" width="5.2" height="2.4" rx="0.8" stroke="currentColor" strokeWidth="1.4" />
      <rect x="8.8" y="6" width="5.2" height="8" rx="1" stroke="currentColor" strokeWidth="1.5" />
      <rect x="2" y="8.8" width="5.2" height="5.2" rx="1" stroke="currentColor" strokeWidth="1.5" />
    </svg>
  );
}

function CodeBoxGlyph() {
  return (
    <svg width="14" height="14" viewBox="0 0 16 16" fill="none">
      <rect x="1.8" y="2.5" width="12.4" height="9.4" rx="1.6" stroke="currentColor" strokeWidth="1.45" />
      <path d="M5.2 13.8h5.6" stroke="currentColor" strokeWidth="1.45" strokeLinecap="round" />
      <path d="M4.8 5.8 6.8 7.3 4.8 8.8M8.2 8.8h2.6" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round" />
    </svg>
  );
}

function TargetRingGlyph() {
  return (
    <svg width="14" height="14" viewBox="0 0 16 16" fill="none">
      <circle cx="8" cy="8" r="5.6" stroke="currentColor" strokeWidth="1.45" strokeDasharray="3.2 1.8" />
      <circle cx="8" cy="8" r="2.2" stroke="currentColor" strokeWidth="1.45" />
    </svg>
  );
}

function ElasticHexGlyph() {
  return (
    <svg width="14" height="14" viewBox="0 0 16 16" fill="none">
      <path d="M8 1.8 13.4 5v6L8 14.2 2.6 11V5L8 1.8Z" stroke="currentColor" strokeWidth="1.45" strokeLinejoin="round" />
      <path d="M5.4 8h5.2M8 5.4v5.2" stroke="currentColor" strokeWidth="1.35" strokeLinecap="round" />
    </svg>
  );
}

function CloudServeGlyph() {
  return (
    <svg width="14" height="14" viewBox="0 0 16 16" fill="none">
      <path
        d="M4.6 12.4h7a2.6 2.6 0 0 0 .4-5.17A3.8 3.8 0 0 0 4.6 6a2.9 2.9 0 0 0 0 6.4Z"
        stroke="currentColor"
        strokeWidth="1.45"
        strokeLinejoin="round"
      />
    </svg>
  );
}

function CloudNodeGlyph() {
  return (
    <svg width="14" height="14" viewBox="0 0 16 16" fill="none">
      <path
        d="M4.5 11.8h7.1a2.5 2.5 0 0 0 .35-4.97A3.7 3.7 0 0 0 4.6 5.6a2.8 2.8 0 0 0-.1 6.2Z"
        stroke="currentColor"
        strokeWidth="1.45"
        strokeLinejoin="round"
      />
      <circle cx="8" cy="9.2" r="1" fill="currentColor" />
    </svg>
  );
}

function FlaskGlyph() {
  return (
    <svg width="14" height="14" viewBox="0 0 16 16" fill="none">
      <path
        d="M6 2.2h4M6.8 2.2v3.6L3.2 12.2A1.4 1.4 0 0 0 4.4 14h7.2a1.4 1.4 0 0 0 1.2-1.8L9.2 5.8V2.2"
        stroke="currentColor"
        strokeWidth="1.45"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
      <path d="M4.8 10.2h6.4" stroke="currentColor" strokeWidth="1.3" strokeLinecap="round" />
    </svg>
  );
}

function ContainerShipGlyph() {
  return (
    <svg width="14" height="14" viewBox="0 0 16 16" fill="none">
      <rect x="3" y="4.2" width="2.8" height="2.8" rx="0.5" stroke="currentColor" strokeWidth="1.35" />
      <rect x="6.5" y="4.2" width="2.8" height="2.8" rx="0.5" stroke="currentColor" strokeWidth="1.35" />
      <rect x="6.5" y="1.6" width="2.8" height="2.6" rx="0.5" stroke="currentColor" strokeWidth="1.35" />
      <path d="M1.8 8.6h12.2l-1.3 4a1.5 1.5 0 0 1-1.4 1H4.2a1.5 1.5 0 0 1-1.4-1L1.8 8.6Z" stroke="currentColor" strokeWidth="1.4" strokeLinejoin="round" />
    </svg>
  );
}

function ModelHubGlyph() {
  return (
    <svg width="14" height="14" viewBox="0 0 16 16" fill="none">
      <circle cx="8" cy="3.6" r="2" stroke="currentColor" strokeWidth="1.45" />
      <circle cx="4" cy="11.6" r="2" stroke="currentColor" strokeWidth="1.45" />
      <circle cx="12" cy="11.6" r="2" stroke="currentColor" strokeWidth="1.45" />
      <path d="M6.9 5.3 5 9.8M9.1 5.3 11 9.8M6 11.6h4" stroke="currentColor" strokeWidth="1.35" />
    </svg>
  );
}

function QueueColumnsGlyph() {
  return (
    <svg width="14" height="14" viewBox="0 0 16 16" fill="none">
      <rect x="2.2" y="2.5" width="3" height="11" rx="0.8" stroke="currentColor" strokeWidth="1.4" />
      <rect x="6.5" y="2.5" width="3" height="11" rx="0.8" stroke="currentColor" strokeWidth="1.4" />
      <rect x="10.8" y="2.5" width="3" height="11" rx="0.8" stroke="currentColor" strokeWidth="1.4" />
    </svg>
  );
}

function HexGearGlyph() {
  return (
    <svg width="14" height="14" viewBox="0 0 16 16" fill="none">
      <path d="M8 1.9 13.2 4.9v6.2L8 14.1 2.8 11.1V4.9L8 1.9Z" stroke="currentColor" strokeWidth="1.45" strokeLinejoin="round" />
      <circle cx="8" cy="8" r="2" stroke="currentColor" strokeWidth="1.4" />
    </svg>
  );
}

function MonitorWaveGlyph() {
  return (
    <svg width="14" height="14" viewBox="0 0 16 16" fill="none">
      <rect x="2" y="2.5" width="12" height="11" rx="1.8" stroke="currentColor" strokeWidth="1.45" />
      <path d="M4.2 8.5h1.8l1.2-2.6 1.6 4.4 1.2-1.8h1.8" stroke="currentColor" strokeWidth="1.35" strokeLinecap="round" strokeLinejoin="round" />
    </svg>
  );
}

function GaugeGlyph() {
  return (
    <svg width="14" height="14" viewBox="0 0 16 16" fill="none">
      <path d="M2.5 11.5a6 6 0 1 1 11 0" stroke="currentColor" strokeWidth="1.45" strokeLinecap="round" />
      <path d="M8 10 11 6.2" stroke="currentColor" strokeWidth="1.45" strokeLinecap="round" />
      <circle cx="8" cy="10.2" r="1.1" fill="currentColor" />
    </svg>
  );
}

function LayersGlyph() {
  return (
    <svg width="14" height="14" viewBox="0 0 16 16" fill="none">
      <path d="M8 2.2 14 5.5 8 8.8 2 5.5 8 2.2Z" stroke="currentColor" strokeWidth="1.4" strokeLinejoin="round" />
      <path d="M2.5 8.5 8 11.5l5.5-3M2.5 11.3 8 14.2l5.5-2.9" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round" />
    </svg>
  );
}

function TicketGlyph() {
  return (
    <svg width="14" height="14" viewBox="0 0 16 16" fill="none">
      <rect x="2" y="3.5" width="12" height="9" rx="1.8" stroke="currentColor" strokeWidth="1.45" />
      <path d="M6 3.5v9M9 6.8h2.5M9 9.3h2.5" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" />
    </svg>
  );
}

function CubeGlyph() {
  return (
    <svg width="14" height="14" viewBox="0 0 16 16" fill="none">
      <path d="M8 2 13.5 5v6L8 14 2.5 11V5L8 2Z" stroke="currentColor" strokeWidth="1.4" strokeLinejoin="round" />
      <path d="M8 8v6M8 8 2.5 5M8 8l5.5-3" stroke="currentColor" strokeWidth="1.3" />
    </svg>
  );
}

function DatabaseGlyph() {
  return (
    <svg width="14" height="14" viewBox="0 0 16 16" fill="none">
      <ellipse cx="8" cy="4" rx="5" ry="2" stroke="currentColor" strokeWidth="1.4" />
      <path d="M3 4v8c0 1.1 2.2 2 5 2s5-.9 5-2V4M3 8c0 1.1 2.2 2 5 2s5-.9 5-2" stroke="currentColor" strokeWidth="1.4" />
    </svg>
  );
}

function DriveGlyph() {
  return (
    <svg width="14" height="14" viewBox="0 0 16 16" fill="none">
      <rect x="2" y="3.5" width="12" height="9" rx="2" stroke="currentColor" strokeWidth="1.45" />
      <path d="M2.2 9.5h11.6" stroke="currentColor" strokeWidth="1.4" />
      <circle cx="11.2" cy="11.1" r="0.8" fill="currentColor" />
    </svg>
  );
}

function OrgGlyph() {
  return (
    <svg width="14" height="14" viewBox="0 0 16 16" fill="none">
      <rect x="2.5" y="2.5" width="7" height="11" rx="1.2" stroke="currentColor" strokeWidth="1.4" />
      <path d="M9.5 6.5h4v7h-4M5 5.5h2M5 8h2M5 10.5h2" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" />
    </svg>
  );
}

function UsersGlyph() {
  return (
    <svg width="14" height="14" viewBox="0 0 16 16" fill="none">
      <circle cx="6.2" cy="5.2" r="2.4" stroke="currentColor" strokeWidth="1.4" />
      <path d="M2.2 13a4 4 0 0 1 8 0" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" />
      <circle cx="11.3" cy="5.8" r="1.8" stroke="currentColor" strokeWidth="1.3" />
      <path d="M10.4 13h3.6a3 3 0 0 0-3-3" stroke="currentColor" strokeWidth="1.3" strokeLinecap="round" />
    </svg>
  );
}

function PriceTagGlyph() {
  return (
    <svg width="14" height="14" viewBox="0 0 16 16" fill="none">
      <path
        d="M2.5 8.6V3.5a1 1 0 0 1 1-1h5.1l5 5a1.2 1.2 0 0 1 0 1.7l-3.4 3.4a1.2 1.2 0 0 1-1.7 0l-5-5a1.4 1.4 0 0 1-.4-1Z"
        stroke="currentColor"
        strokeWidth="1.35"
        strokeLinejoin="round"
      />
      <circle cx="5.6" cy="5.6" r="0.9" fill="currentColor" />
    </svg>
  );
}

function FolderGlyph() {
  return (
    <svg width="14" height="14" viewBox="0 0 16 16" fill="none">
      <path d="M2 4.5A1.5 1.5 0 0 1 3.5 3h3l1.4 1.5h4.6A1.5 1.5 0 0 1 14 6v5.5A1.5 1.5 0 0 1 12.5 13h-9A1.5 1.5 0 0 1 2 11.5v-7Z" stroke="currentColor" strokeWidth="1.4" strokeLinejoin="round" />
    </svg>
  );
}

function SlidersGlyph() {
  return (
    <svg width="14" height="14" viewBox="0 0 16 16" fill="none">
      <path d="M2.5 4.5h11M2.5 8h11M2.5 11.5h11" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" />
      <circle cx="5.5" cy="4.5" r="1.4" fill="currentColor" />
      <circle cx="10.5" cy="8" r="1.4" fill="currentColor" />
      <circle cx="6.5" cy="11.5" r="1.4" fill="currentColor" />
    </svg>
  );
}

function KeyGlyph() {
  return (
    <svg width="14" height="14" viewBox="0 0 16 16" fill="none">
      <circle cx="5.5" cy="8" r="2.6" stroke="currentColor" strokeWidth="1.4" />
      <path d="M8.1 8H14M11.6 8v2.4M13.6 8v1.8" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" />
    </svg>
  );
}

function GlobeGlyph() {
  return (
    <svg width="14" height="14" viewBox="0 0 16 16" fill="none">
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

/* ---- Volcengine Console Topbar & Chrome Icons --------------------------- */

/** Volcengine topbar far-left 3-bar hamburger icon (`☰`). */
export function HamburgerIcon() {
  return (
    <svg width="16" height="16" viewBox="0 0 16 16" fill="none" aria-hidden="true">
      <path d="M2.2 3.8h11.6M2.2 8h11.6M2.2 12.2h11.6" stroke="currentColor" strokeWidth="1.45" strokeLinecap="round" />
    </svg>
  );
}

/** Volcengine sidebar bottom-left collapse/expand icon (`volc-menu-collapse-btn`). */
export function SidebarCollapseIcon({ collapsed }: { collapsed?: boolean }) {
  return (
    <svg
      width="15"
      height="15"
      viewBox="0 0 16 16"
      fill="none"
      aria-hidden="true"
      style={collapsed ? { transform: "scaleX(-1)" } : undefined}
    >
      <path d="M2.2 3.4h11.6M6.8 8h7M2.2 12.6h11.6" stroke="currentColor" strokeWidth="1.35" strokeLinecap="round" />
      <path d="M4.6 6.2 2.4 8l2.2 1.8" stroke="currentColor" strokeWidth="1.35" strokeLinecap="round" strokeLinejoin="round" />
    </svg>
  );
}

export function SidebarToggleIcon() {
  return <SidebarCollapseIcon />;
}

/** Volcengine topbar project / resource-scope layered diamond icon (`账号全部资源`). */
export function ScopeDiamondIcon() {
  return (
    <svg width="14" height="14" viewBox="0 0 16 16" fill="none" aria-hidden="true">
      <path d="M8 2.2 13.8 5.4 8 8.6 2.2 5.4 8 2.2Z" stroke="currentColor" strokeWidth="1.35" strokeLinejoin="round" />
      <path d="M2.2 8.3 8 11.4l5.8-3.1M2.2 11 8 14l5.8-3" stroke="currentColor" strokeWidth="1.35" strokeLinecap="round" strokeLinejoin="round" />
    </svg>
  );
}

/** Volcengine topbar region / cluster location pin icon (`华北2 (北京)`). */
export function RegionPinIcon() {
  return (
    <svg width="14" height="14" viewBox="0 0 16 16" fill="none" aria-hidden="true">
      <path
        d="M8 14s4.5-3.8 4.5-7.3a4.5 4.5 0 1 0-9 0C3.5 10.2 8 14 8 14Z"
        stroke="currentColor"
        strokeWidth="1.35"
        strokeLinejoin="round"
      />
      <circle cx="8" cy="6.6" r="1.5" stroke="currentColor" strokeWidth="1.3" />
    </svg>
  );
}

export function SearchIcon() {
  return (
    <svg width="13" height="13" viewBox="0 0 16 16" fill="none" aria-hidden="true">
      <circle cx="7.2" cy="7.2" r="4.6" stroke="currentColor" strokeWidth="1.45" />
      <path d="M10.8 10.8 14 14" stroke="currentColor" strokeWidth="1.45" strokeLinecap="round" />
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
      <rect x="1.8" y="2.6" width="12.4" height="10.8" rx="2" stroke="currentColor" strokeWidth="1.35" />
      <path d="M4.6 6.4 6.9 8.3 4.6 10.2M8.4 10.2h2.8" stroke="currentColor" strokeWidth="1.35" strokeLinecap="round" strokeLinejoin="round" />
    </svg>
  );
}

export function PlusIcon() {
  return (
    <svg width="13" height="13" viewBox="0 0 16 16" fill="none" aria-hidden="true">
      <path d="M8 3v10M3 8h10" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" />
    </svg>
  );
}

export function CloseIcon() {
  return (
    <svg width="14" height="14" viewBox="0 0 16 16" fill="none" aria-hidden="true">
      <path d="M4 4l8 8M12 4l-8 8" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" />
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

export function DocBookIcon() {
  return (
    <svg width="13" height="13" viewBox="0 0 16 16" fill="none" aria-hidden="true">
      <path d="M3 2.6h7.8a1.6 1.6 0 0 1 1.6 1.6v9.2H4.4A1.4 1.4 0 0 1 3 12V2.6Z" stroke="currentColor" strokeWidth="1.35" />
      <path d="M5.4 5.6h4.6M5.4 8.2h3.4" stroke="currentColor" strokeWidth="1.3" strokeLinecap="round" />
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

/** Volcengine solid/duotone house icon for the `总览` topbar pill. */
export function HomeIcon() {
  return (
    <svg width="13" height="13" viewBox="0 0 16 16" fill="none" aria-hidden="true">
      <path
        d="M2.2 7.1 8 2.4l5.8 4.7v5.8a.9.9 0 0 1-.9.9H9.7V9.8H6.3v4H3.1a.9.9 0 0 1-.9-.9V7.1Z"
        fill="currentColor"
      />
    </svg>
  );
}

/** Volcengine Arco table sort dual-triangle indicator (`▴`/`▾`). */
export function SortArrowsIcon({ dir }: { dir?: "asc" | "desc" }) {
  return (
    <svg width="10" height="12" viewBox="0 0 10 12" fill="none" aria-hidden="true">
      <path
        d="M5 1.5 8.2 5H1.8L5 1.5Z"
        fill="currentColor"
        opacity={dir === "asc" ? 1 : 0.35}
      />
      <path
        d="M5 10.5 1.8 7h6.4L5 10.5Z"
        fill="currentColor"
        opacity={dir === "desc" ? 1 : 0.35}
      />
    </svg>
  );
}

/** Volcengine table status circular badge (`运行中` / `就绪` / `等待中` / `异常`). */
export function StatusGlyph({ tone }: { tone: "running" | "ready" | "live" | "degraded" | "failed" | "" }) {
  if (tone === "running") {
    return (
      <svg width="14" height="14" viewBox="0 0 16 16" fill="none" aria-hidden="true" className="ve-status-svg running">
        <circle cx="8" cy="8" r="6.5" fill="currentColor" />
        <path d="M8 4.6v3.6l2.4 1.4" stroke="#fff" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" />
      </svg>
    );
  }
  if (tone === "ready" || tone === "live") {
    return (
      <svg width="14" height="14" viewBox="0 0 16 16" fill="none" aria-hidden="true" className="ve-status-svg ready">
        <circle cx="8" cy="8" r="6.5" fill="currentColor" />
        <path d="M5.1 8.1 7.1 10.1 11 6.1" stroke="#fff" strokeWidth="1.55" strokeLinecap="round" strokeLinejoin="round" />
      </svg>
    );
  }
  if (tone === "degraded") {
    return (
      <svg width="14" height="14" viewBox="0 0 16 16" fill="none" aria-hidden="true" className="ve-status-svg degraded">
        <circle cx="8" cy="8" r="6.5" fill="currentColor" />
        <path d="M8 4.8v3.3l2 1.2" stroke="#fff" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" />
      </svg>
    );
  }
  if (tone === "failed") {
    return (
      <svg width="14" height="14" viewBox="0 0 16 16" fill="none" aria-hidden="true" className="ve-status-svg failed">
        <circle cx="8" cy="8" r="6.5" fill="currentColor" />
        <path d="M8 4.8v3.8" stroke="#fff" strokeWidth="1.6" strokeLinecap="round" />
        <circle cx="8" cy="11" r="0.9" fill="#fff" />
      </svg>
    );
  }
  return <span className="ve-status-dot" aria-hidden="true" />;
}

/** Volcengine MLP `EMPTY` folded page illustration (`暂无数据`). */
export function EmptyDocIcon() {
  return (
    <svg width="54" height="58" viewBox="0 0 54 58" fill="none" aria-hidden="true">
      <path
        d="M9 7a4 4 0 0 1 4-4h20l12 12v36a4 4 0 0 1-4 4H13a4 4 0 0 1-4-4V7Z"
        fill="var(--sidebar-bg)"
        stroke="var(--hairline-strong)"
        strokeWidth="1.3"
      />
      <path
        d="M33 3v9a3 3 0 0 0 3 3h9"
        fill="var(--surface)"
        stroke="var(--hairline-strong)"
        strokeWidth="1.3"
        strokeLinejoin="round"
      />
      <text
        x="14"
        y="22"
        fill="var(--faint)"
        fontSize="7.2"
        fontWeight="700"
        fontFamily="var(--font-sans)"
        letterSpacing="0.04em"
      >
        EMPTY
      </text>
      <rect x="14" y="28" width="24" height="3.2" rx="1.6" fill="var(--hairline-strong)" opacity="0.85" />
      <rect x="14" y="35" width="17" height="3.2" rx="1.6" fill="var(--hairline-strong)" opacity="0.6" />
      <rect x="14" y="42" width="21" height="3.2" rx="1.6" fill="var(--hairline-strong)" opacity="0.4" />
    </svg>
  );
}

/** Warm lightbulb icon (`💡`) for Volcengine empty-state helper box. */
export function LightbulbIcon() {
  return (
    <svg width="15" height="15" viewBox="0 0 16 16" fill="none" aria-hidden="true">
      <path
        d="M6.2 12h3.6M6.7 13.8h2.6M8 2a4.4 4.4 0 0 0-2.5 8c.4.3.7.8.7 1.3v.7h3.6v-.7c0-.5.3-1 .7-1.3A4.4 4.4 0 0 0 8 2Z"
        stroke="#ff9a2e"
        strokeWidth="1.35"
        strokeLinecap="round"
        strokeLinejoin="round"
        fill="rgba(255, 154, 46, 0.16)"
      />
    </svg>
  );
}

/**
 * KubePort geometric hexagonal portal + "K" compute-dock brand mark.
 * Matches `web/public/favicon.svg` and scales cleanly from 16px to 48px+.
 */
export function KubePortLogo({ size = 26 }: { size?: number }) {
  const uid = useId().replace(/:/g, "");
  const bgId = `kp-logo-bg-${uid}`;
  const facetId = `kp-logo-facet-${uid}`;
  return (
    <svg width={size} height={size} viewBox="0 0 32 32" fill="none" aria-hidden="true">
      <defs>
        <linearGradient id={bgId} x1="2" y1="2" x2="30" y2="30" gradientUnits="userSpaceOnUse">
          <stop offset="0" stopColor="#1d4ed8" />
          <stop offset="0.52" stopColor="#1664ff" />
          <stop offset="1" stopColor="#06b6d4" />
        </linearGradient>
        <linearGradient id={facetId} x1="16" y1="6" x2="26" y2="26" gradientUnits="userSpaceOnUse">
          <stop offset="0" stopColor="#ffffff" stopOpacity="0.98" />
          <stop offset="1" stopColor="#bae6fd" stopOpacity="0.9" />
        </linearGradient>
      </defs>
      <rect width="32" height="32" rx="8" fill={`url(#${bgId})`} />
      <rect
        x="0.75"
        y="0.75"
        width="30.5"
        height="30.5"
        rx="7.25"
        stroke="#ffffff"
        strokeOpacity="0.18"
        strokeWidth="1.5"
      />
      <path
        d="M16 5.6 25 10.8v10.4L16 26.4 7 21.2V10.8L16 5.6Z"
        stroke="#ffffff"
        strokeOpacity="0.32"
        strokeWidth="1.4"
        strokeLinejoin="round"
      />
      <path d="M11.6 10.6v10.8" stroke="#ffffff" strokeWidth="2.5" strokeLinecap="round" />
      <path
        d="M20.4 10.8 14.3 16l6.1 5.2"
        stroke={`url(#${facetId})`}
        strokeWidth="2.5"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
      <circle cx="20.8" cy="16" r="1.5" fill="#7dd3fc" />
    </svg>
  );
}

/** Backwards-compatible aliases pointing to the unified KubePort brand mark. */
export function BrandFlameEmblem({ size = 22 }: { size?: number }) {
  return <KubePortLogo size={size} />;
}

export function ProductEmblem({ size = 24 }: { size?: number }) {
  return <KubePortLogo size={size} />;
}

function ShieldCheckGlyph() {
  return (
    <svg width="14" height="14" viewBox="0 0 16 16" fill="none">
      <path
        d="M8 1.8 13.2 4v3.8c0 3.2-2.2 5.4-5.2 6.4-3-1-5.2-3.2-5.2-6.4V4L8 1.8Z"
        stroke="currentColor"
        strokeWidth="1.45"
        strokeLinejoin="round"
      />
      <path
        d="m5.6 8.1 1.7 1.7 3.2-3.3"
        stroke="currentColor"
        strokeWidth="1.45"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
    </svg>
  );
}

function RouteSplitGlyph() {
  return (
    <svg width="14" height="14" viewBox="0 0 16 16" fill="none">
      <circle cx="3.2" cy="8" r="1.5" stroke="currentColor" strokeWidth="1.4" />
      <circle cx="12.5" cy="4" r="1.5" stroke="currentColor" strokeWidth="1.4" />
      <circle cx="12.5" cy="12" r="1.5" stroke="currentColor" strokeWidth="1.4" />
      <path
        d="M4.7 8h2.5c1.1 0 1.6-4 3.8-4M7.2 8c1.1 0 1.6 4 3.8 4"
        stroke="currentColor"
        strokeWidth="1.4"
        strokeLinecap="round"
      />
    </svg>
  );
}

function ClusterNodesGlyph() {
  return (
    <svg width="14" height="14" viewBox="0 0 16 16" fill="none">
      <rect x="2" y="2.2" width="12" height="4.4" rx="1.1" stroke="currentColor" strokeWidth="1.4" />
      <rect x="2" y="9.4" width="12" height="4.4" rx="1.1" stroke="currentColor" strokeWidth="1.4" />
      <circle cx="4.5" cy="4.4" r="0.8" fill="currentColor" />
      <circle cx="4.5" cy="11.6" r="0.8" fill="currentColor" />
      <path d="M7.5 4.4h4M7.5 11.6h4" stroke="currentColor" strokeWidth="1.3" strokeLinecap="round" />
    </svg>
  );
}
