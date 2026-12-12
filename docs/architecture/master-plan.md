# Nitold：Canonical Master Architecture Blueprint (v3)

状态：**已按审查意见收敛的实现蓝图，准备进入 M0 编码**。本目录四份文档为唯一规范：

- [schema.postgres.sql](schema.postgres.sql) — PostgreSQL 16/17+ 权威 DDL（配套可复现验证脚本 `tests/sql/verify_baseline.sql`）
- [redis-caching.md](redis-caching.md) — 进程内授权缓存 + 单 Redis 共享热数据与限流合同
- [js-plugin-spec.md](js-plugin-spec.md) — 基于 Deno Sidecar 的外部站点标签刮削 JS 插件规范
- [architecture-review.drawio](architecture-review.drawio) — 系统架构、权限架构及看图/改图泳道图

目标规模：**10–100 用户、5,000–100,000 归档（数百万 archive-label 关联）**，自托管单机/NAS 友好。

---

## 1. 核心设计裁决（ADR 摘要）

| 决策项 | 最终拍板 | 理由 |
|---|---|---|
| 数据库与缓存 | **PostgreSQL 16/17 (`pgx/v5` + `sqlc` + `goose`) + 单实例 Redis 7.4 (`go-redis/v9`)** | PG 提供 MVCC、RLS、全文/trigram 索引与 `SKIP LOCKED` 队列；单 Redis 扛共享热读与限流，零运维负担 |
| 权限模型 | **三层角色 `user` / `manager` / `admin` + Library 范围 + Label 规则（无位掩码）** | 去掉 `roles`/13 项能力表/位掩码/`expires_at`/`quarantine`，直观易配，彻底消除默认库无法编辑的 Bug |
| `untag` 与 `new` 分离 | **全局系统标签 `untag`（未打标签自动挂、打标自动消）** vs **按用户独立 `new`（未打开当前 revision）** | `untag` 便于一键筛选未刮削新书跑 JS 刮削插件，且可直接复用 Label Gate 隐藏未分类新书；`new` 保持每人独立阅读提醒 |
| 授权缓存 vs Redis | **Session/ACL 走 Go 进程内缓存（同步失效 + Redis Pub/Sub）；Redis 专放跨用户共享热数据与限流** | 10–100 人授权数据仅几 MB；去掉复杂的 `invalidation_queue`/`outbox_events`/跨 COMMIT 屏障；取消命中率极低的按用户搜索页缓存 |
| 媒体分层 | **纯 Go 归档/文件夹在 App 进程高并发直读**；**`cshum/vipsgen` + Poppler 在 `nitold-media-worker` 常驻进程池（2–4 进程）运行** | 原图直出零 IPC；C/Native 解码隔离防崩防 OOM，常驻池消除单 job 冷启动吞吐瓶颈 |
| JS 插件定位 | **专注外部站点标签刮削与自定义脚本（Deno Sidecar，2–4 并发，支持批量与 Dev 热重载）** | 不做未要求的内置 ComicInfo/文件名提取；支持 `readCoverThumb()` 与二进制 `fetch`（以图搜图） |
| 客户端与迁移 | **Web 优先（React + TS + Vite，`embed.FS`）**；**仅迁移 LANraragi 的 labels 与 categories** | 无 LRR 兼容 API、无 OPDS、无 Perl 插件、不迁移旧阅读进度 |

---

## 2. 技术栈与系统拓扑

### 2.1 技术栈

- **后端**：Go 1.24+ Modular Monolith（`net/http` + `chi/v5`、`pgx/v5` + `sqlc` + `goose`、`go-redis/v9`、`os.OpenRoot`/`os.Root`）。
- **数据库**：PostgreSQL 16/17+（双角色：`migrator` 仅离线迁移，`qi_app` 唯一运行角色，个人表启用 `ENABLE + FORCE RLS`）。
- **缓存与协调**：单实例 Redis 7.4（`maxmemory 256mb`、`volatile-lfu`、无持久化、ACL、全数据 Key 带 TTL）。
- **图片与 PDF 处理**：`nitold-media-worker` 无网隔离容器，内含 `github.com/cshum/vipsgen` 生成的 `internal/media/vips`（绑定锁定版本 `libvips`）与 Poppler（`pdfinfo`/`pdftoppm`）。
- **JS 插件沙箱**：可选 `nitold-plugin-runner` 无网隔离 Deno 容器（`--profile plugins` 按需启用）。
- **前端**：React + TypeScript + Vite + React Router + TanStack Query/Virtual + Tailwind，构建产物通过 `embed.FS` 嵌入 Go 单二进制。
- **边缘代理**：Caddy 提供 TLS + HTTP/2 + HTTP/3（TCP/UDP 443）；禁止 mutation 走未防重放的 0-RTT；所有 `/media/v1/*` 必须经 Go 鉴权，无公开静态媒体目录。

