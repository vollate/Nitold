# Nitold

## Frontend Design

- For user-facing design, implementation and review in `web/`, use [nitold-ui-design](.agents/skills/nitold-ui-design/SKILL.md). See [PRODUCT.md](PRODUCT.md) for user tasks and [DESIGN.md](DESIGN.md) for the existing visual system.
- Before changing layout or behavior, identify the primary task in each affected state. Decide what stays visible, what opens on demand and what appears only with a selection, permission, error or running job.
- Maximize useful information density and minimize visual noise. Group by alignment and spacing. Keep the main path, required inputs, active filters, errors and recovery discoverable. Never invent content or features to fill space.
- Use [Impeccable](.agents/skills/impeccable/SKILL.md) for focused design work as needed. From the repository root, pass the affected file to `context --target` (use `web/src/main.tsx` for app-wide work). Automatic design hooks are intentionally off.
- All repository rules below take precedence over conflicting design guidance, including Impeccable suggestions.
- For UI changes, check rendered desktop and mobile states against the previous behavior. Verify the main task, keyboard and touch access, and how much useful content fits. For review-only requests, report findings without editing the UI.

## UI Button & Action Bar Rules

Use exactly four variants:

| Variant | Scope |
| --- | --- |
| Primary `.primary` | Filled accent CTA (Read/Continue, Save, Run). At most one per toolbar, card action row, form or dialog footer. |
| Secondary (default) | `<button>`, `.button`, `.btn-compact`, `.icon-btn`: visible solid border (`border-color: var(--border)`) for all peer actions in toolbars, overview, drawers and settings rows. |
| Destructive `.danger` | Red foreground, destructive hover tint. Match sibling borders: bordered `.danger` or `.danger.btn-compact` in Overview, Drawer, Settings, RecycleBin and MissingGalleries; borderless only with other borderless menu items. Keep the border on hover. |
| Ghost `.ghost` | Borderless. Only for `.dialog-actions` dismissals (Cancel, No, Discard), uniformly borderless popover menus (`.batch-menu`, `.account-menu`), or micro-icons embedded in text/headings (e.g. `.reader-title` Copy). |

- Never mix bordered and ghost peers in `.actions` or `.overview-actions` toolbars. No `ghost danger` next to bordered buttons. Dialog footers use the order below.
- Match peer heights; compact rows use `.btn-compact` / `.icon-btn` at `--compact-size`. No width or height changes on hover, active, loading or confirmation. Reserve space for changing labels.
- Browser check: bordered peers have nonzero computed `borderTopWidth` and nontransparent `borderTopColor`.

## Label Brevity & Cross-Surface Terminology Rules

One concept = one short label across Overview, Reader Drawer, BatchBar, Settings and dialogs. Toolbar/menu labels: 1–2 English words, 2–4 Chinese/Japanese characters (use the exact glossary spellings below). Omit container names and consequences; put details in the dialog body or tooltip.

| Action | English | 简体中文 | 日本語 |
| --- | --- | --- | --- |
| Soft-delete archive (`common.delete`) | Delete | 删除 | 削除 |
| Permanent deletion (Recycle Bin / Missing Galleries only) | Delete permanently | 永久删除 | 完全に削除 |
| Empty Recycle Bin | Empty | 清空 | 空にする |
| Restore | Restore | 恢复 | 復元 |
| Download | Download | 下载 | ダウンロード |
| Plugin picker / execute | Plugin / Run | 插件 / 运行 | プラグイン / 実行 |

- Never label a button/menu item `Move to Recycle Bin` / `移入回收站` / `ゴミ箱へ移動`. Append `(n/total)` to batch Delete only for partial manage access; bulk restore/permanent deletion may append `(count)`.
- Shared components must not fork labels or variants by surface. `TrashButton` always renders `common.delete` with `className="danger btn-compact"`.

## Icons, Dialogs & UX Invariants

- Use SVGs from `web/src/ui/Icons.tsx`, never Unicode controls (`▶`, `⊞`, `✕`). Give icon-only actions localized accessible names.
- Confirm every destructive action in `<Dialog>` before mutation. In `.dialog-actions`: `.ghost` Cancel left, bordered `.danger` Confirm right. State the scope and consequences: recoverable via Settings → Recycle Bin before cleanup, irreversible source-file deletion from disk, or metadata-only removal for missing galleries.
- `web/src/i18n/locales/{en,zh-CN,ja}.ts` must have identical keys and interpolation placeholders per key.
- Reader: no center-click to hide chrome; no Description in the drawer. No Bookmarks or Personal Notes. Keep tags ~22px tall; never render `-tag` pills or `:untag` as a tag.

## Repository & Verification Conventions

- `internal/`: Go services, catalog, jobs and HTTP API. `web/`: React/TypeScript, shared CSS and browser fixtures.
- `migrations/`: Goose SQL. DDL as `migrator`, runtime grants to `qi_app`; reset role. Isolate `ALTER TYPE ... ADD VALUE` with `-- +goose NO TRANSACTION`. Supply symmetric Down migrations; document irreversible exceptions.
- Run from the repository root; build the web bundle before browser tests:

```sh
go vet ./...
go build ./...
go test -race -count=1 ./internal/...
(
  cd web || exit 1
  pnpm exec prettier --write "src/**/*.{ts,tsx,css}" "tests/**/*.{ts,mjs}" vite.config.ts
  pnpm run build && pnpm test
  CHROME_BIN=/usr/bin/chromium pnpm run test:browser
)
git diff --check
```
