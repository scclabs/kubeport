---
version: alpha
name: Kubeport Console
description: The design system for the kubeport Web Console — a dense, hairline-driven operations surface for single-cluster GPU compute, workspaces, workloads, storage and metering. Near-white canvas, one azure-blue action colour, 13px information density, and a single page anatomy shared by every screen.

colors:
  # Theme colour (project choice, documented here on purpose)
  primary: "oklch(0.546 0.196 258)" # ≈ #0b6adf — every CTA, link, active nav item, focus accent
  on-primary: "oklch(0.985 0 0)" # ≈ #fafafa
  background: "oklch(0.985 0 0)" # ≈ #fafafa — app canvas
  surface: "oklch(1 0 0)" # #ffffff — cards, tables, sidebar, popovers
  foreground: "oklch(0.145 0 0)" # ≈ #0a0a0a — headings and table cell text
  body: "oklch(0.37 0 0)" # ≈ #454545 — secondary copy
  muted-foreground: "oklch(0.556 0 0)" # ≈ #737373 — labels, captions, table headers
  faint: "oklch(0.708 0 0)" # ≈ #a1a1a1 — placeholders, disabled
  border: "oklch(0.922 0 0)" # ≈ #e5e5e5 — every 1px hairline
  input: "oklch(0.922 0 0)" # ≈ #e5e5e5
  ring: "oklch(0.708 0 0)" # ≈ #a1a1a1 — focus ring
  muted: "oklch(0.97 0 0)" # ≈ #f7f7f7 — table header fill, inset wells
  accent: "oklch(0.97 0 0)" # hover fill for ghost / outline controls
  secondary: "oklch(0.967 0.001 286.375)" # ≈ #f4f4f5
  destructive: "oklch(0.577 0.245 27.325)" # ≈ #e7000b
  success: "#16a34a"
  warning: "#d97706"

typography:
  font-family: Inter, ui-sans-serif, system-ui, -apple-system, "Segoe UI", sans-serif
  font-mono: "JetBrains Mono", ui-monospace, SFMono-Regular, Menlo, monospace
  page-title:
    fontSize: 15px
    fontWeight: 600
    lineHeight: 24px
    letterSpacing: -0.01em
  section-title:
    fontSize: 13.5px
    fontWeight: 600
    lineHeight: 20px
    letterSpacing: -0.01em
  body:
    fontSize: 13px
    fontWeight: 400
    lineHeight: 20px
  label:
    fontSize: 13px
    fontWeight: 500
    lineHeight: 18px
  meta:
    fontSize: 11.5px
    fontWeight: 500
    lineHeight: 16px
  table-head:
    fontSize: 12px
    fontWeight: 500
    lineHeight: 16px
  metric:
    fontSize: 24px
    fontWeight: 600
    lineHeight: 1.2
    fontVariantNumeric: tabular-nums

rounded:
  sm: 8px
  md: 10px
  lg: 12px
  xl: 16px
  full: 9999px

spacing:
  base: 4px
  scale: "4 · 8 · 12 · 16 · 20 · 24 · 32"

components:
  button-primary:
    background: "{colors.primary}"
    text: "{colors.on-primary}"
    height: 32px
    padding: 0 14px
    radius: "{rounded.md}"
    type: "{typography.label}"
  button-outline:
    background: "{colors.background}"
    text: "{colors.foreground}"
    border: "1px solid {colors.input}"
    height: 32px
    padding: 0 14px
    radius: "{rounded.md}"
  input:
    background: "{colors.background}"
    border: "1px solid {colors.input}"
    text: "{colors.foreground}"
    height: 32px
    radius: "{rounded.md}"
    type: "{typography.body}"
    focus: "1px {colors.ring} + 2px ring wash"
  data-table:
    background: "{colors.surface}"
    border: "1px solid {colors.border}"
    radius: "{rounded.lg}"
    head-height: 36px
    head-type: "{typography.table-head}"
    row-padding: 12px
    row-type: "{typography.body}"
    row-divider: "1px color-mix(border 60%, transparent)"
  page-section:
    background: "{colors.surface}"
    border: "1px solid color-mix(border 70%, transparent)"
    radius: "{rounded.lg}"
    shadow: "0 1px 2px rgb(0 0 0 / 0.04)"
---

## Overview

The console is an operations tool, not a marketing site. Operators read it for hours, compare
numbers across rows, and act on what they see. The design therefore optimises for **density,
alignment and calm**: a near-white canvas (`#fafafa`), white hairline cards, a single azure-blue
action colour, and one shared page anatomy that every screen repeats exactly.

