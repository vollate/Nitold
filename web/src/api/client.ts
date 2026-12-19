import type {
  ArchiveList,
  MissingArchive,
  TrashedArchive,
  CacheStats,
  ClearCacheResult,
  BackupStats,
  ConfigCreate,
  ConfigUpdate,
  InstalledPlugin,
  PluginInstall,
  PluginInventory,
  PluginLoginResult,
  PluginBatchInput,
  PluginBatchJob,
  PluginRun,
  PluginConfig,
  PluginSecretMeta,
  RunnableConfigList,
  SystemStatus,
  TLSStatus,
  JobDTO,
  JobStatus,
  CategoryDTO,
  Memberships,
  BatchResult,
  CategoryInput,
  Pagination,
  Preferences,
  ArchiveReaderSettings,
  ImportPreviewDTO,
  ImportApplyOptions,
  ImportApplyDTO,
  ImportRunSummaryDTO,
  AdminGroup,
  AdminLabel,
  AdminLibrary,
  AdminUser,
  Archive,
  ArchiveDetail,
  ArchivePatch,
  Gate,
  Identity,
  Items,
  Label,
  Library,
  LibraryBase,
  Open,
  PageUpdate,
  Progress,
  ReadStatus,
  Role,
  Rule,
  RuleInput,
  Scan,
  Search,
  Subject,
  Target,
  User,
} from './types'

import { safeNext } from './links.ts'

const key = 'nitold.csrf_token'
let csrf = ''
const stores = ['localStorage', 'sessionStorage'] as const
let preferred = 0
function withStorage(f: (store: Storage) => void) {
  for (; preferred < stores.length; preferred++) {
    try {
      f(globalThis[stores[preferred]])
      return
    } catch {
      // Access and writes can fail independently (privacy mode, quota, etc.).
    }
  }
}
function latest() {
  withStorage((store) => {
    csrf = store.getItem(key) || ''
  })
  return csrf
}
function save(value: string) {
  csrf = value
  if (value) withStorage((store) => store.setItem(key, value))
  else
    for (const name of stores) {
      try {
        globalThis[name].removeItem(key)
      } catch {
        /* unavailable */
      }
    }
  return value
}
if (typeof window !== 'undefined') {
  window.addEventListener('storage', (event) => {
    // clear() has a null key. Read the current value, not a queued event's old snapshot.
    if (event.key === key || event.key === null) latest()
  })
}
export class ApiError extends Error {
  readonly status: number
  readonly code: string
  readonly jobId?: string
  constructor(status: number, code: string, jobId?: string) {
    // Presentation translates the structured error; keep diagnostics locale-neutral.
    super(code || `HTTP ${status}`)
    this.status = status
    this.code = code
    this.jobId = jobId
  }
}
const exempt = new Set(['/auth/login', '/auth/register', '/auth/csrf'])
let recovering: Promise<string> | undefined
function recover(rejected = '') {
  const rotate = async () => {
    // Another tab may have finished recovery while we waited for the lock.
    const token = latest()
    if (token && token !== rejected) return token
    save('')
    return save((await request<{ csrf_token: string }>('/auth/csrf', 'POST')).csrf_token)
  }
  const locks = globalThis.navigator?.locks
  return (recovering ??= Promise.resolve(locks ? locks.request(key, rotate) : rotate()).finally(
    () => {
      recovering = undefined
    },
  ))
}
function redirectToLogin() {
  save('')
  if (location.pathname !== '/login') {
    const next = safeNext(location.pathname + location.search + location.hash)
    location.replace('/login?' + new URLSearchParams({ next }))
  }
}
async function request<T>(
  path: string,
  method = 'GET',
  body?: unknown,
  opts: Pick<RequestInit, 'signal' | 'keepalive'> = {},
): Promise<T> {
  const headers: Record<string, string> = { Accept: 'application/json' }
  const protectedWrite = method !== 'GET' && method !== 'HEAD' && !exempt.has(path)
  if (protectedWrite) headers['X-CSRF-Token'] = latest() || (await recover())
  const multipart = body instanceof FormData
  if (!multipart && body !== undefined) headers['Content-Type'] = 'application/json'
  // Origin is a forbidden request header in JS; the browser supplies it for same-origin writes.
  const send = () =>
    fetch('/api/v1' + path, {
      method,
      headers,
      credentials: 'same-origin',
      cache: 'no-store',
      body: multipart || body instanceof Blob ? body : JSON.stringify(body),
      ...opts,
    })
  let reused = false,
    recovered = false
  for (;;) {
    const r = await send()
    if (r.ok) return r.status === 204 ? (undefined as T) : r.json()
    const code: string = (await r.json().catch(() => ({}))).code || ''
    if (r.status === 401 && path !== '/auth/login' && path !== '/auth/register') {
      redirectToLogin()
    }
    if (r.status === 403 && code === 'csrf_invalid' && protectedWrite) {
      const sent = headers['X-CSRF-Token'],
        token = latest()
      if (!reused && token && token !== sent) {
        headers['X-CSRF-Token'] = token
        reused = true
        continue
      }
      if (!recovered) {
        headers['X-CSRF-Token'] = await recover(sent)
        recovered = true
        continue
      }
    }
    throw new ApiError(r.status, code, r.headers.get('X-Nitold-Job-ID') ?? undefined)
  }
}
function query(params: object) {
  const q = new URLSearchParams()
  for (const [k, v] of Object.entries(params)) if (v !== undefined && v !== '') q.set(k, String(v))
  return q.size ? '?' + q : ''
}
const enc = encodeURIComponent
const archive = (id: string) => '/archives/' + enc(id)
const list = <T>(path: string, signal?: AbortSignal) =>
  request<Items<T>>(path, 'GET', undefined, { signal })