### 2.2 运行拓扑

```text
Browser (React SPA)
   │  HTTPS (H2 / H3)
   ▼
Caddy Reverse Proxy
   │  Private HTTP
   ▼
Go App / Coordinator / Broker (cmd/nitold)
   ├── 进程内 Auth/ACL 缓存 (TTL 60s, 同步失效 + Redis Pub/Sub)
   ├── 纯 Go 高并发直读: ZIP / RAR / 7z / TAR / Folder (os.Root) + /library:ro + /scratch
   ├── PostgreSQL 16/17  (权威数据、FORCE RLS、SKIP LOCKED Jobs)
   ├── Single Redis 7.4  (跨用户共享热数据、限流、fill 锁、Pub/Sub)
   ├── Unix Socket ──▶ nitold-media-worker (network: none, 常驻 2–4 进程池: vipsgen + Poppler)
   └── Unix Socket ──▶ nitold-plugin-runner (可选, network: none, Deno 2–4 并发 + Dev 模式)
```

### 2.3 Go 项目目录布局

```text
cmd/nitold/           # serve, migrate, admin bootstrap/recover, import-labels
cmd/nitold-media-worker/      # 常驻进程池 supervisor + vipsgen / Poppler worker
cmd/nitold-plugin-runner/     # trusted launcher + Deno subprocess pool / Dev 模式
api/openapi.yaml          # /api/v1 + /media/v1 契约
api/plugin/v1/            # manifest.schema.json, JSON-RPC schema
internal/
  app/                    # 装配、优雅关闭、连接池
  config/                 # 类型化配置与启动自检
  auth/                   # Argon2id, Sessions, CSRF, Invitations, 可选 OIDC
  authz/                  # 3层角色判定、Library/Label 范围编译、SQL Predicate 生成
  catalog/                # Libraries, Archives, Revisions, Labels/Aliases, untag 协同
  search/                 # DSL Lexer/AST/SQL 编译器、Keyset 分页、Facets/Autocomplete
  personal/               # 云端阅读进度(carry-over)、new 状态、书签、收藏、笔记、偏好
  categories/             # 静态(有序)/动态分类
  jobs/                   # PG SKIP LOCKED 持久任务、Lease/Fencing、SSE 事件
  plugins/                # 配置、批量运行、Dry-Run/Apply、Go Broker (SSRF + AES-GCM Vault)
  media/                  # MediaSource/PageReader 接口、纯 Go 6 格式适配、缓存与配额
  media/vips/             # cshum/vipsgen 生成绑定 (libvips && cgo)
  importer/lrr/           # LANraragi backup.json / 只读 Redis 白名单标签分类导入
  storage/pg/             # sqlc 查询、pgx 事务、SET LOCAL app.user_id
  cache/                  # 进程内 Auth 缓存 + Redis 共享热缓存/限流/PubSub
  httpapi/                # 路由、中间件、Media Delivery、SSE
migrations/               # goose 迁移脚本
web/                      # React + TS + Vite SPA
sdk/plugin/               # @nitold/plugin-sdk (.d.ts)
build/                    # 锁定版本 Dockerfile 与 docker-compose.yml
tests/sql/                # 可复现 PostgreSQL 基线验证脚本 (verify_baseline.sql)
tests/{integration,acl,media,plugins}/
```

---

## 3. 多用户与三层权限体系

### 3.1 身份与会话

