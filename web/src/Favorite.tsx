import { useMutation, useQueryClient } from '@tanstack/react-query'
import { api } from './api/client'
import { useI18n } from './i18n'
import { ErrorBox } from './ui'
import { Heart } from './ui/Icons'
export default function Favorite({
  id,
  value,
  update,
  compact = false,
  iconOnly = false,
}: {
  id: string
  value: boolean
  update?: (v: boolean) => void
  compact?: boolean
  iconOnly?: boolean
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
        className={iconOnly ? 'icon-btn' : undefined}
        title={t('browser.favorite')}
        aria-label={t('browser.favorite')}
        aria-pressed={!!value}
        disabled={favorite.isPending}
        onClick={() => favorite.mutate()}
      >
        {iconOnly ? <Heart filled={value} /> : value ? '♥' : '♡'}
        {!compact && !iconOnly && ' ' + t('browser.favorite')}
      </button>
      {favorite.error && <ErrorBox error={favorite.error} />}
    </div>
  )
}
