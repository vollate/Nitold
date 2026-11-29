import { useMutation, useQueryClient } from '@tanstack/react-query'
import { api } from './api/client'
import { useI18n } from './i18n'
import { ErrorBox } from './ui'
export default function Favorite({
  id,
  value,
  update,
}: {
  id: string
  value: boolean
  update?: (v: boolean) => void
}) {
  const { t } = useI18n()
  const client = useQueryClient()
  const favorite = useMutation({
    mutationFn: () => api.setFavorite(id, !value),
    onSuccess: async (r) => {
      update?.(r.is_favorite)
      await Promise.all(
        ['archives', 'categories'].map((k) => client.invalidateQueries({ queryKey: [k] })),
      )
    },
  })
  return (
    <div>
      <button
        type="button"
        aria-label={t('browser.favorite')}
        aria-pressed={!!value}
        disabled={favorite.isPending}
        onClick={() => favorite.mutate()}
      >
        {value ? '♥' : '♡'} {t('browser.favorite')}
      </button>
      {favorite.error && <ErrorBox error={favorite.error} />}
    </div>
  )
}
