# JavaScript Plugin Specification (v2) — 外部站点标签刮削插件

状态：**已按审查意见收敛的实现合同**（M3 落地，M0 建立 4 张基础 DDL 表）。

核心定位：
- **唯一插件语言**：JavaScript（TypeScript 编写后打包为单文件 ESM `index.js`）；不支持 LANraragi Perl 插件，也不预置未要求的 ComicInfo/文件名提取。
- **主要场景**：抓取外部漫画/图库站点的元数据与标签（支持 HTML 解析、JSON API、加密 Cookie/API Key 鉴权、以及上传封面缩略图进行以图搜图），与系统 **`untag`** 标签联动实现新书一键批量刮削。
- **权限对齐**：`admin` 安装与管理全局插件配置；`manager` 可在自己拥有管理权的 Library 内对可见作品运行/应用插件（增删标签后若新增真实标签，PostgreSQL 自动移除 `untag`）。

---

## 1. 运行时与隔离架构（Deno Sidecar）

插件运行在标准 Docker Compose 默认启动的容器 **`nitold-plugin-runner`** 中，不进入 Go Web 进程，无需嵌套 OCI daemon 或 Docker socket：

```text
Go App / Coordinator / Broker
   │  Unix Socket (plugin.sock)
   ▼
nitold-plugin-runner (network_mode: none, read_only, cap_drop: ALL, 512 MiB, 128 PID)
   └── Trusted Launcher (默认并发 2–4 个独立 Deno 子进程)
          ├── Fresh Deno Subprocess #1 (--no-remote --no-npm --cached-only, 零 --allow-*)
          └── Fresh Deno Subprocess #2 ...
                 └── 4-byte Length-Prefixed JSON-RPC over stdio ──▶ Go Broker
```

- **并发与批量能力**：
  - 单个 `nitold-plugin-runner`（512 MiB）默认支持 **2–4 个并发**，配合 Go Coordinator 的 **批量任务（1 个 Batch `job` 调度一批作品，如按 `untag` 筛出的新书列表）**，不再每本单独建一条 job 或全站单线程排队。
  - 每次调用均为独立零权限 Deno 子进程（不传任何 `--allow-*` 标志、`--v8-flags=--max-old-space-size=128`），结束后杀进程组并清理临时目录，不跨插件/跨任务共享全局状态。
- **本地开发热重载模式（Dev Mode）**：
  - 当管理员显式设置 `NITOLD_PLUGINS_DEV_DIR`（仅限本地/开发部署）时，允许直接从挂载目录加载未打包的 `plugin.json` + `index.js` 调试并即时生效，无需每次改代码递增 SemVer 重新上传。生产环境默认关闭。

---

## 2. 数据库表（精简 4 张表）

与 [schema.postgres.sql](schema.postgres.sql) 完全一致，复用 `jobs`、`job_events` 与 `audit_events`：

| 表 | 职责 |
|---|---|
| `js_plugins` | 不可变插件版本包（`plugin_key`, `version`, `entry_source`, `manifest`, `package_sha256`） |
| `plugin_configs` | 每个已安装版本至多一份全局配置（`library_id IS NULL`），旧书库配置只留作历史记录。配置字段包括 `enabled`, `config`, `grants`, `hook_events`, `run_as_user_id`, `row_version`/`grant_version`/`credential_version` |
| `plugin_secrets` | AES-256-GCM Envelope 加密存储站点 API Key / Cookie Jar（独立 DEK + 部署 KEK，JS 永远拿不到明文） |
| `plugin_runs` | 逻辑执行与预览/应用记录（`status`, `dry_run`, `apply_status`, `patch_diff`, `idempotency_key`, `apply_idempotency_key`, 版本快照与审计关联） |

---

## 3. Manifest Schema (`plugin.json`)

