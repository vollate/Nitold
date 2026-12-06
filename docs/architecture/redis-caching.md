# 缓存与协调架构合同 (v3)：进程内 Auth 缓存 + 单实例 Redis

状态：**已按审查意见收敛的实现合同**。依赖 `go-redis/v9`；PostgreSQL 始终是身份、权限、业务数据、持久任务与审计的唯一权威。

核心分工原则：
1. **Session 与用户权限范围 → Go 进程内缓存**（10–100 人仅占几 MB 内存，纳秒级读取，写后同步删除 + Redis Pub/Sub 广播）。
2. **跨用户共享热数据、限流与协调 → 单实例 Redis 7.4**（页清单、作品元数据、衍生图磁盘索引、标签字典、限流桶、防击穿锁、SSE 唤醒）。
3. **取消按用户缓存搜索页 / 标签云**：10 万本规模下 PostgreSQL 走索引即可在 5–30ms 内响应，彻底省去 `invalidation_queue`、`outbox_events`、`system_epochs` 和跨 `COMMIT` 屏障。

---

## 1. Go 进程内 Auth / Policy 缓存

面向 10–100 名用户，全部活跃 Session 与编译后的 `ScopePolicy` 在内存中仅占用极小空间，且授权与修改通常发生在同一 Go 进程内：

- **缓存内容与 TTL**：
  - `sessionCache[token_sha256]` → `{sessionID, userID, role, status, sessionEpoch, expiresAt, idleExpiresAt}`，**TTL 60s**（绝不超过会话实际到期时间）。
  - `policyCache[userID]` → 编译后的用户 `ScopePolicy`（`role`、`grantedLibraries`、`manageableLibraries`、`blockedLabels` / `allowedLabels`），**TTL 60s**。
- **读取路径**：
  - **所有写操作、管理操作、插件运行/Apply**：跳过进程内缓存，**直接查 PostgreSQL Primary**。
  - **普通 GET/HEAD 读操作与 `/media/v1` 看图**：命中 `sessionCache` + `policyCache` 即刻放行，**无需逐张图片查询 PostgreSQL**；未命中则查 PG 并回填缓存。
  - `last_seen_at` / `idle_expires_at` 延长最多每 5 分钟异步合并写一次 PG。
- **即时失效机制**：
  - 单用户注销：PG 写 `revoked_at` 提交后，同步 `sessionCache.Delete(tokenHash)`，并发布 `nitold:pub:authz`。
  - 改密码 / 禁用用户 / 变更角色 / 全设备注销：PG 提交后，同步清理该用户的 `sessionCache` 与 `policyCache`，并发布 `nitold:pub:authz`。
  - 修改 `group_members`、`library_grants`、`label_gates`、`label_rules`、`libraries.default_label_visible`：PG 提交后，同步清理受影响用户（或全量清空 `policyCache`，10–100 人重建成本极低）并发布 `nitold:pub:authz`。
  - 若未来横向扩展为多 Go 实例，各实例订阅 `nitold:pub:authz` 即可收到即时失效通知（Pub/Sub 断连时 60s TTL 兜底；需要零窗口严格撤权时可切回 PG-only 模式）。

---

## 2. 单实例 Redis 7.4 配置

默认 Compose 仅部署 **1 个 Redis 7.4 实例**，无公开端口、无持久化、启用 ACL：

```conf
bind 0.0.0.0
protected-mode yes
port 6379
aclfile /run/secrets/redis_users_acl
maxmemory 256mb
maxmemory-policy volatile-lfu
save ""
appendonly no
```

- **硬约束**：
  - **所有数据 Key 必须设置 TTL**（包括限流桶与锁），配合 `volatile-lfu` 避免内存打满。
  - 单 Key ≤ 512 bytes，单 Value ≤ 64 KiB（超限不缓存）。
  - **绝不存入 Redis**：原图/漫画二进制、PDF、base64、用户密码、插件 Secret、个人笔记、持久任务队列。
  - 单次 Redis 操作超时 ≤ 25ms；Redis 不可用时自动降级回源 PG + 磁盘 + 进程内本地限流，**不阻断正常看图**。