- 默认 **Invite-only**，无匿名浏览、无开放注册。
- `nitold admin bootstrap`：在无有效 `admin` 时通过 TTY 创建首位管理员；数据库触发器 `guard_user_security` 阻止删除、禁用或降级最后一个有效 `admin`。
- 密码采用 Argon2id PHC（初始 `64 MiB / t=3 / p=1`）+ PG `login_backoffs` 指数退避 + Redis 限流。
- 会话 Cookie：`__Host-nitold_session; Secure; HttpOnly; SameSite=Lax; Path=/`（256-bit 随机值，PG 存 SHA-256 摘要，绝对 30 天 / idle 7 天）；写操作强制校验 CSRF Token + Origin。
- 修改密码、禁用用户、变更角色、注销全部设备时自动递增 `users.session_epoch`，所有旧会话即时失效。

### 3.2 三层角色 + 统一范围模型（无位掩码）

用户表直接保存角色 `users.role IN ('user', 'manager', 'admin')`：

| 角色 | 能力范围 | Library & Label 范围约束 |
|---|---|---|
| **`user`（普通用户）** | **只能看**：搜索、浏览、看图、下载原包/PDF/目录 ZIP、维护个人进度/收藏/书签/笔记/私人书架 | 受 `library_grants` + `label_gates` + `label_rules` 限制 |
| **`manager`（管理用户）** | **可看 + 可管理**：编辑授权范围内作品的标题/简介/封面/增删标签（含受限标签）、管理共享分类、触发库扫描、运行 JS 刮削插件 | 受 `library_grants (can_manage=true)` + `label_gates` + `label_rules` 限制 |
| **`admin`（超级管理员）** | **完全控制权**：看/改全部内容、管理用户与用户组、配置 Library 与 Label 范围/受限标签、安装与配置插件、导入与系统设置 | **不受内容范围限制**；他人私人进度/书签/笔记/私人分类仍由 RLS 隔离 |

### 3.3 范围规则与判定公式

- **Library 范围 (`library_grants`)**：可绑定**单用户**或**用户组**；含 `can_manage boolean`（仅对 `manager` 生效，`user` 角色永远只读）。
- **受限标签 (`label_gates`)**：将某个 label 或整个 namespace 设为受限门禁（可全局或按库）；对 `user` 和 `manager` 默认隐藏，必须显式 `allow` 才可见。
- **标签规则 (`label_rules`)**：可绑定**单用户**或**用户组**，针对 `label` 或 `namespace` 配置 `allow` 或 `deny`（**`deny` 永远优先于 `allow`**；组 deny 覆盖用户 allow，namespace deny 覆盖精确 label allow）。
- **库默认可见性 (`libraries.default_label_visible`)**：
  - 默认 `true`：具备该库读权限的用户默认可看普通标签作品；给 `rating:r18` 等敏感标签加一条 Gate 或 Deny 立即隐藏。
  - 可选 `false`（严格白名单模式）：所有标签默认隐藏，必须显式 `allow` 才可见。

**精确判定逻辑**：

```text
if u.role == 'admin' and u.status == 'active':
    can_read(u, archive)   = true
    can_manage(u, archive) = true
else:
    has_lib_read(u, b)   = exists library_grants matching (u or u.groups) on library b
    has_lib_manage(u, b) = (u.role == 'manager') AND exists library_grants(..., can_manage=true) on b

    gated(b, l)          = exists label_gates matching (b or global) on (l or l.namespace)
    allowed(u, b, l)     = exists label_rules(effect='allow') matching (u or u.groups), (b or global), (l or l.namespace)
    denied(u, b, l)      = exists label_rules(effect='deny')  matching (u or u.groups), (b or global), (l or l.namespace)

    label_visible(u,b,l) = NOT denied(u,b,l) AND (allowed(u,b,l) OR (b.default_label_visible AND NOT gated(b,l)))

    can_read(u, archive) =
        u.status == 'active'
        AND archive.status == 'ready'
        AND has_lib_read(u, archive.library_id)
        AND (for ALL labels l attached to archive: label_visible(u, archive.library_id, l))

    can_manage(u, archive) =
        can_read(u, archive) AND has_lib_manage(u, archive.library_id)
```

### 3.4 SQL 前置过滤与零泄露

