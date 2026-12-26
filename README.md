# Nitold

Nitold 是一款面向单机和 NAS 的自托管多用户漫画与图集书库。前端界面内嵌在单个 Go 二进制中，原始书库默认以只读方式挂载，封面、派生图与临时解压文件独立存储。移入回收站不改动原文件。

## 功能特性

- **多格式支持**：图片目录（JPEG、PNG、GIF、WebP）、压缩包（ZIP/CBZ、RAR/CBR、7z/CB7、TAR/CBT 及 `.tar.gz`/`.tgz`/`.tar.zst`/`.tzst`）与 PDF（需 Poppler）。
- **浏览与阅读**：支持单页、双页与竖向条漫模式；提供标签检索、分类整理、批量操作，以及跨设备同步的阅读进度、收藏、书签和笔记（也支持切换为本地进度）。
- **自动维护**：支持后台扫描、文件系统变更监听、封面与缩略图缓存管理及缺失作品清理。
- **多用户与权限控制**：支持账号、邀请注册与用户组，可按书库和标签（Gate）控制访问与管理权限；界面提供中文、英文、日文及明暗主题。
- **隔离与扩展**：派生图渲染可交由无网络的 `nitold-media-worker` 执行，JS 插件默认开启，Compose 使用独立的无网络 Deno 运行器扩展元数据与自动化能力。

## 服务组件

| 组件 | 作用 |
| --- | --- |
| `nitold` | 主服务，提供内嵌 Web UI、API、扫描与后台任务 |
| `PostgreSQL 16/17` | 存储书库目录、权限策略与个人数据 |
| `Redis 7.4` | 共享缓存、限流与实时通知 |
| `nitold-media-worker` | 可选（Docker Compose 默认启用），独立无网络容器渲染派生图 |
| `nitold-plugin-runner` | Docker Compose 默认启动，在独立无网络容器中执行 JS 插件 |

---

## 方式一：Docker Compose 部署（推荐）

前置要求：已安装 Docker 及 Docker Compose 插件。以下操作均在包含 `docker-compose.yml` 的项目根目录执行。

### 1. 准备书库与密钥文件

创建默认书库目录和密钥目录：

```sh
mkdir -p library
mkdir -p -m 0700 secrets
```

在 `./secrets/` 下准备 6 个凭据文件（请勿提交到版本库；若密码包含 URL 保留字符，写入连接串时需做百分号编码）：

| 文件 | 说明 | 读取用户 |
| --- | --- | --- |
| `pg_bootstrap_password` | PostgreSQL 初始化 `postgres` 账号的密码 | `postgres` 容器用户 |
| `pg_app_url` | 运行连接串，如 `postgres://qi_app:<应用密码>@postgres:5432/nitold?sslmode=disable` | `10001:10001` |
| `redis_app_url` | Redis 连接串，如 `redis://nitold:<Redis密码>@redis:6379/0` | `10001:10001` |
| `redis_users_acl` | Redis ACL 文件（见下方模板） | `redis` |
| `vault_kek` | 插件凭据加密密钥，建议 `openssl rand 32 > secrets/vault_kek`（需持久备份） | `10001:10001` |
| `rate_limit_key` | 限流密钥，建议 `openssl rand -hex 32 > secrets/rate_limit_key` | `10001:10001` |

`secrets/redis_users_acl` 示例（将 `REPLACE_WITH_REDIS_PASSWORD` 替换为与 `redis_app_url` 一致的随机密码；若修改了 `DEPLOYMENT_ID`，同步替换两处 UUID）：

```text
user default off
user nitold on >REPLACE_WITH_REDIS_PASSWORD ~nitold:v3:00000000-0000-4000-8000-000000000001:* &nitold:v3:00000000-0000-4000-8000-000000000001:pub:* +hello +ping +client|setinfo +get +getrange +set +del +eval +evalsha +time +hmget +hset +pexpire +publish +subscribe +unsubscribe
```

收紧应用密钥文件权限（其余两个文件同样按各自容器运行用户授予只读权限）：