---

## 3. Redis Key 空间规范

统一前缀：`P = nitold:v3:<deployment_uuid>:`（UUID lowercase，hash 为 64 位 lowercase hex，JSON 含 `v: 3`）。

| Key（省略前缀 `P`） | 用途与内容 | TTL | 共享范围 |
|---|---|---:|---|
| `manifest:<rid>:<manifest_sha>:c:<chunk>` | 不可变页清单 / 长条 tile 清单分片（≤128 页且 ≤64 KiB） | 3600s | 跨所有已授权用户共享 |
| `arc:<aid>:m:<metadata_version>` | 作品公开元数据 DTO（标题、简介、封面页、页数、label IDs，不含个人字段） | 300s | 跨所有已授权用户共享 |
| `artifact:<node_id>:<recipe_hash>` | 本地派生图磁盘索引 `{sha256, bytes, width, height, mime}` | 3600s | 同节点已授权用户共享 |
| `labels:dict` | 规范化标签字典摘要（供快速 ID↔显示名映射） | 300s | 全局共享（改标签名时主动删 Key） |
| `fill:<cache_key_sha256>` | 防缓存击穿短租约（`SET NX PX 5000` + Lua token 校验释放） | 5s | 全局协调 |
| `rl:<principal_hmac>:<route_class>` | Lua 令牌桶限流（登录、API、大包下载、插件出网） | 按桶 4s–600s | 全局协调 |
| `conc:plugin:<scope_hash>` | ZSET 插件出网并发租约 | 30s | 插件协调 |
| `pub:authz` | Pub/Sub 通道：广播权限/会话失效事件（通知进程内缓存清理） | — | 通知 |
| `pub:job:<job_uuid>` | Pub/Sub 通道：通知 SSE 客户端拉取 PG `job_events` | — | 通知 |

> **安全红线**：`manifest:`、`arc:`、`artifact:` 只能在 Go 进程**完成当前用户 `can_read` 授权校验之后**读取和返回；命中 `artifact:` 后仍须校验本地 `/cache/blobs/` 文件存在，缺失视为 miss 重新渲染。

---

## 4. 防缓存击穿与限流

### 4.1 Singleflight + Fill 锁
- 同进程内先经 `golang.org/x/sync/singleflight` 合并相同 Key 请求（特别是热门漫画同一页的首次 WebP 转码或 solid 解压）。
- 跨任务/重启窗口再叠加 Redis 短锁 `SET <P>fill:<key_sha> <token> NX PX 5000`，释放时用 Lua 校验 `token` 匹配后再 `DEL`。

### 4.2 限流桶与降级

| `route_class` | 主体 | 速率 | 突发 | TTL |
|---|---|---:|---:|---:|
| `api` | user | 10/s | 30 | 6s |
| `search` | user | 2/s | 6 | 6s |
| `page` | user | 25/s | 60 | 5s |
| `download` | user | 0.5/s | 2 | 12s |
| `login-ip` | trusted IP | 0.2/s | 10 | 100s |
| `login-account` | login HMAC | 1/60s | 5 | 600s |
| `plugin-origin` | approved origin | 2/s | 4 | 4s |
| `plugin-credential` | credential + origin | 0.5/s | 2 | 8s |

- 登录防爆破同时保留 PostgreSQL `login_backoffs` 持久退避，不单独依赖可淘汰的 Redis Key。
- **故障降级**：
  - Redis 断开/超时/OOM：读请求直接回源 PG 与 `/cache` 磁盘，限流退化为进程内本地令牌桶；SSE 靠每 1 秒轮询 PG `job_events` 持续工作；JS 插件外发 HTTP 在 Redis 不可用时保守暂停。
  - PostgreSQL 不可达：所有受保护写操作与缓存未命中请求直接 fail closed 返回 `503`。