const category = (id: string) => '/categories/' + enc(id)
const job = (id: string) => '/jobs/' + enc(id)
const lrr = '/admin/imports/lrr'
const configPath = (id: string) => '/admin/plugin-configs/' + enc(id)
const secretPath = (id: string, name: string) => configPath(id) + '/secrets/' + enc(name)
export const api = {
  trashArchive: (id: string) => request<{ trashed: number }>(archive(id), 'DELETE'),
  trashArchives: (archive_ids: string[]) =>
    request<{ trashed: number }>('/archives/trash', 'POST', { archive_ids }),
  listTrash: (params?: { library_id?: string; q?: string; limit?: number; offset?: number }) =>
    request<Items<TrashedArchive> & { total: number; retention_seconds: number }>(
      '/archives/trash' + query(params ?? {}),
    ),
  restoreTrash: (archive_ids: string[]) =>
    request<{ restored: number }>('/archives/trash/restore', 'POST', { archive_ids }),
  deleteTrash: (archive_ids: string[]) =>
    request<{ deleted: number }>('/archives/trash/delete', 'POST', { archive_ids }),
  emptyTrash: (library_id?: string) =>
    request<{ deleted: number }>('/archives/trash/empty', 'POST', {
      library_id: library_id ?? null,
    }),
  listMissingArchives: (params?: {
    library_id?: string
    q?: string
    limit?: number
    offset?: number
  }) =>
    request<Items<MissingArchive> & { total: number }>(
      '/archives/missing' + query(params ?? {}),
      'GET',
    ),
  deleteMissingArchives: (archive_ids: string[]) =>
    request<{ deleted: number }>('/archives/missing/delete', 'POST', { archive_ids }),
  clearMissingArchives: (library_id?: string) =>
    request<{ deleted: number }>(
      '/archives/missing/clear',
      'POST',
      library_id ? { library_id } : {},
    ),
  cacheStats: () => request<CacheStats>('/cache/stats', 'GET'),
  clearCache: (data: { scope: 'thumbs' | 'all'; library_id?: string }) =>
    request<ClearCacheResult>('/cache/clear', 'POST', data),
  startCoverJob: (data: { library_id?: string; force: boolean }) =>
    request<{ job: JobDTO }>('/jobs/covers', 'POST', data),
  pluginConfigs: (library_id?: string) =>
    request<RunnableConfigList>('/plugins/configs' + query({ library_id })),
  listPluginRuns: (
    params: { archive_id?: string; config_id?: string; job_id?: string; limit?: number } = {},
    signal?: AbortSignal,
  ) => list<PluginRun>('/plugins/runs' + query(params), signal),
  runPlugin: (data: {
    config_id: string
    archive_id: string
    dry_run?: boolean
    input?: Record<string, unknown>
  }) => request<PluginRun>('/plugins/runs', 'POST', data),
  startPluginBatch: (data: PluginBatchInput) =>
    request<{ job: PluginBatchJob }>('/plugins/batch', 'POST', data),
  applyPluginRun: (id: string) => request<PluginRun>(`/plugins/runs/${enc(id)}/apply`, 'POST'),
  rejectPluginRun: (id: string) => request<PluginRun>(`/plugins/runs/${enc(id)}/reject`, 'POST'),
  startScanJob: (id: string) => request<{ job: JobDTO }>(`/libraries/${enc(id)}/scan-jobs`, 'POST'),
  listJobs: (params: { library_id?: string; status?: JobStatus; limit?: number } = {}) =>
    list<JobDTO>('/jobs' + query(params)),
  getJob: (id: string, signal?: AbortSignal) =>
    request<JobDTO>(job(id), 'GET', undefined, { signal }),
  cancelJob: (id: string) => request<JobDTO>(job(id) + '/cancel', 'POST'),
  jobEvents: (id: string) => new EventSource('/api/v1' + job(id) + '/events'),
  searchLabels: (q: string, libraryId?: string, signal?: AbortSignal, limit = 10) =>
    list<Label & { archive_count: number }>(
      '/labels' + query({ q, library_id: libraryId, limit }),
      signal,
    ),
  listCategories: (library_id?: string, signal?: AbortSignal) =>
    list<CategoryDTO>('/categories' + query({ library_id }), signal),
  createCategory: (data: CategoryInput) => request<CategoryDTO>('/categories', 'POST', data),
  updateCategory: (
    id: string,
    data: Pick<CategoryInput, 'enabled' | 'query'> & { name?: string; row_version: number },
  ) => request<CategoryDTO>(category(id), 'PATCH', data),
  deleteCategory: (id: string) => request<void>(category(id), 'DELETE'),
  listCategoryArchives: (id: string, params: Pagination = {}, signal?: AbortSignal) =>
    request<ArchiveList>(category(id) + '/archives' + query(params), 'GET', undefined, { signal }),
  addCategoryArchives: (id: string, archive_ids: string[]) =>
    request<{ added: number }>(category(id) + '/archives', 'POST', { archive_ids }),
  removeCategoryArchives: (id: string, archive_ids: string[]) =>
    request<{ removed: number }>(category(id) + '/archives/remove', 'POST', { archive_ids }),
  categoryMemberships: (archive_ids: string[], signal?: AbortSignal) =>
    request<Memberships>('/categories/memberships', 'POST', { archive_ids }, { signal }),
  createBatchDownload: (archive_ids: string[]) =>
    request<{ url: string }>('/archives/download', 'POST', { archive_ids }),
  batchUpdateLabels: (archive_ids: string[], add_labels: string[], remove_labels: string[]) =>
    request<BatchResult>('/archives/batch-labels', 'POST', {
      archive_ids,
      add_labels,
      remove_labels,
    }),
  batchFavorite: (archive_ids: string[], is_favorite: boolean) =>
    request<BatchResult>('/archives/batch-favorite', 'PUT', { archive_ids, is_favorite }),
  batchReadStatus: (archive_ids: string[], read_status: ReadStatus) =>
    request<BatchResult>('/archives/batch-read-status', 'PUT', { archive_ids, read_status }),
  removeCategoryArchive: (id: string, archiveId: string) =>
    request<void>(category(id) + archive(archiveId), 'DELETE'),
  reorderCategoryArchives: (id: string, archive_ids: string[]) =>
    request<void>(category(id) + '/order', 'PUT', { archive_ids }),
  setFavorite: (id: string, value: boolean) =>
    request<{ is_favorite: boolean }>(archive(id) + '/favorite', value ? 'PUT' : 'DELETE'),
  listFavorites: (params: Pagination = {}) => request<ArchiveList>('/me/favorites' + query(params)),
  getPreferences: () => request<Preferences>('/me/preferences'),
  savePreferences: (data: Partial<Preferences>, keepalive = false, signal?: AbortSignal) =>
    request<Preferences>('/me/preferences', 'PUT', data, { keepalive, signal }),
  getArchiveReaderSettings: (id: string) =>
    request<ArchiveReaderSettings>(archive(id) + '/reader-settings'),
  saveArchiveReaderSettings: (
    id: string,
    data: { settings: ArchiveReaderSettings['settings']; row_version?: number },
  ) => request<ArchiveReaderSettings>(archive(id) + '/reader-settings', 'PUT', data),

  me: () => request<User>('/auth/me'),
  login: async (data: Pick<Identity, 'login' | 'password'>) => {
    const r = await request<{ user: User; csrf_token: string }>('/auth/login', 'POST', data)
    save(r.csrf_token)
    return r.user
  },
  register: (data: Identity & { token: string }) => request<User>('/auth/register', 'POST', data),
  logout: async (all = false) => {
    await request<void>(all ? '/auth/logout-all' : '/auth/logout', 'POST')
    save('')
  },
  libraries: () => list<Library>('/libraries'),
  scan: (id: string) => request<Scan>(`/libraries/${enc(id)}/scan`, 'POST'),
  archives: (params: Search, signal?: AbortSignal) =>
    request<ArchiveList>('/archives' + query(params), 'GET', undefined, {
      signal,
    }),
  libraryArchives: (id: string) =>
    request<{ archives: Pick<Archive, 'id' | 'title'>[] }>(`/libraries/${enc(id)}/archives`),
  labels: (library_id?: string, q?: string, signal?: AbortSignal) =>
    list<Label & { archive_count: number }>('/labels' + query({ library_id, q }), signal),
  detail: (id: string) => request<ArchiveDetail>(archive(id)),
  patch: (id: string, data: ArchivePatch) => request<ArchiveDetail>(archive(id), 'PATCH', data),
  open: (id: string) => request<Open>(archive(id) + '/open', 'POST'),
  progress: (id: string, data: PageUpdate, keepalive = false) =>
    request<Progress>(archive(id) + '/progress', 'PUT', data, { keepalive }),
  status: (id: string, read_status: ReadStatus) =>
    request<{ read_status: ReadStatus }>(archive(id) + '/read-status', 'PUT', { read_status }),
}
export const media = {
  tile: (
    id: string,
    rid: string,
    pageNo: number,
    tileIndex: number,
    format: 'auto' | 'webp' | 'jpeg' | 'png' = 'auto',
    max_width?: number,
  ) =>
    `/media/v1${archive(id)}/revisions/${enc(rid)}/pages/${pageNo}/tiles/${tileIndex}` +
    query({ format, max_width }),
  cover: (id: string, coverPage?: number) =>
    '/media/v1' + archive(id) + '/cover' + query({ preset: 'thumb', v: coverPage }),
  page: (
    id: string,
    rid: string,
    n: number,
    preset: 'original' | 'thumb' | 'desktop',
    format?: 'auto' | 'webp' | 'jpeg' | 'png',
  ) => `/media/v1${archive(id)}/revisions/${enc(rid)}/pages/${n}` + query({ preset, format }),
  download: (id: string) => '/media/v1' + archive(id) + '/download',
}
const create = <T>(path: string, data: unknown) => request<T>('/admin/' + path, 'POST', data)
const del = (path: string) => request<void>('/admin/' + path, 'DELETE')
interface BackupParams {
  format: 'nitold' | 'lrr'
  include_personal?: boolean
  library_id?: string
}
function backupExportUrl({ format, include_personal, library_id }: BackupParams) {
  return (
    '/api/v1/admin/backup/export' +
    query({ format, include_personal: include_personal ? 1 : undefined, library_id })
  )
}
export const admin = {
  backupStats: () => request<BackupStats>('/admin/backup/stats', 'GET'),
  backupExportUrl,
  downloadBackup: async (params: BackupParams) => {
    const r = await fetch(backupExportUrl(params), {
      credentials: 'same-origin',
      cache: 'no-store',
    })
    if (!r.ok) {
      if (r.status === 401) redirectToLogin()
      throw new ApiError(r.status, (await r.json().catch(() => ({}))).code || '')
    }
    const disposition = r.headers.get('Content-Disposition') ?? ''
    const match = /;\s*filename\s*=\s*(?:"([^"]*)"|([^;\s]+))/i.exec(disposition)
    const filename = match?.[1] || match?.[2] || `${params.format}-backup.json`
    return { blob: await r.blob(), filename }
  },
  plugins: () => request<PluginInventory>('/admin/plugins'),
  installPlugin: async (data: PluginInstall | { manifestText: string; entry_source: string }) => {
    if (!('manifestText' in data)) return create<InstalledPlugin>('plugins', data)
    // Verify there is exactly one JSON value, but send the original manifest bytes.
    // Re-serializing JSON.parse would hide duplicate keys from backend validation.
    const manifest: unknown = JSON.parse(data.manifestText)
    if (!manifest || typeof manifest !== 'object' || Array.isArray(manifest))
      throw new SyntaxError()
    const body = new Blob([
      '{"manifest":',
      data.manifestText,
      ',"entry_source":',
      JSON.stringify(data.entry_source),
      '}',
    ])
    return create<InstalledPlugin>('plugins', body)
  },
  syncBuiltinPlugins: () => create<Items<InstalledPlugin>>('plugins', { sync_builtins: true }),
  testPluginLogin: (id: string, input?: Record<string, unknown>) =>
    request<PluginLoginResult>(configPath(id) + '/test-login', 'POST', input ? { input } : {}),
  pluginConfigs: () => list<PluginConfig>('/admin/plugin-configs'),
  createPluginConfig: (data: ConfigCreate) => create<PluginConfig>('plugin-configs', data),
  updatePluginConfig: (id: string, data: ConfigUpdate) =>
    request<PluginConfig>(configPath(id), 'PATCH', data),
  deletePluginConfig: (id: string) => request<void>(configPath(id), 'DELETE'),
  pluginSecrets: (configId: string) => list<PluginSecretMeta>(configPath(configId) + '/secrets'),
  putPluginSecret: (configId: string, name: string, value: string) =>
    request<void>(secretPath(configId, name), 'PUT', { value }),
  deletePluginSecret: (configId: string, name: string) =>
    request<void>(secretPath(configId, name), 'DELETE'),
  system: () => request<SystemStatus>('/admin/system'),
  reloadTLS: () => request<{ tls: TLSStatus }>('/admin/system/tls-reload', 'POST'),
  previewLRRImport: (
    library_id: string,
    backup: File | { backup_json: unknown },
    source_name?: string,
  ) => {
    if ('backup_json' in backup)
      return request<ImportPreviewDTO>(lrr + '/preview', 'POST', {
        library_id,
        source_name,
        ...backup,
      })
    const data = new FormData()
    data.set('file', backup)
    data.set('library_id', library_id)
    if (source_name) data.set('source_name', source_name)
    return request<ImportPreviewDTO>(lrr + '/preview', 'POST', data)
  },
  applyLRRImport: (runId: string, data: ImportApplyOptions = {}) =>
    request<ImportApplyDTO>(lrr + '/' + enc(runId) + '/apply', 'POST', data),
  listLRRImportRuns: (library_id?: string) =>
    list<ImportRunSummaryDTO>(lrr + '/runs' + query({ library_id })),
  users: () => list<AdminUser>('/admin/users'),
  groups: () => list<AdminGroup>('/admin/groups'),
  libraries: () => list<AdminLibrary>('/admin/libraries'),
  labels: () => list<AdminLabel>('/admin/labels'),
  gates: () => list<Gate>('/admin/label-gates'),
  rules: () => list<Rule>('/admin/label-rules'),
  createLibrary: (data: {
    name: string
    root_path?: string
    default_label_visible: boolean
    auto_timestamp_new_archives?: boolean
  }) => create<Pick<LibraryBase, 'id' | 'auto_timestamp_new_archives'>>('libraries', data),
  updateLibrary: (id: string, body: Partial<Omit<LibraryBase, 'id'>>) =>
    request<LibraryBase>(`/admin/libraries/${enc(id)}`, 'PATCH', body),
  deleteLibrary: (id: string) => del(`libraries/${enc(id)}`),
  grant: (id: string, data: Subject & { can_manage: boolean }) =>
    create<void>(`libraries/${enc(id)}/grants`, data),
  revoke: (id: string, grant: string) => del(`libraries/${enc(id)}/grants/${enc(grant)}`),
  createUser: (data: Identity & { role: Role }) => create<User>('users', data),
  updateUser: (id: string, name: string) =>
    request<User>(`/admin/users/${enc(id)}`, 'PATCH', { name }),
  role: (id: string, role: Role) =>
    request<User>(`/admin/users/${enc(id)}/role`, 'PATCH', { role }),
  disable: (id: string) => request<void>(`/admin/users/${enc(id)}/disable`, 'PATCH'),
  invite: (data: {
    role: 'user' | 'manager'
    expires_at: string
    email_key?: string
    group_id?: string
  }) => create<{ id: string; token: string }>('invitations', data),
  group: (name: string) => create<{ id: string }>('groups', { name }),
  updateGroup: (id: string, name: string) =>
    request<{ id: string; name_key: string; display_name: string }>(
      `/admin/groups/${enc(id)}`,
      'PATCH',
      { name },
    ),
  member: (id: string, user_id: string) => create<void>(`groups/${enc(id)}/members`, { user_id }),
  gate: (data: Target) => create<void>('label-gates', data),
  rule: (data: RuleInput) => create<void>('label-rules', data),
  deleteGate: (id: string) => del('label-gates/' + enc(id)),
  deleteRule: (id: string) => del('label-rules/' + enc(id)),
}
