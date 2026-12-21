import type { PluginLog } from '../api/types'
import type { MessageKey, Translate } from '../i18n/types'

type Fields = NonNullable<PluginLog['fields']>
type Labels = Readonly<Record<string, MessageKey>>

function label(map: Labels, value: unknown) {
  return typeof value === 'string' && Object.hasOwn(map, value) ? map[value] : undefined
}

export function isLookup(log: PluginLog) {
  return log.message === 'NeoEHentai lookup' || log.message === 'NeoEHentai lookup failed'
}

const stages: Labels = {
  input: 'step.input',
  archive: 'step.archive',
  source: 'step.source',
  gid: 'step.gid',
  title: 'step.title',
  cover: 'step.cover',
  cover_hash: 'step.hash',
  cover_upload: 'step.upload',
  gdata: 'step.gdata',
  lookup: 'step.lookup',
  search: 'step.lookup',
}
const events: Labels = {
  start: 'step.start',
  hit: 'step.hit',
  miss: 'step.miss',
  skip: 'step.skip',
  fallback: 'step.fallback',
  error: 'jobs.status.failed',
  no_match: 'step.miss',
}
const reasons: Labels = {
  empty: 'step.empty',
  unfiltered_empty: 'step.filtered',
  search_warning: 'step.warning',
  ambiguous: 'step.ambiguous',
  title_mismatch: 'step.mismatch',
  gid_mismatch: 'step.wrongId',
  without_language: 'step.relax',
  alternate_query: 'step.shorten',
  query_too_long: 'step.long',
  missing_title: 'step.missing',
  conflicting_sources: 'step.conflict',
  not_enabled: 'step.disabled',
  cover_hash_miss: 'step.tryUpload',
  cover_no_match: 'step.tryTitle',
  title_no_match: 'step.tryCover',
  cover_permission_denied: 'plugin.coverDenied',
  cover_unavailable: 'plugin.coverUnavailable',
  cover_sdk_unavailable: 'plugin.coverUpdate',
  thumbnail_unavailable: 'plugin.thumbnailUnavailable',
}
const failures: Labels = {
  invalid_search_results: 'failure.structure',
  invalid_search_response: 'failure.response',
  authentication_required: 'errors.auth_failed',
  access_denied: 'failure.denied',
  rate_limited: 'failure.rate',
  network_timeout: 'failure.timeout',
  network_error: 'errors.network_error',
  query_too_long: 'failure.long',
  invalid_language_filter: 'failure.language',
  api_error: 'failure.api',
  gallery_error: 'failure.gallery',
  invalid_gallery_reference: 'plugin.invalidUrl',
  request_denied: 'failure.grants',
  bound_request_denied: 'failure.bound',
  login_unavailable: 'errors.login_unavailable',
  http_error: 'failure.upstream',
  upstream_error: 'failure.upstream',
  metadata_unavailable: 'failure.archive',
  invalid_json: 'failure.metadata',
  invalid_payload: 'failure.metadata',
  invalid_metadata: 'failure.metadata',
  identity_mismatch: 'failure.gallery',
}
const pageFailures: Labels = {
  cloudflare_challenge: 'failure.challenge',
  ban_notice: 'failure.rate',
  sad_panda: 'failure.panda',
  login_page: 'errors.auth_failed',
  login_redirect: 'errors.auth_failed',
  missing_search_form: 'failure.form',
  no_glink_rows: 'failure.structure',
  links_wrong_host: 'failure.links',
  invalid_gallery_links: 'failure.links',
  parse_exception: 'failure.parser',
  empty_body: 'failure.empty',
  empty: 'failure.noResults',
  unfiltered_empty: 'failure.noResults',
  search_warning: 'failure.warning',
}

export function failureAdvice(t: Translate, logs?: PluginLog[], code?: string | null) {
  const f = Array.isArray(logs)
    ? logs.filter((l) => l?.level === 'error').at(-1)?.fields
    : undefined
  const key =
    label(pageFailures, f?.reason) ??
    label(pageFailures, f?.pageKind) ??
    label(failures, f?.code) ??
    label(failures, code)
  return key && t(key)
}

function conditions(t: Translate, f: Fields) {
  const parts: string[] = []
  if (f.host === 'exhentai.org') parts.push('ExHentai')
  if (f.host === 'e-hentai.org' || f.host === 'upld.e-hentai.org') parts.push('E-Hentai')
  if (f.reference === 'title_or_filename') parts.push(t('step.filename'))
  if (f.simplified || f.variant === 2) parts.push(t('step.short'))
  if (typeof f.languageFiltered === 'boolean')
    parts.push(t(f.languageFiltered ? 'step.language' : 'step.anyLanguage'))
  if (f.artistFiltered) parts.push(t('step.artist'))
  if (typeof f.expunged === 'boolean') parts.push(t(f.expunged ? 'step.expunged' : 'step.normal'))
  if (f.hasSearchWarn && f.reason !== 'search_warning') parts.push(t('step.warning'))
  if (typeof f.candidates === 'number') parts.push(t('step.candidates', { count: f.candidates }))
  return parts.join(' · ')
}

export function runSteps(t: Translate, entries: PluginLog[]) {
  return entries.flatMap((log, i) => {
    const { level, message } = log
    const f = log.fields ?? {}
    const stage = label(stages, f.stage)
    const event = label(events, f.event)
    if (!isLookup(log) || !stage || !event) {
      return [{ level, badge: t(`step.${level}`), text: message, detail: conditions(t, f) }]
    }
    // Collapse only adjacent start/result pairs. Keep a dangling start on timeout.
    const next = entries[i + 1]
    if (
      f.event === 'start' &&
      next &&
      isLookup(next) &&
      next.fields?.stage === f.stage &&
      ['hit', 'miss', 'error', 'skip'].includes(String(next.fields?.event))
    )
      return []
    const prev = entries[i - 1]
    const start =
      prev && isLookup(prev) && prev.fields?.stage === f.stage && prev.fields?.event === 'start'
        ? prev.fields
        : {}
    const reason = f.event !== 'error' && label(reasons, f.reason ?? f.code ?? f.pageKind)
    const text = [t(stage), reason && t(reason)].filter(Boolean).join(' · ')
    const badge = f.event === 'hit' && f.stage === 'gdata' ? t('step.received') : t(event)
    return [{ level, badge, text, detail: conditions(t, { ...start, ...f }) }]
  })
}