```sh
sudo chown 10001:10001 secrets/pg_app_url secrets/redis_app_url secrets/vault_kek secrets/rate_limit_key
sudo chmod 0400 secrets/pg_app_url secrets/redis_app_url secrets/vault_kek secrets/rate_limit_key
```

### 2. 配置 `.env`

在项目根目录创建 `.env`，按实际环境修改访问地址与书库路径（书库需允许 UID `10001` 读取）：

```dotenv
NITOLD_PUBLIC_BASE_URL=https://comics.example.com
NITOLD_LIBRARY_ROOT=./library
# 可选：允许的附加访问来源（逗号分隔，含协议与端口）
# NITOLD_ALLOWED_ORIGINS=https://comics-lan.example.com
```

### 3. 初始化数据库与管理员

构建镜像并启动 PostgreSQL：

```sh
docker compose build app nitold-media-worker nitold-plugin-runner
docker compose up -d --wait postgres
```

**回收站与永久删除**：作品移入回收站后隐藏，恢复时若源文件已不存在则进入缺失列表。手动清空和自动永久删除都会删除源文件或整个图集目录。需要此功能时，仅将 `app.volumes` 的 `/library:ro` 改为 `/library:rw`，并确保 UID `10001` 有写权限。只读或删除失败时保留回收站记录；不需要自动删除可设置 `NITOLD_RECYCLE_BIN_RETENTION=0`。

在宿主机单独准备迁移凭据文件 `/etc/nitold/migrator_url`（内容为 `postgres://postgres:<引导密码>@postgres:5432/nitold?sslmode=disable`，授予 UID `10001` 只读权限），仅在迁移时临时挂载：

```sh
docker compose run --rm --no-deps \
  -v /etc/nitold/migrator_url:/run/secrets/migrator_url:ro \
  -e MIGRATOR_DATABASE_URL_FILE=/run/secrets/migrator_url \
  app migrate
```

基线迁移会创建 `migrator` 和非特权运行角色 `qi_app`（默认禁用登录）。进入 `psql` 为 `qi_app` 启用登录并设置与 `secrets/pg_app_url` 一致的密码：

```sh
docker compose exec postgres psql -U postgres -d nitold
```

```sql
ALTER ROLE qi_app LOGIN;
\password qi_app
\q
```

> 运行服务始终使用非特权账号 `qi_app`，请勿将 `postgres` 或 `migrator` 凭据配置给 `serve`。

创建首位管理员账号（按终端提示交互输入密码）：

```sh
docker compose run --rm --no-deps app admin bootstrap --login admin --name Admin
```

### 4. 启动服务

```sh
docker compose up -d
```

服务默认仅监听 `127.0.0.1:8080`，配合反向代理对外提供 HTTPS 即可使用（配置要点见下文）。

JS 插件默认开启，`nitold-plugin-runner` 随上述命令启动。若要禁止插件执行，在 `.env` 中设置 `NITOLD_PLUGINS_ENABLED=false` 后重新运行 `docker compose up -d`。该设置不会停止运行器容器。

---

## 方式二：源码构建与二进制部署

环境要求：Linux、Go 1.24+、Node.js 24、pnpm（镜像使用 `12.9.0`）、PostgreSQL 16/17、Redis 7.4。如需解析 PDF，还需安装 Poppler（`pdfinfo`、`pdftoppm`）。

### 1. 编译前端与二进制

从仓库根目录构建前端资源（自动内嵌进 Go 二进制）并编译程序：

```sh
(cd web && pnpm install --frozen-lockfile && pnpm run build)
CGO_ENABLED=0 go build -mod=readonly -trimpath -o nitold ./cmd/nitold

# 可选：单独编译隔离渲染进程
CGO_ENABLED=0 go build -mod=readonly -trimpath -o nitold-media-worker ./cmd/nitold-media-worker
```

### 2. 准备目录与环境变量

准备好空数据库 `nitold`（确保可创建 `pgcrypto`、`pg_trgm` 扩展）以及带 ACL 账号的 Redis 实例。使用专用非 root 用户运行服务，并为其准备目录：

