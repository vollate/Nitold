# Nitold · M2 本地运行

在项目根目录执行。需要 Go 1.24+、Node 24+、`pnpm`、Docker Compose（或 Podman 的 Compose provider）、`just` 和 `pg_isready`。`web/dist/` 在构建时自动生成并内嵌到 Go 服务，运行时不用另起 Node 服务。

```sh
just dev-up          # 仅启动本项目的开发 PG、Redis，需要 54329 和 63799 端口
just migrate
just dev-bootstrap   # 仅首次执行；按终端提示设置 admin 密码
just dev-serve       # 自动构建 web/dist 并启动 http://127.0.0.1:8080 ，仅监听回环地址
```

1. 把 CBZ/ZIP、RAR、7z、TAR（含 gzip/zstd）、PDF 或装有图片的目录放入 `library/`；也可以在 `just dev-serve` 前将 `NITOLD_LIBRARY_ROOT` 设为已有书库的绝对路径。
2. 用 `admin` 登录，打开 **控制台 → 书库与扫描 → 创建书库**。相对路径留空代表整个根目录；多个书库建议使用不同子目录。点击 **触发扫描**，返回首页开始阅读。
3. 控制台可创建用户、邀请和组；在书库下授权。`manager` 还需要“允许管理”才能扫描或编辑。给 `:untag` 加 Gate，可将未标注作品先留给获准的整理员。
4. Ctrl-C 停止 Web 服务，`just dev-down` 关闭本项目开发容器（保留数据卷）。开发默认凭据和非 Secure cookie 不适用于公网部署。

`just dev-serve` 默认同时接受 `127.0.0.1:8080` 和 `localhost:8080`。如需从可信局域网的其他设备访问，请监听外部接口，并列出浏览器实际使用的完整来源（协议、主机、端口，不含路径或通配符）。例如将下方 IP 换成服务器的局域网地址：

```sh
HTTP_ADDR=0.0.0.0:8080 ALLOWED_ORIGINS=http://localhost:8080,http://192.168.1.10:8080 just dev-serve
```

`PUBLIC_BASE_URL` 仍受信任。使用 Docker Compose 时，通过 `NITOLD_ALLOWED_ORIGINS` 传入附加来源列表。

默认原图、下载直读，派生图由纯 Go 渲染。要隔离渲染，在另一个终端执行：

```sh
mkdir -p -m 700 scratch/ipc
go run ./cmd/nitold-media-worker supervise --socket "$PWD/scratch/ipc/media.sock"
```

然后用 `MEDIA_ENDPOINT="unix://$PWD/scratch/ipc/media.sock" just dev-serve` 启动应用。派生缓存在 `cache/`；库文件只读。

## 在容器中运行 agy

先在 Linux 宿主机登录一次 `agy`，再在仓库根目录运行 `just agy`（等同于 `./scripts/agy`）。首次启动会构建含 Go、Node 和 pnpm 的开发镜像；修改镜像后用 `just agy --rebuild` 重建。用 `just agy models` 可检查容器能否复用登录。

- 当前目录读写挂载为 `/workspace`，其中的改动（包括 `.git`）会直接写回宿主。agy 使用 `--dangerously-skip-permissions`，不逐条确认命令。不要在不受信任的项目中使用。
- 只读挂载 `~/.gemini/antigravity-cli/antigravity-oauth-token` 和 `${XDG_CONFIG_HOME:-~/.config}/antigravity/credential-user-scope`。宿主 token 变化时，下次启动会重新导入；容器内的续期、配置和会话保存在 `${XDG_STATE_HOME:-~/.local/state}/quic-image/agy-home`，不回写宿主 agy 配置。该目录含凭据，请勿共享。
- 不挂载整个宿主 HOME、SSH 密钥或 Docker socket，不使用 `--privileged`。容器仍能联网并读取映射的登录凭据。Docker / Podman 须在本机运行；开发数据库等服务仍由宿主启动。

容器的 `EDITOR` 和 `VISUAL` 均为 `nvim`。在宿主运行 `just agy --nvim 文件名` 可直接用它编辑仓库文件。启动时只读挂载当前 Neovim 配置、已安装的 lazy 插件和 `site` 数据；备份和撤销历史留在容器专用 HOME。Nix 宿主使用本机的 Neovim 及其运行依赖，不挂载整个 `/nix/store`；其他宿主使用镜像自带的 Neovim。

### agy 调用 Pi 子代理

镜像内可直接运行 `pi -p '任务'`，也可以用 ACP 客户端 `acpx pi exec '任务'` 调用同一个 Pi。`pi-acp` 适配器已随镜像安装，不需要运行时通过 `npx` 下载。从宿主检查可用 `just agy --pi --list-models` 和 `just agy --acpx --version`。