```json
{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "additionalProperties": false,
  "required": ["manifestVersion", "id", "name", "version", "sdkVersion", "entry", "types", "capabilities", "configSchema", "secretsSchema", "secretBindings", "execution"],
  "properties": {
    "manifestVersion": { "const": 1 },
    "id": { "type": "string", "pattern": "^[a-z0-9]+(\\.[a-z0-9-]+)+$", "maxLength": 200 },
    "name": { "type": "string", "minLength": 1, "maxLength": 200 },
    "version": { "type": "string", "maxLength": 64 },
    "sdkVersion": { "const": "^1.0.0" },
    "entry": { "const": "index.js" },
    "types": { "type": "array", "minItems": 1, "uniqueItems": true, "items": { "enum": ["metadata", "tagger", "hook", "script"] } },
    "description": { "type": "string", "maxLength": 4000 },
    "capabilities": {
      "type": "object",
      "additionalProperties": false,
      "properties": {
        "http": {
          "type": "object",
          "additionalProperties": false,
          "required": ["domains", "methods"],
          "properties": {
            "domains": { "type": "array", "maxItems": 32, "uniqueItems": true, "items": { "type": "string", "maxLength": 253 } },
            "methods": { "type": "array", "uniqueItems": true, "items": { "enum": ["GET", "HEAD", "POST"] } }
          }
        },
        "archive.read": { "type": "array", "uniqueItems": true, "items": { "enum": ["meta", "coverThumb", "imageHash", "coverSha1"] } },
        "metadata.write": { "type": "array", "uniqueItems": true, "items": { "enum": ["title", "description", "sourceUrl", "coverPageNo"] } },
        "labels.write": {
          "type": "object",
          "additionalProperties": false,
          "required": ["add", "remove", "namespaces"],
          "properties": {
            "add": { "type": "boolean" },
            "remove": { "type": "boolean" },
            "namespaces": { "type": "array", "maxItems": 64, "uniqueItems": true, "items": { "type": "string", "maxLength": 128 } }
          }
        }
      }
    },
    "configSchema": { "type": "object" },
    "secretsSchema": { "type": "object" },
    "secretBindings": {
      "type": "array",
      "maxItems": 16,
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["secret", "origin", "pathPrefix", "inject"],
        "properties": {
          "secret": { "type": "string", "minLength": 1, "maxLength": 200 },
          "origin": { "type": "string", "maxLength": 2048 },
          "pathPrefix": { "type": "string", "maxLength": 1024 },
          "inject": {
            "oneOf": [
              { "type": "object", "additionalProperties": false, "required": ["type"], "properties": { "type": { "const": "cookie" } } },
              { "type": "object", "additionalProperties": false, "required": ["type", "name", "prefix"], "properties": { "type": { "const": "header" }, "name": { "enum": ["Authorization", "X-Api-Key"] }, "prefix": { "type": "string", "maxLength": 64 } } }
            ]
          }
        }
      }
    },
    "execution": {
      "type": "object",
      "additionalProperties": false,
      "required": ["timeoutMs", "maxHttpRequests"],
      "properties": {
        "timeoutMs": { "type": "integer", "minimum": 1000, "maximum": 120000 },
        "maxHttpRequests": { "type": "integer", "minimum": 0, "maximum": 30 }
      }
    }
  }
}
```

---

## 4. TypeScript SDK (`@nitold/plugin-sdk`)

```ts
export {};
declare global {
  namespace Nitold {
    type PluginType = "metadata" | "tagger" | "hook" | "script";
    type Format = "zip" | "rar" | "seven_zip" | "tar" | "pdf" | "folder";

    interface Label {
      namespace: string; // "" for un-namespaced label
      value: string;
    }

    interface MetadataPatch {
      title?: string;
      description?: string | null;
      sourceUrl?: string | null;
      coverPageNo?: number | null; // 1-based; null clears custom cover
      addLabels?: Label[];
      removeLabels?: Label[];
    }

    interface InvocationContext<C = Record<string, unknown>> {
      readonly invocationId: string;
      readonly type: PluginType;
      readonly dryRun: boolean;
      /** Archive runs only. A login is linked; the broker still checks both grants. */
      readonly loginLinked?: boolean;
      readonly config: Readonly<C>;
      readonly input: Readonly<Record<string, unknown>>;
    }

    interface ArchiveMeta {
      readonly id: string;
      readonly revisionId: string;
      readonly displayName: string; // basename only, never host path
      readonly format: Format;
      readonly title: string;
      readonly description: string;
      readonly sourceUrl: string | null;
      readonly labels: readonly Label[];
      readonly pageCount: number;
    }

    interface CoverThumb {
      readonly mime: "image/jpeg" | "image/webp";
      readonly width: number;
      readonly height: number;
      readonly bytes: Uint8Array; // <= 256 KiB, safe for reverse image search upload
    }

    interface MultipartPart {
      name: string;
      value: string | Uint8Array;
      filename?: string;
      contentType?: string;
    }

    interface FetchOptions {
      method?: "GET" | "HEAD" | "POST";
      headers?: Record<string, string>;
      body?: string | Uint8Array;
      multipart?: MultipartPart[]; // for reverse image search / form upload
      timeoutMs?: number;
      maxBytes?: number;
      credentials?: "omit" | "plugin-bound";
      signal?: AbortSignal;
    }

    interface HttpResponse {
      readonly status: number;
      readonly ok: boolean;
      readonly url: string;
      readonly headers: Readonly<Record<string, string>>;
      text(): Promise<string>;
      json<T = unknown>(): Promise<T>;
      bytes(): Promise<Uint8Array>;
    }

    interface HtmlNode {
      text(): string;
      attr(name: string): string | null;
      first(selector: string): HtmlNode | undefined;
      select(selector: string): readonly HtmlNode[];
    }

    interface HtmlDocument {
      first(selector: string): HtmlNode | undefined;
      select(selector: string): readonly HtmlNode[];
    }

    interface Logger {
      info(message: string, fields?: Record<string, string | number | boolean | null>): void;
      warn(message: string, fields?: Record<string, string | number | boolean | null>): void;
      error(message: string, fields?: Record<string, string | number | boolean | null>): void;
    }

    interface SDK {
      readonly http: { fetch(url: string, options?: FetchOptions): Promise<HttpResponse> };
      readonly html: { parse(html: string): HtmlDocument };
      readonly archive: {
        getMeta(): Promise<ArchiveMeta>;
        /** SHA-1 of the selected cover file before rendering. Requires coverSha1. */
        readCoverSha1(): Promise<string>;
        readCoverThumb(options?: { maxWidth?: number; maxBytes?: number }): Promise<CoverThumb>;
        readImageHash(pageNo?: number): Promise<{ algorithm: "phash64-v1"; value: string }>;
      };
      readonly log: Logger;
    }

    type MetadataHandler<C = Record<string, unknown>> =
      (ctx: InvocationContext<C>) => MetadataPatch | Promise<MetadataPatch>;
  }
  const nitold: Nitold.SDK;
}
```