- 书库目录（如 `/srv/comics`）：默认只读；永久删除源文件需运行用户有写权限
- 缓存与暂存目录（如 `/var/lib/nitold/cache`、`/var/lib/nitold/scratch`）：真实目录（非符号链接），属主为运行用户，权限 `0700`

将数据库、Redis 及密钥文件存放于 `/etc/nitold/`（仅运行用户可读），导出运行环境变量：

```sh
export DATABASE_URL_FILE=/etc/nitold/pg_app_url
export REDIS_URL_FILE=/etc/nitold/redis_app_url
export RATE_LIMIT_KEY_FILE=/etc/nitold/rate_limit_key
export VAULT_KEK_FILE=/etc/nitold/vault_kek

export NITOLD_LIBRARY_ROOT=/srv/comics
export NITOLD_CACHE_DIR=/var/lib/nitold/cache
export NITOLD_SCRATCH_DIR=/var/lib/nitold/scratch

export HTTP_ADDR=127.0.0.1:8080
export PUBLIC_BASE_URL=https://comics.example.com
export COOKIE_SECURE=true
```

### 3. 迁移、初始化并启动

使用高权限连接串执行迁移，随后在 `psql` 中按方式一的步骤执行 `ALTER ROLE qi_app LOGIN;` 和 `\password qi_app`，再创建管理员：

```sh
MIGRATOR_DATABASE_URL_FILE=/etc/nitold/migrator_url ./nitold migrate
# 在 psql 完成 qi_app 密码设置后：
./nitold admin bootstrap --login admin --name Admin
```

直接启动主服务（默认在主进程内渲染派生图）：

```sh
./nitold serve
```

JS 插件默认开启，无需设置环境变量。未配置 `PLUGIN_ENDPOINT` 时，执行插件会调用本地 `deno`（通过 Flake 运行 `just dev-serve` 时已提供）。缺少 Deno 或配置的运行器未启动时，主服务仍可启动，插件配置接口返回 `runtime.available=false`。如需关闭插件执行，设置 `PLUGINS_ENABLED=false`。

如需启用独立的 `nitold-media-worker`，先用同一用户创建 `0700` 权限的 `/run/nitold-media` 并启动 worker，再为 `nitold serve` 设置 `MEDIA_ENDPOINT`：

```sh
./nitold-media-worker supervise --socket /run/nitold-media/media.sock --pool-size 2 --max-jobs 500
# 在主服务环境中添加：
export MEDIA_ENDPOINT=unix:///run/nitold-media/media.sock
```

---

## HTTPS、PDF 与配置参考

### HTTPS 接入

- **反向代理终止 TLS（推荐）**：保持 `TLS_CERT_FILE`、`TLS_KEY_FILE` 为空，由 Nginx / Caddy 等反向代理将外部 HTTPS 流量转发至 `http://127.0.0.1:8080`。确保透传安全 Cookie 并关闭代理对扫描进度 SSE 响应的缓冲。
- **原生 HTTPS**：同时设置 `TLS_CERT_FILE`（PEM 证书链）与 `TLS_KEY_FILE`（匹配私钥），保持 `COOKIE_SECURE=true`。证书续期后会自动热重载，也可在 **设置 → 系统与 TLS** 手动重载。
  - Docker Compose 下可在 `app.volumes` 中挂载 `./certs:/certs:ro`（UID `10001` 可读），在 `.env` 中设置 `NITOLD_TLS_CERT_FILE=/certs/fullchain.pem`、`NITOLD_TLS_KEY_FILE=/certs/privkey.pem`，并按需调整 `ports` 映射。

### PDF 支持

PDF 扫描与渲染会在**主服务进程（`nitold`）所在环境**调用 `/bin/sh`、`pdfinfo` 与 `pdftoppm`（指定 `NITOLD_POPPLER_BIN_DIR` 时只查该目录，未指定时查 `PATH`）。

