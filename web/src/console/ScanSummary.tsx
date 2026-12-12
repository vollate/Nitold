import type { Scan } from '../api/types'
import { useI18n } from '../i18n'

type Summary = Partial<Omit<Scan, 'library_id'>>
const maxErrors = 100
const count = (value: unknown) =>
  typeof value === 'number' && Number.isSafeInteger(value) && value >= 0 ? value : undefined

// A running snapshot has counters only. A historical or redacted terminal
// result may have no details; don't imply that hidden errors can be expanded.
export function scanSummary(result: Record<string, unknown>): Summary {
  return {
    discovered: count(result.discovered) ?? count(result.total),
    created: count(result.created),
    updated: count(result.updated),
    skipped: count(result.skipped),
    failed: count(result.failed),
    errors_omitted: count(result.errors_omitted),
    errors: Array.isArray(result.errors)
      ? result.errors.slice(0, maxErrors).filter((s): s is string => typeof s === 'string')
      : undefined,
  }
}

export function ScanSummary({ report }: { report: Summary }) {
  const { t } = useI18n()
  const { failed } = report
  const errors = report.errors?.slice(0, maxErrors)
  const omitted = Math.max(report.errors_omitted ?? 0, (failed ?? 0) - (errors?.length ?? 0))
  return (
    <>
      <p>
        {t('libraries.counts', {
          discovered: report.discovered ?? '—',
          created: report.created ?? '—',
          updated: report.updated ?? '—',
          skipped: report.skipped ?? '—',
          failed: failed ?? '—',
        })}
      </p>
      {errors && omitted > 0 && (
        <p>
          {t('libraries.errorsTruncated', {
            total: failed ?? errors.length + omitted,
            shown: errors.length,
          })}
        </p>
      )}
      {!!errors?.length && (
        <details>
          <summary>{t('libraries.errors')}</summary>
          <ul>
            {errors.map((e, i) => (
              <li key={i}>{e}</li>
            ))}
          </ul>
        </details>
      )}
    </>
  )
}