---

## 5. Go Broker 安全与资源边界

1. **HTTP SSRF 防护与域名白名单**：
   - 所有出网请求统一由 Go Broker 发出（Deno 容器本身 `network_mode: none`）。
   - 仅允许 `HTTPS:443` + manifest 与 config 双批准的精确域名；DNS 解析后校验全部候选 IP，拒绝私有网段/回环/链路本地/云元数据/IPv4-mapped IPv6，并直接 Dial 已校验 IP 防 DNS Rebinding；手动跟随重定向（≤3 跳），每跳重校验。
   - 单次调用上限：最多 **30 次 HTTP 请求**（含重定向）、并发 2、单响应 ≤ 4 MiB、单请求 body ≤ 1 MiB、默认 wall 超时 30s（上限 120s）。
2. **凭据加密隔离（AES-256-GCM Envelope）**：
   - 每个站点 Cookie / API Key 在 PG 中使用随机 DEK + 部署 KEK 加密存储（AAD 绑定 `secret_id/config_id/secret_name/row_version/key_id`）。
   - JS 仅传 `credentials: "plugin-bound"`，Broker 仅向匹配的 `origin + pathPrefix` 注入 Cookie 或认证 Header，并剥离响应中的 `Set-Cookie`（成功提交时由 Broker 原子 CAS 重加密回写 Cookie Jar）。
3. **补丁提交与 `untag` 联动**：
   - 默认支持 **Dry-Run 预览**（落库 `plugin_runs.apply_status='preview'`，不改作品）或批量自动应用（由 `manager`/`admin` 显式触发）。
   - Apply 时重新校验操作者当前 `can_manage(actor, archive)`、`metadata_version`/`labels_version` 乐观锁与幂等键；添加任意真实标签时，数据库触发器自动移除系统 `:untag` 标签；禁止插件直接增删系统标签 `:untag`。

---

## 6. 示例：外部站点标签刮削 JS 插件

```js
// @ts-check
/**
 * 示例：按标题或封面缩略图调用外部图库 API 抓取标签与来源 URL
 * @param {Nitold.InvocationContext<{ useCoverFallback?: boolean }>} ctx
 * @returns {Promise<Nitold.MetadataPatch>}
 */
export default async function run(ctx) {
  const meta = await nitold.archive.getMeta();
  const q = encodeURIComponent(meta.title);

  // 1. 优先按标题搜索外部站点 API（凭据由 Go Broker 自动注入）
  let res = await nitold.http.fetch(`https://api.example-gallery.org/v1/search?q=${q}`, {
    method: "GET",
    credentials: "plugin-bound",
  });
  let data = res.ok ? await res.json() : { items: [] };

  // 2. 标题未命中且允许封面回退时，上传封面缩略图以图搜图
  if ((!data.items || data.items.length === 0) && ctx.config.useCoverFallback) {
    const thumb = await nitold.archive.readCoverThumb({ maxWidth: 480, maxBytes: 256 * 1024 });
    res = await nitold.http.fetch("https://api.example-gallery.org/v1/search/image", {
      method: "POST",
      credentials: "plugin-bound",
      multipart: [{ name: "file", value: thumb.bytes, filename: "cover.webp", contentType: thumb.mime }],
    });
    if (res.ok) data = await res.json();
  }

  const hit = data.items?.[0];
  if (!hit) {
    nitold.log.info("No external match found", { archiveId: meta.id });
    return {};
  }

  /** @type {Nitold.Label[]} */
  const addLabels = (hit.tags ?? []).map((t) => ({
    namespace: String(t.namespace ?? "").trim(),
    value: String(t.name ?? "").trim(),
  })).filter((l) => l.value.length > 0);

  return {
    title: hit.title || undefined,
    sourceUrl: hit.url || undefined,
    addLabels,
  };
}
```