默认 app 镜像已包含 Shell 与 `poppler-utils`；旧部署请重建并重启 app。以二进制或 `just dev-serve` 运行时，请在主服务所在环境安装 `poppler-utils`，或将 `NITOLD_POPPLER_BIN_DIR` 指向包含两个可执行文件的目录。仅在媒体 worker 中安装不会生效。

### 扫描失败详情

同步扫描和后台扫描使用相同的逐项失败报告：`failed` 是总数，`errors` 是最多 100 条、编码后合计不超过 14 KiB 的样本，`errors_omitted` 是未展示数。后台详情、列表与完成事件仅向仍可读取并管理该书库的用户返回样本。两个设置页面均可展开查看。

ZIP 支持 Store、Deflate 和 Zstandard（方法 93，最大窗口 32 MiB）。快扫按中央目录索引，不验证每一页是否能解码；原图和派生图按同一个规范化成员键重开。支持可信的 Unicode Path 扩展、可逆的 Shift-JIS/GBK 名称；歧义或未知编码可显示为字节转义。冲突的页面键会报错，不会相互覆盖。

### 大图支持

源图片单页最多 256 MiB，可流式读取原图。超过 64 MiB 的页面不生成缩略图、切片等派生图；阅读器自动请求原图。像素、归档总展开量、scratch 配额和 worker IPC 限制不变。

升级后执行迁移并重新扫描书库，以重新探测已有文件的容器格式。快扫指纹只覆盖大小和前缀，文件 mtime 改变后会发布新修订，避免复用旧派生图。Linux 上 7z 解码由 app 启动限内存的子进程（需要 `/proc`，每次只运行一个），不需要安装 `7z` 命令。

### 常用环境变量

下表为 `nitold` 进程内环境变量（Compose 中的对应映射名见 `docker-compose.yml`）。所有变量均支持 `变量名_FILE` 从文件读取，同一项不可同时指定直接值与文件变体。

| 变量名 | 默认值 | 说明 |
| --- | --- | --- |
| `DATABASE_URL` | 无（必填） | 运行时 PostgreSQL 连接串 |
| `MIGRATOR_DATABASE_URL` | 同 `DATABASE_URL` | 仅用于 `migrate` 子命令的高权限连接串 |
| `REDIS_URL` | `redis://localhost:6379/0` | Redis 连接串 |
| `DEPLOYMENT_ID` | `00000000-0000-4000-8000-000000000001` | 部署命名空间 UUID，服务与运维 CLI 需保持一致 |
| `HTTP_ADDR` | `:8080` | HTTP/HTTPS 监听地址 |
| `PUBLIC_BASE_URL` | 空 | 对外访问根地址（与 `ALLOWED_ORIGINS` 至少配置一项） |
| `ALLOWED_ORIGINS` | 空 | 附加可信来源列表，逗号分隔，需精确到协议、主机与端口 |
| `COOKIE_SECURE` | `true` | 仅通过 HTTPS 发送认证 Cookie |
| `TLS_CERT_FILE` / `TLS_KEY_FILE` | 空 | 原生 HTTPS 证书链与私钥路径，须成对配置 |
| `NITOLD_LIBRARY_ROOT` | 空 | 书库根目录；未配置时永久删除仅清理数据库记录 |
| `NITOLD_RECYCLE_BIN_RETENTION` | `720h`（30 天） | 回收站保留期，支持 `30d`、`7d` 等；启动时及每小时自动永久删除过期作品，`0` 关闭自动永久删除 |
| `NITOLD_CACHE_DIR` | 系统临时目录 | 派生图缓存目录（默认配额 `20 GiB`，可用 `NITOLD_CACHE_QUOTA_BYTES` 调整） |
| `NITOLD_SCRATCH_DIR` | 系统临时目录 | 临时解压与渲染目录（默认配额 `8 GiB`，可用 `NITOLD_SCRATCH_QUOTA_BYTES` 调整） |
| `NITOLD_WATCH_ENABLED` | `true` | 是否启用书库文件系统变更自动监听 |
| `NITOLD_LOG_RETENTION` | `720h`（30 天） | 已结束任务的事件和插件运行日志保留期，支持 `168h`、`7d` 等；`0` 关闭自动清理。任务和插件运行记录不删除 |
| `NITOLD_POPPLER_BIN_DIR` | 空 | 自定义 `pdfinfo` / `pdftoppm` 所在目录 |
| `MEDIA_ENDPOINT` | 空 | 独立媒体 worker Unix Socket 地址，如 `unix:///run/nitold-media/media.sock` |
| `PLUGINS_ENABLED` | `true` | 设为 `false` 禁止执行 JS 插件 |
| `PLUGIN_ENDPOINT` | 空 | 独立插件运行器 Unix Socket 地址，留空使用本地 Deno |
| `NITOLD_DENO_BIN` | `deno` | 本地 Deno 可执行文件名或路径 |

