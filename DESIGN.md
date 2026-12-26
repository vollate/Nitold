---
name: Nitold
description: Compact, content-first browsing and reading for a self-hosted library.
colors:
  background: "#fafafa"
  foreground: "#09090b"
  card: "#ffffff"
  primary: "#18181b"
  primary-foreground: "#fafafa"
  muted-foreground: "#71717a"
  accent: "#f4f4f5"
  destructive: "#dc2626"
  border: "#e4e4e7"
  stage: "#09090b"
typography:
  body:
    fontFamily: "Inter, system-ui, 'Noto Sans CJK SC', 'Microsoft YaHei', sans-serif"
    fontSize: "14px"
    lineHeight: 1.5
  heading:
    fontSize: "2rem"
    fontWeight: 650
    lineHeight: 1.2
    letterSpacing: "-0.025em"
rounded:
  radius: "0.5rem"
spacing:
  actions: "0.55rem"
  stack: "1rem"
components:
  button-primary:
    backgroundColor: "{colors.primary}"
    textColor: "{colors.primary-foreground}"
    rounded: "{rounded.radius}"
    padding: "0.45rem 0.75rem"
  button-secondary:
    backgroundColor: "{colors.card}"
    textColor: "{colors.foreground}"
    rounded: "{rounded.radius}"
    padding: "0.45rem 0.75rem"
  button-danger:
    backgroundColor: "{colors.card}"
    textColor: "{colors.destructive}"
    rounded: "{rounded.radius}"
    padding: "0.45rem 0.75rem"
  button-ghost:
    backgroundColor: "transparent"
    textColor: "{colors.foreground}"
    rounded: "{rounded.radius}"
    padding: "0.45rem 0.75rem"
  input:
    backgroundColor: "{colors.card}"
    textColor: "{colors.foreground}"
    rounded: "{rounded.radius}"
    padding: "0.45rem 0.75rem"
---

# Nitold Design System

## Overview

**Content first, controls in context**

Give covers, titles and reading position the strongest presence. Let people compare works in a stable grid or list. When they enter a task such as multi-select, use the space already occupied by the controls that task replaces.

- Quiet neutral surfaces and a clear reading order.
- Compact rows with stable dimensions across states.
- Secondary detail within reach of the item it explains.

