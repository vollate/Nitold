export type Role = 'admin' | 'manager' | 'user'
export type ReadStatus = 'unread' | 'in_progress' | 'read'
export type TLSStatus =
  | { enabled: false }
  | {
      enabled: true
      cert_file: string
      key_file: string
      subject: string
      issuer: string
      dns_names: string[]
      ip_addresses: string[]
      not_before: string
      not_after: string
      loaded_at: string
      last_error: string
    }
type MetadataKey = 'title' | 'description' | 'sourceUrl' | 'coverPageNo'
export interface PluginCapabilities {
  http?: { domains: string[]; methods: ('GET' | 'HEAD' | 'POST')[] }
  'archive.read'?: ('meta' | 'coverThumb' | 'imageHash' | 'coverSha1')[]
  'metadata.write'?: MetadataKey[]
  'labels.write'?: { add: boolean; remove: boolean; namespaces: string[] }
}
export interface PluginManifest {
  manifestVersion: 1
  id: string
  name: string
  description?: string
  version: string
  sdkVersion: '^1.0.0'
  entry: 'index.js'
  types: ('metadata' | 'tagger' | 'hook' | 'script' | 'login')[]
  loginFrom?: string
  capabilities: PluginCapabilities
  inputSchema?: RunInputSchema
  configSchema: Record<string, unknown>
  secretsSchema: Record<string, unknown>
  secretBindings: {
    secret: string
    origin: string
    pathPrefix: string
    inject:
      { type: 'cookie' } | { type: 'header'; name: 'Authorization' | 'X-Api-Key'; prefix: string }
  }[]
  execution: { timeoutMs: number; maxHttpRequests: number }
}
export interface InstalledPlugin {
  id: string
  plugin_key: string
  version: string
  display_name: string
  runtime: 'deno'
  manifest: PluginManifest
  source_sha256: string
  package_sha256: string
  installed_by: string | null
  installed_at: string
}
export interface PluginInventory extends Items<InstalledPlugin> {
  builtin_items?: { builtin_name: string; manifest: PluginManifest; package_sha256: string }[]
  dev_items: { dev_dir_name: string; manifest: PluginManifest }[]
  runtime: {
    enabled: boolean
    mode: 'local' | 'sidecar'
    dev_dir_configured: boolean
    deno_available: boolean
  }
}
export type PluginInstall =
  | { manifest: PluginManifest; entry_source: string; dev_dir_name?: never; builtin_name?: never }
  | { dev_dir_name: string; builtin_name?: never; manifest?: never; entry_source?: never }
  | { builtin_name: string; dev_dir_name?: never; manifest?: never; entry_source?: never }
export interface PluginBatchInput {
  config_id: string
  archive_ids: string[]
  dry_run?: boolean
  delay_ms?: number
}
// Batch returns the newly inserted jobs row rather than the projected Jobs REST DTO.
export interface PluginBatchJob extends Omit<
  JobDTO,
  'library_id' | 'archive_id' | 'result' | 'error_code' | 'finished_at'
> {
  kind: 'plugin.batch'
  status: 'queued'
  library_id: null
  archive_id: null
  requested_by: string
  payload: Omit<PluginBatchInput, 'dry_run'> & { dry_run: boolean | null }
  priority: number
  run_after: string
  lease_owner: null
  lease_until: null
  lease_token: number
  dedupe_key: null
  event_seq: number
  result: NonNullable<JobDTO['result']> | null
  error_code: null
  finished_at: null
}
export interface PluginConfigBase {
  id: string
  plugin_id: string
  library_id: string | null
  name: string
  enabled: boolean
}
export type RunInputSchema = {
  type: 'object'
  title?: string
  description?: string
  properties: Record<
    string,
    {
      type: 'string' | 'boolean' | 'integer' | 'number'
      title?: string
      description?: string
      enum?: (string | boolean | number)[]
    }
  >
  required?: string[]
  additionalProperties?: false
}
export interface RunnableConfig extends PluginConfigBase {
  plugin_key: string
  builtin_differs?: boolean
  version: string
  types: PluginManifest['types']
  description: string
  input_schema: RunInputSchema | null
}
export type RunnableConfigList = {
  runtime: { enabled: boolean; available: boolean }
  items: RunnableConfig[]
}
export type PluginLog = {
  level: 'info' | 'warn' | 'error'
  message: string
  fields?: Record<string, string | number | boolean | null>
}
export interface PluginLoginResult {
  ok: boolean
  message?: string
  logs: PluginLog[]
}
export interface PluginConfig extends PluginConfigBase {
  login_config_id: string | null
  config: Record<string, unknown>
  grants: PluginCapabilities
  hook_events: ('archive.imported' | 'archive.metadataUpdated')[]
  run_as_user_id: string | null
  row_version: number
  grant_version: number
  credential_version: number
  created_by: string | null
  updated_at: string
}
export type ConfigCreate = Pick<PluginConfig, 'plugin_id' | 'name'> &
  Partial<
    Pick<
      PluginConfig,
      | 'enabled'
      | 'library_id'
      | 'login_config_id'
      | 'config'
      | 'grants'
      | 'hook_events'
      | 'run_as_user_id'
    >
  >