插件出站请求由主服务（Compose 的 `app`）发起，仅允许 HTTPS 目标。优先使用 `HTTPS_PROXY`，未设置时使用 `ALL_PROXY`（例如 `socks5h://proxy:1080`）。`NO_PROXY` 指定的目标始终直连。这些变量也支持小写形式。代理负责解析目标域名，请仅使用可信代理。

---

## 首次使用与日常运维

### 首次入库

1. 将漫画压缩包、图片目录或 PDF 放入书库根目录。
2. 用管理员账号登录 Web 界面，进入 **设置 → 书库与扫描 → 创建书库**。
3. 填写相对路径（留空代表整个根目录，多书库建议使用不同子目录），保存后点击 **启动后台扫描**，扫描完成即可返回首页阅读。
4. 可在 **设置** 中创建用户、邀请与用户组并分配书库权限；`manager` 角色需同时勾选“允许管理”才能执行扫描和编辑。

### 全局插件配置与升级

管理员在 **设置 → 插件管理** 展开插件即可配置。每个已安装的插件版本只使用一份全局配置，名称取自插件。使用 NeoEHentai 时，先保存并测试 **EHentai Login** 的凭据，再按需在 NeoEHentai 中勾选使用该登录并保存。已有凭据不会回显。更换凭据会影响所有绑定该登录的插件。

从旧版本升级时，先停止旧服务和任务执行进程，备份数据库及凭据密钥，再执行迁移（含 `00018_global_plugin_configs.sql`），最后启动新版服务。迁移保留已有全局配置，停用旧书库配置并保留其凭据与运行历史。旧书库配置的排队批次会取消，执行中的批次会收到取消请求。回滚迁移不会自动重新启用这些配置或重放任务。

如果此前只使用书库配置，请确认适合所有书库后再手动配置全局插件与登录。迁移不会自动扩大旧凭据或自动任务的适用范围。配置接口不再接受非空的 `library_id`，旧客户端传入的 `name` 会被忽略。

### 运行插件与查看批量日志

在书库勾选作品后，选择 **插件 → 批量运行**。网页上的单本和批量运行都会直接应用修改。需要预览时，请在 `POST /api/v1/plugins/runs` 或 `POST /api/v1/plugins/batch` 请求中传入 `dry_run: true`。旧书库配置生成的预览仍可查看或拒绝，不能再应用。

提交批量任务后可前往后台任务跟踪进度，也可稍后从 **设置 → 后台任务 → 按作品查看运行记录** 重开。展开作品可查看结果、预览或已应用的差异、错误码和日志。`有变更` 统计产生实际差异的预览或应用，不代表搜索命中数；正常未找到匹配和元数据已是最新都属于 `无变更`，不是失败。批量任务中一项失败不会停止其余作品的处理，但整批不会显示为成功。

批量运行时可设置 **作品间隔（秒）**，预览与直接应用均生效。首次默认 `8` 秒。任务成功入队后，当前浏览器按账号和插件记住间隔，下次自动预填。设为 `0` 表示每批最多两本并发；设置 `0.1–600` 秒后按提交顺序逐本执行，第一本立即开始，每本结束（包括失败）后等待指定时间再开始下一本。间隔只影响当前批次，不限制单本插件内部的请求频率。API `POST /api/v1/plugins/batch` 对应字段为 `delay_ms`（整数毫秒，范围 `0–600000`，省略时为 `8000`）。

