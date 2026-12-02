import type {
  ArchiveList,
  JobDTO,
  JobStatus,
  CategoryDTO,
  Memberships,
  BatchResult,
  CategoryInput,
  Pagination,
  BookmarkInput,
  BookmarkDTO,
  BookmarkWithArchiveDTO,
  NoteDTO,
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

const key = 'qi.csrf_token'
let csrf = ''
try {
  csrf = sessionStorage.getItem(key) || ''
} catch {
  /* Storage may be disabled. */
}
function save(value: string) {
  csrf = value
  try {
    if (value) sessionStorage.setItem(key, value)
    else sessionStorage.removeItem(key)
  } catch {
    /* memory-only */
  }
  return value
}
export class ApiError extends Error {
  readonly status: number
  readonly code: string
  constructor(status: number, code: string) {
    // Presentation translates the structured error; keep diagnostics locale-neutral.
    super(code || `HTTP ${status}`)
    this.status = status
    this.code = code
  }
}
const exempt = new Set(['/auth/login', '/auth/register', '/auth/csrf'])
let recovering: Promise<string> | undefined
function recover() {
  return (recovering ??= request<{ csrf_token: string }>('/auth/csrf', 'POST')
    .then((r) => save(r.csrf_token))
    .finally(() => {
      recovering = undefined
    }))
}
async function request<T>(
  path: string,
  method = 'GET',
  body?: unknown,
  opts: Pick<RequestInit, 'signal' | 'keepalive'> = {},
  retry = true,
): Promise<T> {
  const headers: Record<string, string> = { Accept: 'application/json' }
  const protectedWrite = method !== 'GET' && method !== 'HEAD' && !exempt.has(path)
  if (protectedWrite) headers['X-CSRF-Token'] = csrf || (await recover())
  const multipart = body instanceof FormData
  if (!multipart && body !== undefined) headers['Content-Type'] = 'application/json'
  // Origin is a forbidden request header in JS; the browser supplies it for same-origin writes.
  const r = await fetch('/api/v1' + path, {
    method,
    headers,
    credentials: 'same-origin',
    cache: 'no-store',
    body: multipart ? body : JSON.stringify(body),
    ...opts,
  })
  if (!r.ok) {
    const code: string = (await r.json().catch(() => ({}))).code || ''
    if (r.status === 401 && path !== '/auth/login' && path !== '/auth/register') {
      save('')
      if (location.pathname !== '/login') location.replace('/login')
    }
    if (r.status === 403 && code === 'csrf_invalid' && protectedWrite && retry) {
      // Another tab can rotate the token. Never replay an ordinary forbidden write.
      if (csrf === headers['X-CSRF-Token']) save('')
      return request(path, method, body, opts, false)
    }
    throw new ApiError(r.status, code)
  }
  return r.status === 204 ? (undefined as T) : r.json()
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
export const api = {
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
  listBookmarks: (id: string) => list<BookmarkDTO>(archive(id) + '/bookmarks'),
  addBookmark: (id: string, data: BookmarkInput) =>
    request<BookmarkDTO>(archive(id) + '/bookmarks', 'POST', data),
  deleteBookmark: (id: string) => request<void>('/bookmarks/' + enc(id), 'DELETE'),
  listMyBookmarks: (params: Pagination = {}) =>
    list<BookmarkWithArchiveDTO>('/me/bookmarks' + query(params)),
  getNote: (id: string) => request<NoteDTO>(archive(id) + '/note'),
  saveNote: (id: string, data: { body: string; row_version?: number }) =>
    request<NoteDTO>(archive(id) + '/note', 'PUT', data),
  deleteNote: (id: string) => request<void>(archive(id) + '/note', 'DELETE'),
  getPreferences: () => request<Preferences>('/me/preferences'),
  savePreferences: (data: Partial<Preferences>, keepalive = false) =>
    request<Preferences>('/me/preferences', 'PUT', data, { keepalive }),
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
  cover: (id: string) => '/media/v1' + archive(id) + '/cover?preset=thumb',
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
export const admin = {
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