export type ConfigUpdate = Partial<Omit<ConfigCreate, 'plugin_id' | 'library_id'>> & {
  row_version: number
}
export interface PluginSecretMeta {
  secret_name: string
  row_version: number
  rotated_at: string
  revoked_at: string | null
}
type PluginLabel = { namespace: string; value: string }
interface PluginMetadata {
  title?: string
  description?: string | null
  sourceUrl?: string | null
  coverPageNo?: number | null
}
export interface PluginDiff {
  before: PluginMetadata & { labels?: PluginLabel[] }
  patch: PluginMetadata & { addLabels?: PluginLabel[]; removeLabels?: PluginLabel[] }
}
export interface PluginRun {
  id: string
  config_id: string
  plugin_id: string
  job_id: string
  apply_job_id: string | null
  archive_id: string
  archive_title?: string
  revision_id: string
  requested_by: string
  idempotency_key?: string
  apply_idempotency_key?: string | null
  config_version: number
  grant_version: number
  credential_version: number
  metadata_version: number
  labels_version: number
  status: Exclude<JobStatus, 'queued'>
  dry_run: boolean
  apply_status: 'none' | 'preview' | 'applied' | 'rejected'
  changed?: boolean | null
  patch_diff: PluginDiff | null
  logs?: PluginLog[]
  applied_at: string | null
  applied_by: string | null
  audit_event_id: number | null
  started_at: string
  finished_at: string | null
  cpu_ms: number | null
  peak_memory_bytes: number | null
  error_code: string | null
}
export interface SystemStatus {
  http_addr: string
  public_base_url: string
  allowed_origins: string[]
  cookie_secure: boolean
  tls: TLSStatus
}
export interface User {
  id: string
  login: string
  name: string
  role: Role
  status: string
}
export interface Identity {
  login: string
  name: string
  password: string
}
export interface LibraryBase {
  id: string
  name: string
  root_path: string
  default_label_visible: boolean
  auto_timestamp_new_archives: boolean
}
export interface Library extends LibraryBase {
  can_manage: boolean
  archive_count: number
}
export interface Scan {
  library_id: string
  discovered: number
  created: number
  updated: number
  skipped: number
  failed: number
  errors: string[]
  errors_omitted?: number
}
export interface Label {
  id: number
  namespace: string
  name: string
  normalized_key: string
  is_system: boolean
}
export interface TrashedArchive {
  id: string
  library_id: string
  library_name: string
  title: string
  last_path: string
  page_count: number
  label_count: number
  trashed_at: string
  expires_at?: string | null
}

export interface MissingArchive {
  id: string
  library_id: string
  library_name: string
  title: string
  last_path: string
  page_count: number
  label_count: number
  updated_at: string
}