- 所有搜索、总数、facets、标签自动补全、分类列表、直链、缩略图、原图下载、SSE 均复用 `internal/authz` 编译出的同一 SQL 过滤条件，**严禁查出来在 Go 层过滤**。
- **高效 SQL 编译**：
  - `default_label_visible = true` 时，传小的 `blocked_label_ids` 数组：`AND NOT EXISTS (SELECT 1 FROM qi.archive_labels al WHERE al.archive_id = a.id AND al.label_id = ANY($blocked))`
  - `default_label_visible = false`（严格白名单）时，反转为传小的 `allowed_label_ids` 数组：`AND NOT EXISTS (SELECT 1 FROM qi.archive_labels al WHERE al.archive_id = a.id AND NOT (al.label_id = ANY($allowed)))`
- 无权或不存在的对象统一返回 **`404`**，不泄露存在性或计数。

---

## 4. `untag` 系统标签、个人空间与搜索

### 4.1 全局 `untag` vs 按用户 `new`

| 概念 | 归属 | 触发与消除规则 | 典型用途 |
|---|---|---|---|
| **`untag`**（系统标签 `:untag`，`is_system=true`） | **全局作品级** | 新入库无真实标签自动挂上；人工编辑或 JS 插件打上**任意真实标签**时自动移除；若所有真实标签被删光则自动恢复 | 搜索 `untag` 一键筛出未刮削新书批量跑 JS 插件；管理员可给 `untag` 加 Gate 让未分类新书先对普通用户隐藏 |
| **`new`**（派生自 `user_archive_state.seen_revision_id`） | **按登录用户独立** | 作品首次发布或更新到新 revision 时，对每个用户独立显示 `new`；仅当该用户实际打开阅读后才消除 | 提醒“你还没看过这本或它的新章节”，互不影响 |

### 4.2 云端个人空间与 RLS

- **全部按 `user_id` 存 PostgreSQL 云端**，换设备自动同步，且 9 张个人/分类表启用 `ENABLE + FORCE ROW LEVEL SECURITY`（每个 pgx 事务执行 `SET LOCAL app.user_id`）：
  - `user_archive_state`：`read_status ('unread' | 'in_progress' | 'read')`、`seen_revision_id`、`last_read_at`
  - `user_revision_progress`：每 revision 独立页码（1-based `current_page` / `furthest_page` / `page_offset` + `row_version` 乐观锁 CAS）。**翻页写进度不锁 `users` 行**，高并发翻页零锁竞争；更新 revision 后首次打开由 `resume_revision_progress()` 自动按页面内容 hash 或有序前缀安全继承进度。
  - `user_bookmarks`、`user_favorites`、`user_notes`、`user_preferences`、`user_archive_reader_settings`
  - `categories`（`personal` / `shared` / `global`，`static` 带 `position` 排序 / `dynamic` 存版本化 AST）与 `category_archives`

### 4.3 搜索 DSL 与索引

- 语法：`artist:alice`、`language:"chinese"`、`-rating:r18`、`untag`、`new:true`、`unread:true`、`favorite:true`、`category:"name"`、`title:"..."`、括号、`AND/OR/NOT`、通配符 `*`。
- 输入上限 4096 bytes、AST ≤ 128 节点、页大小 1..100，Keyset 分页（HMAC 签名 cursor）。
- 索引：`archive_labels(label_id, archive_id)` + `archive_labels(archive_id, label_id)`、`archives` `tsvector` GIN + `title_sort` `pg_trgm` GIN、`labels`/`label_aliases` `pg_trgm` + `text_pattern_ops`、`label_key_registry` 跨表并发唯一仲裁。

---

## 5. 全格式媒体管线与 `cshum/vipsgen`

### 5.1 两层分工（高并发直读 + 隔离 C Worker 常驻池）

**当前实现与规划的区别：** `pdfinfo`、`pdftoppm` 由 app 启动，窗口 PNG 存在 scratch；下文的 Poppler worker 隔离是规划，不是当前部署边界。7z 的索引和解码由 app 的限内存子进程完成，只继承已打开的只读归档，流式返回成员；media-worker 只接收渲染所需的图片字节。

