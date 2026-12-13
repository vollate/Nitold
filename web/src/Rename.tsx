import { useState } from 'react'
import { useMutation } from '@tanstack/react-query'
import { useI18n, type MessageKey } from './i18n'
import { Dialog, ErrorBox, useRequiredFieldMessages } from './ui'
import { Pencil } from './ui/Icons'

export default function Rename({
  value,
  label,
  save,
  compact = false,
}: {
  value: string
  compact?: boolean
  label: MessageKey
  save: (name: string) => Promise<void>
}) {
  const { t } = useI18n()
  const fieldMessages = useRequiredFieldMessages()
  const [draft, setDraft] = useState<string | null>(null)
  const rename = useMutation({ mutationFn: save, onSuccess: () => setDraft(null) })
  const trigger = (
    <button
      type="button"
      title={t('common.rename')}
      aria-haspopup={compact ? 'dialog' : undefined}
      aria-label={t('common.renameItem', { name: value })}
      onClick={() => {
        rename.reset()
        setDraft(value)
      }}
    >
      {compact ? <Pencil size={15} /> : t('common.rename')}
    </button>
  )
  if (draft === null) return trigger
  const name = draft.trim()
  const form = (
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
      <div className="actions dialog-actions">
        <button
          type="button"
          className="ghost"
          disabled={rename.isPending}
          onClick={() => setDraft(null)}
        >
          {t('common.cancel')}
        </button>
        <button className="primary" disabled={rename.isPending || !name || name === value}>
          {t('common.save')}
        </button>
      </div>
    </form>
  )
  return compact ? (
    <>
      {trigger}
      <Dialog
        title={t('common.renameItem', { name: value })}
        close={() => setDraft(null)}
        busy={rename.isPending}
      >
        {form}
      </Dialog>
    </>
  ) : (
    form
  )
}