export interface Archive {
  id: string
  library_id: string
  title: string
  description: string
  cover_page_no: number | null
  active_revision_id: string
  page_count: number
  format: string
  can_manage: boolean
  is_favorite: boolean
  is_new: boolean
  is_untagged?: boolean
  read_status: ReadStatus
  current_page: number | null
  furthest_page: number | null
  labels: Label[]
  created_at: string
  updated_at: string
}
export interface ArchiveDetail extends Archive {
  source_url: string | null
  row_version: number
  pages: {
    page_no: number
    width: number
    height: number
    media_type: string
    original_only?: boolean
    tiles?: TileRect[]
  }[]
}
export interface ArchivePatch {
  title?: string
  description?: string
  source_url?: string
  cover_page_no?: number
  add_labels?: string[]
  remove_labels?: string[]
}
export interface Progress {
  revision_id: string
  current_page: number | null
  furthest_page: number | null
  read_status: ReadStatus
  row_version: number
}
export interface Open extends Progress {
  archive_id: string
  continuity: string
  is_new: false
}
export interface PageUpdate {
  revision_id: string
  current_page: number
  page_offset?: number
  row_version: number
}
export type Sort = 'updated_at' | 'created_at' | 'title' | 'page_count' | 'last_read_at' | 'random'
export type Search = {
  library_id?: string
  q: string
  sort: Sort
  order: 'asc' | 'desc'
  limit: number
  offset?: number
  cursor?: string
}
export interface Group {
  id: string
  name_key: string
  display_name: string
}
export interface AdminUser extends User {
  groups: Group[]
}
export interface AdminGroup extends Group {
  member_ids: string[]
}
export type Subject = { user_id: string; group_id?: never } | { group_id: string; user_id?: never }
export type Target = { library_id?: string } & (
  { label_id: number; namespace_id?: never } | { namespace_id: number; label_id?: never }
)
export type RuleInput = Subject & Target & { effect: 'allow' | 'deny' }
export interface AdminLibrary extends LibraryBase {
  grants: ({ id: string; can_manage: boolean } & Subject)[]
}
export type Gate = { id: string; label_key?: string; namespace_key?: string } & Target
export type Rule = Gate & RuleInput
export interface AdminLabel extends Label {
  namespace_id: number
}
export interface Items<T> {
  items: T[]
}
export interface TileRect {
  index: number
  x: number
  y: number
  width: number
  height: number
}
export type ArchiveList = Items<Archive> & { total: number; next_cursor?: string }
export type Pagination = { limit?: number; offset?: number }
export type JobStatus = 'queued' | 'running' | 'succeeded' | 'failed' | 'cancelled'
export interface CacheStats {
  used_bytes: number
  quota_bytes: number
  recipe_count: number
  blob_count: number
  thumb_recipe_count: number
}
export interface ClearCacheResult {
  removed_recipes: number
  removed_blobs: number
  freed_bytes: number
}
export interface BackupStats {
  libraries: number
  archives: number
  labels: number
  categories: number
  users: number
  groups: number
}
export interface JobDTO {
  id: string
  library_id?: string
  archive_id?: string
  kind: string
  status: JobStatus
  progress: number
  attempt: number
  max_attempts: number
  cancel_requested: boolean
  result?: Record<string, unknown>
  error_code?: string
  created_at: string
  updated_at: string
  finished_at?: string
}
export type Visibility = 'personal' | 'shared' | 'global'
export type Memberships = { counts: Record<string, number> }
export type BatchResult = { updated: number }
export interface CategoryInput {
  library_id: string
  visibility: Visibility
  kind: 'static' | 'dynamic'
  name: string
  enabled?: boolean
  query?: string
}
export interface CategoryDTO extends Omit<CategoryInput, 'query'> {
  id: string
  owner_user_id?: string
  enabled: boolean
  query_text?: string
  query_ast?: Record<string, unknown>
  archive_count: number
  can_edit: boolean
  row_version: number
  created_at: string
}
export type Settings = Record<string, unknown>
export interface Preferences {
  reader_settings: Settings
  ui_settings: Settings
  row_version: number
}
export interface ArchiveReaderSettings {
  settings: Settings
  row_version: number
}
export interface ImportPreviewDTO {
  run_id: string
  source_id: string
  library_id: string
  status: 'preview'
  summary: {
    total_archives: number
    matched_by_sha1: number
    matched_by_filename: number
    unmatched: number
    ambiguous: number
    total_labels: number
    total_categories: number
  }
  matched_samples: unknown[]
  unmatched_samples: unknown[]
  category_previews: unknown[]
}
export interface ImportApplyOptions {
  import_categories?: boolean
  category_visibility?: Visibility
  enable_categories?: boolean
}
export interface ImportApplyDTO {
  run_id: string
  status: 'succeeded'
  archives_tagged: number
  labels_added: number
  categories_imported: number
  categories_skipped: number
  untag_removed: number
}
export interface ImportRunSummaryDTO {
  run_id: string
  source_id: string
  library_id: string
  status: string
  created_at: string
}