The theme colour is **console blue** — `oklch(0.546 0.196 258)` / `≈ #0b6adf`, mapped to the shadcn
token `--primary`. It is the only chromatic accent in chrome: primary buttons, links, active
sidebar items, selected tabs, focus accents and running-state glyphs. Everything structural is
neutral zinc. Semantic colours (green / amber / red) appear only as status, never as decoration.

**Key characteristics**

- One canvas, one card surface, one hairline: `#fafafa` under `#ffffff`, separated by
  `1px oklch(0.922 0 0)`.
- 13px is the default text size; 12px for table headers and captions; 11.5px for metadata.
- Numbers are always `tabular-nums`; identifiers, money and API keys are always monospace.
- Two control shapes only: 32px controls with 10px radius, and 28px compact controls.
- Every page is the same five-part anatomy — see *Page anatomy*.

## Colors

### Theme

- **Console blue** (`{colors.primary}` — `oklch(0.546 0.196 258)`, `≈ #0b6adf`): primary buttons,
  inline links, active navigation, selected segmented control, running status. Hover is the same
  hue at 90% opacity; there is no second blue.
- **On-primary** (`{colors.on-primary}`): text and icons on a blue fill.

### Surface & text

- **Canvas** (`{colors.background}` — `#fafafa`): the app shell and every page body.
- **Surface** (`{colors.surface}` — `#ffffff`): cards, table containers, sidebar, popovers.
- **Foreground** (`{colors.foreground}` — `#0a0a0a`): page titles, table cell values, card titles.
- **Body** (`{colors.body}` — `≈ #454545`): secondary prose inside sections.
- **Muted foreground** (`{colors.muted-foreground}` — `≈ #737373`): form labels' companions, table
  headers, descriptions, timestamps.
- **Faint** (`{colors.faint}` — `≈ #a1a1a1`): placeholders, disabled labels, empty-value dashes.

### Semantics

- **Success / ready** (`#16a34a`), **Warning / pending** (`#d97706`), **Destructive / failed**
  (`{colors.destructive}` — `≈ #e7000b`). Badges use a 10% wash of the same hue for their fill.
- Status is always conveyed by **glyph + text**, never by colour alone.

### Dark mode

Dark mode is a token swap only — no component branches. `:root.dark` and
`@media (prefers-color-scheme: dark)` redefine the same variables:
`--background` → near-black zinc, `--card`/`--sidebar` → `oklch(0.205 0.006 285.885)`,
`--foreground` → `oklch(0.985 0 0)`, `--border`/`--input` → `oklch(1 0 0 / 10%)`.
`--primary` keeps its hue and rises slightly in lightness. Never hard-code a hex in a component.

## Typography

**Inter** for UI text, **JetBrains Mono** for identifiers, money, tokens and code. The system
stack is the fallback; no third face exists.

| Role | Size | Weight | Use |
|---|---|---|---|
| Page title | 15px | 600 | `PageHeader` title, tracking −0.01em |
| Section title | 13.5px | 600 | Card / form section headings |
| Body | 13px | 400 | Table cells, prose, descriptions |
| Label | 13px | 500 | Form labels, button labels, table headers emphasis |
| Meta | 11.5px | 500 | Detail-grid labels, timestamps, hints |
| Table head | 12px | 500 | Column headers, uppercase is never used |
| Metric | 24px | 600 | KPI values, `tabular-nums` |

Rules:

- Never use 14px body text — 13px is the console size, and mixing 13/14 breaks table rhythm.
- Headings take slight negative tracking (−0.01em). Body text is neutral.
- Buttons never use letter-spacing or uppercase.
- Monospace is reserved for machine values: names with IDs, `kubectl` snippets, hashes, amounts.

## Layout

### Shell

- Left sidebar 240px, white surface, 1px right hairline; collapsed state keeps icons only.
- Content area is a flex column: a **sticky** `PageHeader` (56px), then the scrolling body.
- The sidebar and the header never scroll with content.

### Page anatomy

Every screen composes exactly these parts, in this order:

1. `Page` — flex column, owns the viewport height.
2. `PageHeader` — title, optional description, optional badges, optional actions. Pinned.
3. `PageToolbar` (rendered through `ActionFilterBar`) — filters on the left, search and refresh on
   the right. Always the first thing inside the body.