1. **App / Scanner 进程内纯 Go 读取（零 IPC、高并发）**：
   - 支持 **ZIP/CBZ**（`archive/zip`）、**RAR/CBR**（`nwaples/rardecode/v2`）、**7z/CB7**（`bodgit/sevenzip`）、**TAR/.tar.gz/.tar.zst**（`archive/tar` + `klauspost/compress/zstd`）、**文件夹单图**（Go 1.24+ 标准库 `os.OpenRoot`/`os.Root`，跨平台防路径穿越与 symlink 逃逸）。
   - 请求原图（无需转码）或下载原包时，Go 进程鉴权后直接流式返回（大原包下载附带速率/带宽限制与每 1s/1MiB 会话复核）。
   - **Solid RAR/7z 与压缩 TAR**：首次打开或渲染时经 `singleflight` 一次性解压至 `/scratch/<revision_id>/`（8 GiB 配额 + LRU 淘汰），后续翻页直接读盘。
   - 统一硬预算：单页源文件 ≤ 128 MiB（流式原图）；缓冲渲染输入、派生输出及 worker IPC ≤ 64 MiB、单归档展开 ≤ 20 GiB、条目 ≤ 100,000、页数 ≤ 20,000、有界 LRU 句柄池。

2. **无网隔离 `nitold-media-worker` 常驻进程池（仅跑 C/Native 库）**：
   - 负责 **`cshum/vipsgen`（libvips）** 图像缩略图/转 WebP/长图切片，以及 **Poppler（`pdfinfo`/`pdftoppm`）** PDF 渲染。
   - **常驻进程池**：容器内默认常驻 `N = min(CPU数, 4)` 个 worker 子进程（每个子进程内固定 `VIPS_CONCURRENCY=1`、`MaxCacheSize=0`），处理满 500–1000 个任务或 RSS 超过 256 MiB、或单任务超时（图片 10s / PDF 20s）时由 Supervisor 强杀并拉起新槽位，兼顾吞吐与防 C 内存碎片/崩溃隔离。
   - **PDF 窗口预渲染**：`pdftoppm` 渲染第 `N` 页时按需顺带渲染小窗口（如 `N..N+2`）落盘 `/cache`，避免大 PDF 翻页重复解析。
   - **调度优先级**：当前阅读页 > 预加载/缩略图 > 后台扫描预生封面。

### 5.2 `cshum/vipsgen` 集成与长条 Webtoon 切片

- 使用 `github.com/cshum/vipsgen/v2/cmd/vipsgen` 在锁定 `libvips` 版本的 builder 镜像中生成本地绑定 `internal/media/vips`（带 `libvips && cgo` build tag，同时保留无 CGo 纯 Go 编译检查）。
- **显式安全加载**：按 magic 显式调用 `NewJpegloadSource` / `NewPngloadSource` / `NewWebploadSource` / `NewGifloadSource` / `NewHeifloadSource`；编译裁剪 `-Drsvg=disabled -Dpoppler=disabled -Dpdfium=disabled -Dmagick=disabled` 并配合 `vips_operation_block_set` 阻断未授权 loader；自动 EXIF 方向校正 + sRGB 转换 + `KeepNone` 清元数据。
- **长条 / Webtoon 切片**：`archive_pages` 允许原始页高达 `65536 × 262144`（总像素 ≤ 128 MP，已实测 `1200×60000`）；输出 WebP 时超过 16383px 自动按 `≤8192px` 高度切分为有序 tiles（单 tile ≤ 24 MP、边长 ≤ 16383），仍归属同一逻辑 `page_no`。

### 5.3 派生图磁盘缓存与 HTTP 缓存头

- 路径：`/cache/recipes/<h>.json` + `/cache/blobs/<artifact_sha256>.<ext>`（20 GiB 配额，85% 淘汰至 75%，原始 `/library:ro` 永不淘汰）。
- 因为 `/media/v1/archives/{id}/revisions/{rid}/pages/{pageNo}` 绑定不可变 `rid` 与配方参数，默认返回 **`Cache-Control: private, max-age=3600`** + `ETag: artifact_sha256`（浏览器本地私有缓存，缩略图墙与回翻无需逐张发 304；共享设备模式可切 `no-store`）。

---

## 6. Web 前端、LANraragi 标签/分类导入与部署

### 6.1 Web 端（React + TS + Vite）