日志在每项运行结束后保存，不随 SSE 逐行输出。管理员可查看日志；管理者只能查看自己发起且仍有管理权限的作品日志。日志受 `NITOLD_LOG_RETENTION` 限制（默认 30 天）；进程意外退出可能丢失尚未保存的日志。升级时按部署方式先执行数据库迁移（包含 `00014_plugin_run_history.sql`），再更新主服务和插件运行器。

### 新作品自动运行

在 **设置 → 插件管理** 展开目标插件，勾选 **导入新图库时自动运行** 并保存。自动任务会在运行账号有权管理的所有书库中直接应用修改。默认使用保存人的身份。已指定的运行账号需保持活跃，并拥有相应作品的可见和管理权限。

同步扫描、后台扫描和文件监听都只对首次创建的作品触发 `archive.imported`；重新扫描、修订、移回缺失作品不会补跑。监听器启动时也会检查现存归档和图片目录。原生部署需设置 `NITOLD_LIBRARY_ROOT`，`NITOLD_WATCH_ENABLED=false` 时需主动扫描。此前已入库但未处理的作品请手动批量运行。

带 HTTP 能力的自动任务按插件串行，每本结束后间隔 8 秒，跨批次、书库和监听事件也生效；本地插件不加延时。在 **设置 → 后台任务** 按书库查看批量任务，展开作品查看日志。没有任务时检查主服务的 `archive.imported` 日志、插件启用状态、运行账号和 `PLUGINS_ENABLED`；`login_unavailable` 表示需要修复或解除登录绑定。

### 更新 NeoEHentai 与处理旧上传者标签

服务启动时会自动安装和更新同版本的内置插件，保留配置、登录绑定和自定义授权。不变的包不会重写。本地修改或未识别的手动安装包不会自动覆盖；只有想用内置版替换它们时，才需要先备份修改，再选择 **设置 → 插件管理 → NeoEHentai → 高级设置 → 重新同步**。

若保存的授权与插件声明不同，普通保存会保留原授权；仅在确认信任全部声明权限后，才勾选替换授权并保存。如使用自定义授权，请确认允许 `POST e-hentai.org`（gdata 已迁移到该域名，且不发送登录 Cookie）。绑定登录后，搜索所选站点（E-Hentai 或 ExHentai）会使用该登录，需两份配置都授权对应域名的 `GET`。搜索默认按 LANraragi 的方式取第一条画廊结果，批量自动应用前建议先通过 API 预览或开启 `strictMatch`。封面查找默认关闭，启用后按 LANraragi 的方式查询原始封面文件的 SHA-1（需 `coverSha1` 授权），不发送原图。仅显式开启 `allowCoverUpload` 才会在哈希未命中时上传缩略图。详见 [NeoEHentai 配置说明](internal/plugins/builtin/neo-ehentai/README.md)。

NeoEHentai 和 LANraragi 导入器仅在新读取的 `uploader` 值可完整、严格地从 Latin-1 还原为 UTF-8 中日韩姓名（可含中日韩标点、全角及半角字符和可打印 ASCII）时尝试纠正乱码。不会改写已有标签。若已入库，请先备份，对照原始 `backup.json`、插件预览或来源页面核实姓名，再在作品编辑中添加正确标签并移除错误关联。重新运行插件或导入只会添加标签，不会删除旧关联；不要从搜索框的归一化文本猜测丢失的字节。

### 常用运维操作

```sh
# 查看主服务日志（Docker Compose）
docker compose logs -f app

# 重置已有管理员密码并使旧会话失效
docker compose run --rm --no-deps app admin recover --login admin
# 二进制部署（使用与 serve 相同的环境变量）
./nitold admin recover --login admin
```

- **版本升级**：先备份 PostgreSQL 数据库与 `vault_kek` 等密钥文件，拉取/构建新版本后重新执行 `migrate`，再重启服务。
- **健康检查**：存活探针 `GET /healthz`，就绪探针 `GET /readyz`。