4. `PageBody` — `20px 24px 32px`, flex column, `16px` gap. The only scrolling region.
5. `PageSection` / `DataTable` — the content itself.

Optional `CardSubTabs` sit between the header and the body for resource groups.

### Density

- Card padding: 16–20px. Table row padding: 12px. Toolbar gap: 8px.
- Page body gap: 16px. Nothing uses a gap larger than 20px except KPI grids.
- Side gutters: 24px on desktop, 16px under 640px.

## Elevation & Depth

Depth is a hairline first, a shadow second — never both loudly.

| Level | Treatment | Use |
|---|---|---|
| 0 | `1px` hairline, no shadow | Tables, inputs, dividers |
| 1 | Hairline + `0 1px 2px rgb(0 0 0 / 0.04)` | Cards, sections, buttons |
| 2 | Layered low-alpha shadow | Popovers, dialogs, dropdowns, sheets |

## Shapes

`--radius: 0.75rem` drives everything: 8px (small chrome), 10px (buttons, inputs, selects), 12px
(cards, tables, sections), 16px (large panels). Badges are 6px or full pills for counts. Avatars
are circular. There are no other shapes.

## Components

### Buttons

- `Button` (`default`): blue fill, white label, 32px × 10px radius, 13px/500.
- `Button` (`outline`): canvas fill, 1px `--input` border — the default secondary action.
- `Button` (`ghost`): transparent, hover `--accent` — icon-only actions and row toolbars.
- `Button` (`destructive`): red fill — delete / suspend only, always behind a confirmation dialog.
- Sizes: `default` 32px · `sm` 28px · `lg` 36px · `icon` 32×32 · `icon-sm` 28×28.
- The legacy `.btn` class mirrors these values exactly, so migrated and unmigrated markup render
  identically. New code uses `Button`.

### Inputs & forms

- `Input` / `Select` / native `input` / `select`: 32px, 10px radius, 1px `--input`, white fill,
  focus = `--ring` border + 2px ring wash.
- `FormSection` groups fields into a tinted-white card with an optional title and description.
- `FormRow` is the console standard: 148px label column, flexible control column, 24px column gap,
  10px row padding, hint below the control.
- Required fields mark the label with a red asterisk; errors replace the hint in red.

### Tables

- Always `DataTable` → white surface, 12px radius, 1px hairline, horizontal scroll.
- `TableHead` cells: 36px tall, 12px/500 `--muted-foreground`, `--muted` 40% fill, no uppercase.
- `TableCell`: 12px padding, 13px text, `tabular-nums`.
- Rows: hairline divider, hover `--muted/30`, selected `--accent/60`.
- The actions column is sticky to the right and shares the row background.
- Names use a two-line cell: name (13px) + namespace/ID (11.5px mono, muted).
- Empty tables render `TableEmpty` with `Empty` inside — never a blank body.
- Pagination always sits below the table, right-aligned, with total count and page-size select.

### Status & feedback

- `StatusBadge`: glyph + phase text, 13px. Running/Ready = green, Pending = amber, Failed = red.
- `Pill` / `Badge`: 12px, 10% wash fill, used for scope, cluster and counts in headers and cells.
- `Notice`: icon + message + optional mono hint; `warning` for degraded clusters, `destructive` for
  errors, `info` for platform notes.
- `Empty`: centred icon, one-line title, optional tips list. Used in every list and detail tab.

### Detail views

- `DetailGrid` + `DetailItem`: 11.5px/500 muted label over 13px value; empty values render `—`.
- Long machine values switch to mono and wrap rather than truncate.
- Drawers and detail pages share the same grid so the same object reads the same everywhere.

## Do's and Don'ts

### Do

- Reuse `Page`, `PageHeader`, `PageBody`, `PageToolbar`, `PageSection`, `DataTable`, `FormSection`,
  `FormRow`, `DetailGrid` — consistency is the product.
- Give every list page a description under its title and a scope badge beside it.
- Keep the primary blue for exactly one action per toolbar.
- Use `tabular-nums` for every number and monospace for every identifier.
- Put destructive actions last, styled red, and confirm them.

### Don't

- Don't introduce a second accent colour, gradient or illustration.
- Don't use `float64` or formatted strings for numeric quantities — render exact decimal strings.
- Don't nest a second scroll container inside the page body.
- Don't restyle a single page locally; change the shared primitive or the token.
- Don't use uppercase, letter-spaced table headers or all-caps buttons.