启动时从 `${PI_CODING_AGENT_DIR:-$HOME/.pi/agent}` 只读挂载已有的 Pi 设置、模型配置、指令、扩展和包。`auth.json` 与模型缓存也以只读方式导入；Pi 在容器专用 HOME 中更新自己的副本，不回写宿主。**因此容器内的 agent 可以使用该 Pi 账号的凭据。** 若要隔离账号，可将 `PI_CODING_AGENT_DIR` 指向专用配置目录，并使用独立的 `XDG_STATE_HOME`，避免复用已导入的凭据。宿主 Pi 的会话、信任记录和 `~/.acpx` 自定义别名不会共享；依赖宿主绝对路径或桌面的扩展也不会因此获得宿主访问权限。

## JS 插件（默认关闭）

本地安装 Deno 2 后运行 `PLUGINS_ENABLED=true NITOLD_PLUGINS_DEV_DIR=sdk/plugin/examples just dev-serve`。管理员可通过 `/api/v1/admin/plugins` 安装离线 `title-tagger` 示例；启用配置时只授予所需权限。生产环境不要挂载开发目录；使用 `NITOLD_PLUGINS_ENABLED=true docker compose --profile plugins up` 启动无网络的隔离 runner，并为应用配置独立持久的 `VAULT_KEK_FILE`。

## 原生 HTTPS

将 `TLS_CERT_FILE` 指向 PEM 证书链、`TLS_KEY_FILE` 指向匹配的私钥，并设置 `COOKIE_SECURE=true`。例如：

```sh
TLS_CERT_FILE=/certs/fullchain.pem TLS_KEY_FILE=/certs/privkey.pem COOKIE_SECURE=true \
PUBLIC_BASE_URL=https://localhost:8080 ALLOWED_ORIGINS=https://localhost:8080 just dev-serve
```

Compose 可只读挂载整个证书目录，再设置 `NITOLD_TLS_CERT_FILE`、`NITOLD_TLS_KEY_FILE` 为容器内路径，`NITOLD_PUBLIC_BASE_URL` 为实际 HTTPS 地址。仅授予服务用户必要的读取权限，不要上传私钥到控制台。启动时证书无效会报错退出；续期后，新握手每隔至少 5 秒检查文件变化，也可在 **控制台 → 系统与 TLS** 手动重载。重载失败会继续使用上一份有效证书。两项均不设置时保留 HTTP，可由反向代理终止 TLS。

## M2 运行说明

- 控制台扫描走持久化任务，可取消，进度通过 SSE 回放；同步 `/scan` 保留。`NITOLD_JOB_WORKERS` 默认 2。扫描和读取 solid 归档共用 `NITOLD_SCRATCH_DIR`，目录须由运行用户独占。
- 当前 PDF 源适配器在**应用进程所在环境**查找 `pdfinfo` 和 `pdftoppm`（`NITOLD_POPPLER_BIN_DIR` 或 `PATH`）；缺工具时扫描报告单项失败。仅在媒体容器内安装 Poppler 并不能让独立的 App 容器扫描 PDF。
- 可信运维 CLI（使用与服务相同的数据库、书库、Redis 和部署 ID）：

  ```sh
  nitold import-labels --library <uuid> --backup backup.json --login admin
  nitold import-labels --library <uuid> --backup backup.json --login admin --apply --import-categories
  ```

  默认仅预览；应用时只添加标签，显式指定才导入分类（默认禁用）。不导入阅读进度。Redis 只保存共享元数据和通知，个人数据始终经 PG/RLS 读取。

## 复验

```sh
(cd web && pnpm install && pnpm run build)
go mod tidy && go vet ./... && go build ./...
NITOLD_AUTHZ_TEST_PG=1 tests/integration/verify-docker.sh
```

验收脚本需宿主 PostgreSQL 工具、已缓存的 `docker.io/library/{postgres,redis}:latest`、空闲测试端口（54349、63809，可用 `NITOLD_PG_PORT`、`NITOLD_REDIS_PORT` 覆盖）。脚本创建独立数据库和临时 worker，以 `-race` 跑全套 Go 测试，最后按容器 ID 清理。在已有 `web/node_modules/playwright-core` 和 Chrome 时，还用真实浏览器验证登录、新标签页 CSRF 恢复、翻页及重新加载后的进度。可用 `NITOLD_TEST_BROWSER=1` 强制此项，或用 `CHROME_BIN` 指定 Chromium。
