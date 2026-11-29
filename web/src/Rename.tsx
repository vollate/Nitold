import { useState } from 'react'
import { useMutation } from '@tanstack/react-query'
import { useI18n, type MessageKey } from './i18n'
import { ErrorBox, useRequiredFieldMessages } from './ui'

export default function Rename({
  value,
  label,
  save,
}: {
  value: string
  label: MessageKey
  save: (name: string) => Promise<void>
}) {
  const { t } = useI18n()
  const fieldMessages = useRequiredFieldMessages()
  const [draft, setDraft] = useState<string | null>(null)
  const rename = useMutation({ mutationFn: save, onSuccess: () => setDraft(null) })
  if (draft === null)
    return (
      <button
        type="button"
        aria-label={t('common.renameItem', { name: value })}
        onClick={() => {
          rename.reset()
          setDraft(value)
        }}
      >
        {t('common.rename')}
      </button>
    )
  const name = draft.trim()
  return (
    <form
      {...fieldMessages}
      className="stack"
      onSubmit={(e) => {
        e.preventDefault()
        if (name && name !== value && !rename.isPending) rename.mutate(name)
      }}
    >
      <label>
        {t(label)}
        <input
          required
          autoFocus
          disabled={rename.isPending}
          value={draft}
          onChange={(e) => setDraft(e.target.value)}
        />
      </label>
      {rename.error && <ErrorBox error={rename.error} />}
      <div className="actions">
        <button disabled={rename.isPending || !name || name === value}>{t('common.save')}</button>
        <button type="button" disabled={rename.isPending} onClick={() => setDraft(null)}>
          {t('common.cancel')}
        </button>
      </div>
    </form>
  )
}
