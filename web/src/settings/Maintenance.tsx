import { useQuery } from '@tanstack/react-query'
import { api } from '../api/client'
import { useLibraries } from '../console/shared'
import type { LibraryBase } from '../api/types'
import { useI18n, type MessageKey } from '../i18n'

export type ScopeLibrary = Pick<LibraryBase, 'id' | 'name'>

export function useMaintenanceLibraries(isAdmin: boolean) {
  const admin = useLibraries(isAdmin)
  const manager = useQuery({ queryKey: ['libraries'], queryFn: api.libraries, enabled: !isAdmin })
  const { error, refetch } = isAdmin ? admin : manager
  const libraries = isAdmin ? admin.data?.items : manager.data?.items.filter((l) => l.can_manage)
  return { libraries, error, refetch }
}

export function LibraryScope({
  libraries,
  allowAll,
  value,
  onChange,
}: {
  libraries: ScopeLibrary[]
  allowAll: boolean
  value: string
  onChange: (value: string) => void
}) {
  const { t } = useI18n()
  return (
    <label>
      {t('policies.scope')}
      <select value={value} onChange={(e) => onChange(e.target.value)}>
        {allowAll && <option value="">{t('shell.allLibraries')}</option>}
        {libraries.map((l) => (
          <option key={l.id} value={l.id}>
            {l.name}
          </option>
        ))}
      </select>
    </label>
  )
}

export function StatGrid({ entries }: { entries: [MessageKey, number][] }) {
  const { t, locale } = useI18n()
  return (
    <dl className="maintenance-stats">
      {entries.map(([key, value]) => (
        <div key={key}>
          <dt>{t(key)}</dt>
          <dd>{value.toLocaleString(locale)}</dd>
        </div>
      ))}
    </dl>
  )
}
