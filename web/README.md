# Nitold web

Dark-first Chinese comic library, reader, and management console. React Router owns the browser URLs; TanStack Query loads server-filtered lists. The catalog's library, DSL, ordering overrides and page live in the URL. Missing `sort` and `order` use the signed-in user's cached and synced `ui_settings.browser` preferences (initially `updated_at` descending). Only the sort controls save a new preference. The reader snapshots the list order for paging. Random order is a stable shuffle per user; reversing it traverses the same shuffle backwards. Admin queries are never used to populate catalog suggestions or the manager workspace.

## Develop and verify

From `web/` (Node 24+, pnpm):

```sh
pnpm install
pnpm dev          # Vite proxies /api and /media to http://127.0.0.1:8080
pnpm run build    # strict TypeScript check, then Vite → dist/
pnpm test         # client, pagination/spreads and progress concurrency
pnpm test:browser # production bundle, headless Chrome, mocked HTTP responses
```

Use the Vite browser origin (e.g. `http://localhost:5173`) as the backend's `PUBLIC_BASE_URL` in development. Access the frontend and its proxies at that same origin. The browser sets `Origin`; the client never fabricates it. For the browser test, install Google Chrome on PATH or set `CHROME_BIN` to a Chromium executable. No database, containers or real credentials are used by these tests.

From the repository root, `just web-build` generates `web/dist/` and `go test ./web/... && go build ./web/...` verifies the embed handler. Mount `web.Handler()` as the **fallback after** the backend's `/api/`, `/media/` and service endpoints. `dist/` is generated at build time (via `just` or the multi-stage Docker build) and is not committed to git.

## Reader behavior

`src/reader/` separates spread layout, optimistic-concurrency sync, and the metadata drawer. Left/right click zones, arrow keys or A/D follow the selected reading direction. Space advances, F toggles fullscreen, I opens info, and Escape dismisses the drawer or returns to the library. Only user navigation queues a cloud progress write. Reader Defaults and the reader settings panel can instead enable local-only progress for the signed-in account in this browser. In this mode turns save immediately and do not update cloud progress. By default, paged mode pre-decodes four pages ahead and one behind. Set preload pages to 0 to disable lookahead, or choose up to 20. Page turns keep the previous spread visible until the new one is ready. Keepalive flush on pagehide/unmount is best effort; abrupt process termination cannot guarantee delivery. A stale CAS version triggers `/open` to resume authoritative state rather than overwriting another device's position.

## Network inventory

JSON routes below are relative to **`/api/v1`**. `src/api/client.ts` centralizes requests, errors, session-scoped CSRF recovery and media URLs; `src/api/types.ts` defines payload shapes. Auth cookies are same-origin. CSRF is cached in memory/sessionStorage; concurrent missing-token writes share one rotation. A rejected `csrf_invalid` write can recover once, not an ordinary 403/409/429.

| Method     | Path                                                                                                              |
| ---------- | ----------------------------------------------------------------------------------------------------------------- |
| POST       | `/auth/login`, `/auth/register`, `/auth/csrf`, `/auth/logout`                                                     |
| GET        | `/auth/me`, `/libraries`                                                                                          |
| POST       | `/libraries/{id}/scan`                                                                                            |
| GET        | `/archives?library_id=&q=&sort=&order=&limit=&offset=`, `/labels?library_id=&q=` (empty optional filters omitted) |
| GET, PATCH | `/archives/{id}`                                                                                                  |
| POST       | `/archives/{id}/open`                                                                                             |
| PUT        | `/archives/{id}/progress`, `/archives/{id}/read-status`                                                           |
| GET, POST  | `/admin/libraries`, `/admin/users`, `/admin/groups`, `/admin/label-gates`, `/admin/label-rules`                   |
| GET        | `/admin/labels`                                                                                                   |
| POST       | `/admin/libraries/{id}/grants`, `/admin/groups/{id}/members`, `/admin/invitations`                                |
| PATCH      | `/admin/users/{id}/role`, `/admin/users/{id}/disable`                                                             |
| DELETE     | `/admin/libraries/{id}/grants/{grantId}`, `/admin/label-gates/{id}`, `/admin/label-rules/{id}`                    |

The client additionally supports `POST /auth/logout-all` and the M0 `GET /libraries/{id}/archives`; the M1 browser uses the unified `/archives` search.

Authenticated media (absolute paths):

- `GET /media/v1/archives/{id}/cover?preset=thumb`
- `GET /media/v1/archives/{id}/revisions/{rid}/pages/{pageNo}?preset=original` or `preset=desktop` (server-negotiated format)
- `GET /media/v1/archives/{id}/download`

## M2 additions

- The catalog sidebar groups categories by visibility. Unfiltered static categories use their custom order unless explicitly sorted. Dynamic categories and categories combined with searches, filters or sorting use the archive search DSL. Favorites, counts, and suggestions always come from scoped endpoints (not the admin label directory).
- In the reader, **Webtoon · 连续竖读** reserves manifest dimensions and observes individual images/slices inside the scrolling stage. Scrolling changes the logical page, not the tile number. **保存为阅读默认值** syncs mode, reading direction, fit and preset without overwriting unrelated preference keys. The drawer's personal note keeps the local draft on a version conflict.
- In the console, **启动后台扫描** starts or reattaches to an active scan; **后台任务** reopens jobs after navigation. EventSource reconnects using the browser's Last-Event-ID; a scoped job snapshot supplies terminal state. Missing counters display as `—`, not fabricated zeros. The synchronous scan remains available for M1. LANraragi import is admin-only; changing the target or file invalidates the prior preview.

| API area | Additional paths (relative to `/api/v1`) |
| --- | --- |
| Jobs | `/libraries/{id}/scan-jobs`, `/jobs`, `/jobs/{id}`, `/jobs/{id}/cancel`, `/jobs/{id}/events` |
| Discovery | `/archives` (including `last_read_at`, signed cursor), `/labels` (library-scoped autocomplete) |
| Categories | `/categories`, `/categories/{id}`, `/categories/{id}/archives`, `/categories/{id}/archives/{archiveId}`, `/categories/{id}/order` |
| Personal | `/archives/{id}/favorite`, `/me/favorites`, `/archives/{id}/bookmarks`, `/bookmarks/{id}`, `/me/bookmarks`, `/archives/{id}/note`, `/me/preferences`, `/archives/{id}/reader-settings` |
| Migration | `/admin/imports/lrr/preview`, `/admin/imports/lrr/{runId}/apply`, `/admin/imports/lrr/runs` |

Tile media: `/media/v1/archives/{id}/revisions/{rid}/pages/{pageNo}/tiles/{tileIndex}?format=auto[&max_width=N]`.