The frontmatter records the base light theme and regular button padding. It omits borders and interaction states. Use the [component rules](#components) and [shared CSS](web/src/styles.css) for these, theme changes and compact overrides. [AGENTS.md](AGENTS.md) defines mandatory action, label, dialog and Reader behavior.

## Colors

Read light values from `:root` and dark overrides from `:root[data-theme='dark']`. Respect the system theme and explicit user choices. Use semantic variables in components.

| Role | CSS variables | Dark theme | Application |
| --- | --- | --- | --- |
| Page | `--background`, `--foreground` | `#09090b`, `#fafafa` | Base canvas and text |
| Surfaces | `--card`, `--popover` | `#121215`, `#16161a` | Grouped content and floating controls |
| Main action | `--primary`, `--primary-foreground` | `#fafafa`, `#18181b` | Filled button and its label |
| Lower emphasis | `--muted-foreground`, `--accent` | `#a1a1aa`, `#27272a` | Secondary text and hover surfaces |
| Edges and focus | `--border`, `--ring` | `#27272a`, `#d4d4d8` | Boundaries and keyboard focus |
| Destructive action | `--destructive` | `#ef4444` | Destructive text and hover border |

The reader stage stays dark in both themes. Pair success, warning and error text with the corresponding background tokens and a readable message. User-defined tag colors blend into the current theme. Keep selection and progress legible without relying on hue alone.

## Typography

The body stack includes CJK fallbacks. Japanese glyphs depend on available system fonts, so check wrapping with real localized labels. Use tabular numbers for changing counts and page positions. Headings share the weight, tracking and line height in the frontmatter. The base sizes for `h2` and `h3` are 1.35rem and 1.05rem. The overview title scales from 1.4rem to 2rem. Keep long titles identifiable and allow metadata to wrap. Use `.mono` for technical values.

## Layout

- The sticky mast is 56px tall. The main shell centers content up to 104rem wide with `clamp(1rem, 3vw, 3rem)` side padding. Settings caps at 90rem and Overview at `min(96vw, 118rem)`.
- The expanded catalog rail is 228px wide. Settings has a 14rem navigation column. At 800px and below both layouts stack. At 600px and below the overview cover and details stack too.
- The automatic thumbnail grid fits columns from 13rem with a 1rem gap. At 650px and below it uses two columns with a 0.65rem gap. Respect explicit column choices. Catalog covers crop to 3:4. Overview covers and page thumbnails fit inside a 3:4 frame.
- The results **container** can narrow before the viewport does. At 65rem and below the view switcher uses named SVGs, at 44rem the batch row condenses, and at 42rem the view actions take a full row. Check with the sidebar open and closed.
- Use `.actions` for wrapping peers and `.stack` for vertical groups. Align related data before introducing another panel. Preserve visible entries and meaningful metadata when removing redundant labels or decoration.

## Elevation & Depth

Panels, books and extended rows share a single border and `--shadow`. Reserve `--floating-shadow` for surfaces that float above content. The sticky mast uses `--glass` and a bottom border. Use a native popover for a local set of options and the shared modal dialog for a decision that must interrupt the task.

## Shapes

Inputs, buttons, panels and cover frames reuse `--radius`. Generic pills use 0.4rem corners. Catalog tag buttons have rounded ends and a 24px minimum height, while overview tag links have a 22px minimum. Keep boundaries visible on interactive peers even in dense rows.

## Components

| Component | Existing pattern |
| --- | --- |
| Actions | Use the four variants in [AGENTS.md](AGENTS.md). Secondary and destructive toolbar peers start with `1px solid var(--border)`. Keep the border visible on hover, using `--destructive` on bordered danger actions. Keep `.primary` for the main action when one exists. Reserve `.ghost` for its documented exceptions. |
| Sizing | Base buttons have a 36px minimum height. `.btn-compact` and `.icon-btn` inherit `--compact-size` (36px, 40px for coarse pointers, local overrides such as 30px in dialog footers). Card tools use 26px with smaller overrides in narrow layouts. Preserve the effective hit area and separation when reducing decoration. Size changing labels with `.action-label`. |
| Forms | Pair visible labels with inputs. Use [shared field validation, Dialog, ErrorBox and Loading](web/src/ui.tsx). Keep a reachable correction path. Preserve the 2px focus ring with 2px offset and the busy dialog's dismissal guard. |
| Catalog | In ordinary browsing the title opens details in every view. Covers open the reader in thumbnail and extended views. Minimal and compact lists omit direct reading links. Respect [display preferences](web/src/browser/display.ts) and the [two-line tag overflow control](web/src/browser/Gallery.tsx) where used. |
| Overview | Keep Read or Continue prominent. Align favorite, plugin, download and deletion according to permissions. Put description and detailed metadata here. |
| Reader | Normal mode keeps controls visible. In fullscreen, a tap at the top or bottom edge, pointer movement to either edge, or Tab reveals the bars. Keep the matching exit action reachable in the header. Hidden bars stay inert. Preserve the [existing display logic](web/src/reader/useReaderDisplay.ts). |
| Feedback | Use brief changes of background and border color (150ms). Honor reduced motion. Show pending, failed and completed states at the affected operation. |

## Do's and Don'ts

### Do

- **Do** compare the same populated view at 390×844 and 1280×900 before and after a layout change.
- **Do** keep the active scope, selection and consequences clear when controls collapse.

### Don't

- **Don't** remove required borders, focus indicators or status text to make a row look quieter.
- **Don't** trade readable results for oversized headings, nested panels or repeated explanations.
