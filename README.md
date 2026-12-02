# Quic-Image · M2 本地运行

在项目根目录执行。需要 Go 1.24+、Node 24+、`pnpm`、Docker Compose（或 Podman 的 Compose provider）、`just` 和 `pg_isready`。`web/dist/` 在构建时自动生成并内嵌到 Go 服务，运行时不用另起 Node 服务。

```sh
just dev-up          # 仅启动本项目的开发 PG、Redis，需要 54329 和 63799 端口
just migrate
just dev-bootstrap   # 仅首次执行；按终端提示设置 admin 密码
just dev-serve       # 自动构建 web/dist 并启动 http://127.0.0.1:8080 ，仅监听回环地址
```

1. 把 CBZ/ZIP、RAR、7z、TAR（含 gzip/zstd）、PDF 或装有图片的目录放入 `library/`；也可以在 `just dev-serve` 前将 `QI_LIBRARY_ROOT` 设为已有书库的绝对路径。
2. 用 `admin` 登录，打开 **控制台 → 书库与扫描 → 创建书库**。相对路径留空代表整个根目录；多个书库建议使用不同子目录。点击 **触发扫描**，返回首页开始阅读。
3. 控制台可创建用户、邀请和组；在书库下授权。`manager` 还需要“允许管理”才能扫描或编辑。给 `:untag` 加 Gate，可将未标注作品先留给获准的整理员。
4. Ctrl-C 停止 Web 服务，`just dev-down` 关闭本项目开发容器（保留数据卷）。开发默认凭据和非 Secure cookie 不适用于公网部署。

默认原图、下载直读，派生图由纯 Go 渲染。要隔离渲染，在另一个终端执行：

```sh
mkdir -p -m 700 scratch/ipc
go run ./cmd/qi-media-worker supervise --socket "$PWD/scratch/ipc/media.sock"
```

然后用 `MEDIA_ENDPOINT="unix://$PWD/scratch/ipc/media.sock" just dev-serve` 启动应用。派生缓存在 `cache/`；库文件只读。

## M2 运行说明

- 控制台扫描走持久化任务，可取消，进度通过 SSE 回放；同步 `/scan` 保留。`QI_JOB_WORKERS` 默认 2。扫描和读取 solid 归档共用 `QI_SCRATCH_DIR`，目录须由运行用户独占。
- 当前 PDF 源适配器在**应用进程所在环境**查找 `pdfinfo` 和 `pdftoppm`（`QI_POPPLER_BIN_DIR` 或 `PATH`）；缺工具时扫描报告单项失败。仅在媒体容器内安装 Poppler 并不能让独立的 App 容器扫描 PDF。
- 可信运维 CLI（使用与服务相同的数据库、书库、Redis 和部署 ID）：

  ```sh
  quic-image import-labels --library <uuid> --backup backup.json --login admin
  quic-image import-labels --library <uuid> --backup backup.json --login admin --apply --import-categories
  ```

  默认仅预览；应用时只添加标签，显式指定才导入分类（默认禁用）。不导入阅读进度。Redis 只保存共享元数据和通知，个人数据始终经 PG/RLS 读取。

## 复验

```sh
(cd web && pnpm install && pnpm run build)
go mod tidy && go vet ./... && go build ./...
QI_AUTHZ_TEST_PG=1 tests/integration/verify-docker.sh
```

验收脚本需宿主 PostgreSQL 工具、已缓存的 `docker.io/library/{postgres,redis}:latest`、空闲测试端口（54349、63809，可用 `QI_PG_PORT`、`QI_REDIS_PORT` 覆盖）。脚本创建独立数据库和临时 worker，以 `-race` 跑全套 Go 测试，最后按容器 ID 清理。在已有 `web/node_modules/playwright-core` 和 Chrome 时，还用真实浏览器验证登录、新标签页 CSRF 恢复、翻页及重新加载后的进度。可用 `QI_TEST_BROWSER=1` 强制此项，或用 `CHROME_BIN` 指定 Chromium。
