export type Role = 'admin' | 'manager' | 'user'
export type ReadStatus = 'unread' | 'in_progress' | 'read'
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
}
export interface Label {
  id: number
  namespace: string
  name: string
  normalized_key: string
  is_system: boolean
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
export type Sort = 'updated_at' | 'created_at' | 'title' | 'page_count' | 'last_read_at'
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
export interface BookmarkInput {
  revision_id: string
  page_no: number
  note?: string
}
export interface BookmarkDTO extends BookmarkInput {
  id: string
  archive_id: string
  note: string
  row_version: number
  created_at: string
}
export interface BookmarkWithArchiveDTO extends BookmarkDTO {
  archive: Archive
}
export interface NoteDTO {
  archive_id: string
  body: string
  row_version: number
  updated_at?: string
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
  category_visibility?: 'shared' | 'global'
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