- **书库浏览器**：标签搜索栏（含 `untag`、`new:true`、include/exclude pills、自动补全）、多维排序（入库时间/标题/最近阅读/页数）、随机看一本、静态/动态分类侧栏、缩略图虚拟滚动墙。
- **Web 阅读器**：单页/双页（含宽图与封面偏移）、RTL/LTR/Webtoon 竖向切片懒加载、前 2–4 页 / 后 1 页有界预加载（不触发进度更新）、键盘/触控手势、云端进度节流同步（`If-Match`）与书签。
- **管理后台**：
  - `admin`：用户/组管理、三层角色分配、Library 授权、Label Gate（受限标签）与 Allow/Deny 矩阵、JS 插件安装/配置/Dev 模式、LANraragi 标签分类导入、审计日志。
  - `manager`：授权范围内的作品元数据与批量改标签、手动重生成缩略图、触发扫描、批量运行 JS 刮削插件（如针对 `untag` 一键刮削）。

### 6.2 LANraragi 标签/分类导入（仅限 Labels & Categories）

- 输入：LANraragi `backup.json`（流式 JSON 解析，上限 256 MiB / 100k 归档）或只读 Redis 白名单字段（`name`/`tags`/categories）。忽略进度、收藏、tankoubons、sessions 等其他旧状态。
- 匹配策略：限定目标 Library，按 `SHA1(first min(file_size, 512000) bytes)` → 相对路径 → 人工确认；Dry-Run 预览冲突后幂等写入；导入真实标签后自动触发移除 `untag`。

### 6.3 标准 Docker Compose 部署

默认 4 个核心服务（**1 个 App + PostgreSQL 17 + 1 个 Redis 7.4 + 常驻池 `nitold-media-worker`**），JS 插件通过 `--profile plugins` 按需启停，普通 `docker compose up -d` 开箱即用（无需嵌套 OCI daemon 或手工 cgroup v2 delegation）：

```yaml
services:
  app:
    image: nitold/app:${NITOLD_VERSION}
    command: [serve]
    user: "10001:10001"
    environment:
      DATABASE_URL_FILE: /run/secrets/pg_app_url
      REDIS_URL_FILE: /run/secrets/redis_app_url
      VAULT_KEK_FILE: /run/secrets/vault_kek
      MEDIA_ENDPOINT: unix:///run/nitold-media/media.sock
      PLUGIN_ENDPOINT: unix:///run/nitold-plugin/plugin.sock
      PLUGINS_ENABLED: ${NITOLD_PLUGINS_ENABLED:-false}
    secrets: [pg_app_url, redis_app_url, vault_kek]
    volumes:
      - '${NITOLD_LIBRARY_ROOT}:/library:ro'
      - derivatives:/cache
      - scratch:/scratch
      - media-ipc:/run/nitold-media
      - plugin-ipc:/run/nitold-plugin
    read_only: true
    tmpfs: ["/tmp:size=64m,uid=10001,gid=10001,mode=0700"]
    cap_drop: [ALL]
    security_opt: ["no-new-privileges:true"]
    mem_limit: 1g
    pids_limit: 128

  postgres:
    image: postgres:17
    environment:
      POSTGRES_DB: nitold
      POSTGRES_PASSWORD_FILE: /run/secrets/pg_bootstrap_password
    secrets: [pg_bootstrap_password]
    volumes: [pgdata:/var/lib/postgresql/data]
    mem_limit: 2g

  redis:
    image: redis:7.4
    command: [redis-server, /run/secrets/redis_conf]
    secrets: [redis_conf, redis_users_acl]
    read_only: true
    tmpfs: ["/data:size=16m", "/tmp:size=16m"]
    cap_drop: [ALL]
    security_opt: ["no-new-privileges:true"]
    mem_limit: 384m
    pids_limit: 64

  nitold-media-worker:
    image: nitold/media:${NITOLD_VERSION}
    command: [supervise]
    user: "10001:10001"
    network_mode: none
    read_only: true
    cap_drop: [ALL]
    security_opt: ["no-new-privileges:true"]
    mem_limit: 1536m
    memswap_limit: 1536m
    pids_limit: 256
    cpus: 2.0
    environment:
      NITOLD_WORKER_POOL_SIZE: "2"
      NITOLD_WORKER_MAX_JOBS_PER_PROC: "500"
    tmpfs: ["/tmp:size=64m,uid=10001,gid=10001,mode=0700"]
    volumes:
      - media-ipc:/run/nitold-media
      - '${NITOLD_LIBRARY_ROOT}:/library:ro'
      - derivatives:/cache
      - scratch:/scratch

  nitold-plugin-runner:
    profiles: [plugins]
    image: nitold/plugin-runner:${NITOLD_VERSION}
    command: [serve]
    user: "10001:10001"
    network_mode: none
    read_only: true
    cap_drop: [ALL]
    security_opt: ["no-new-privileges:true"]
    mem_limit: 512m
    memswap_limit: 512m
    pids_limit: 128
    cpus: 1.0
    environment:
      NITOLD_PLUGIN_CONCURRENCY: "2"
    tmpfs: ["/run/invocation:size=32m,uid=10001,gid=10001,mode=0700"]
    volumes:
      - plugin-ipc:/run/nitold-plugin
```

---

## 7. M0–M4 垂直切片实施路线图

| 里程碑 | 核心交付 | 验收门槛 |
|---|---|---|
| **M0：地基与验证** | Go 骨架、`schema.postgres.sql` 转 `goose` 迁移 + `sqlc`、可复现 `tests/sql/verify_baseline.sql`、单 Redis Compose、登录/Session/CSRF、三层角色 + Library/Label ACL + `untag` 逻辑、`cshum/vipsgen` 固定镜像编译验证 | `docker compose up` 一键起服；SQL 验证脚本与 Go 权限单测全绿；`vipsgen` 显式 loader 安全裁剪实测通过 |
| **M1：端到端可用 Web MVP** | 纯 Go **ZIP/CBZ + 文件夹 (`os.Root`)** 扫描与直读；常驻池 `nitold-media-worker`（缩略图/WebP）；React Web（登录、书库缩略图墙、基础搜索含 `untag`/`new`、单/双页阅读器、云端进度同步、用户/组/库/Label Gate 管理界面） | **浏览器端到端跑通看图与权限隔离**：普通用户看不到 Gate/Deny 标签作品，`manager` 可在授权范围编辑标签并自动消除 `untag`，`admin` 全通行；两人进度/`new` 互不干扰 |
| **M2：全格式 + 完整检索/分类 + 迁移** | 补齐 **RAR/CBR（solid `/scratch` 缓存）、7z/CB7、TAR(gz/zst)、PDF（Poppler 窗口渲染）**；长条 Webtoon 切片；完整搜索 DSL + 自动补全 + 静/动态分类 + 收藏/书签/笔记；Redis 共享热数据缓存接入；LANraragi 标签/分类导入工具 | 6 种格式 + `1200×60000` 长条真实渲染通过；LRR `backup.json` 干跑/幂等导入通过；翻页热图无逐页 PG 查询 |
| **M3：JS 外部站点标签刮削插件** | `nitold-plugin-runner` Deno sidecar（2–4 并发 + 批量 job + Dev 热重载）、Go Broker（SSRF + AES-256-GCM 凭据库）、TypeScript SDK（含 `readCoverThumb` + 二进制 `fetch`）、插件管理与 Dry-Run/Apply UI | 针对 `untag` 筛出的一批作品并发跑外部站点 JS 刮削插件并应用补丁；SSRF/超时/OOM/凭据隔离安全测试通过 |
| **M4：生产加固与体验增强** | 10 万归档 / 500 万标签压测与索引调优、备份/恢复与 KEK 轮换演练、Caddy HTTP/3 弱网实测、批量改标签 UI、重复检测 (`source_sha256`)、随机、Web 上传、手动重建缩略图、可选 OIDC | 输出可复现压测与故障恢复报告（PG/Redis 重启、worker OOM、磁盘满有界失败） |

---

## 8. 基线验证记录

可复现 SQL 验证脚本已保存至 [`tests/sql/verify_baseline.sql`](../../tests/sql/verify_baseline.sql)，可通过本地 PostgreSQL 随时执行验证。最新实测结果（PostgreSQL 18.7，临时空库 + 私有 Unix socket，执行后已清理）：

- `docs/architecture/schema.postgres.sql` 完整执行成功。
- `tests/sql/verify_baseline.sql` 全部断言通过：最后有效 `admin` 保护、系统 `:untag` 防删除与自动挂载/打标消除/全删恢复、跨表 canonical/alias 并发唯一性、`1200×60000` 长条入库与发布、revision 更新后 per-user `new` 提醒与进度安全继承，以及非 owner `qi_app` 的 `FORCE RLS` 强隔离。
- 真实容器隔离、Deno 沙箱、`vipsgen` 长条编码与负载压测将在对应 M0–M4 里程碑中以自动化测试验收。
