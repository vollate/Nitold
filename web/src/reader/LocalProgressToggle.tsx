import { useSyncExternalStore } from 'react'
import { useI18n } from '../i18n'
import {
  isLocalProgressEnabled,
  setLocalProgressEnabled,
  subscribeLocalProgress,
} from './localProgress'

export function useLocalProgressMode(userId: string) {
  return useSyncExternalStore(
    subscribeLocalProgress,
    () => isLocalProgressEnabled(userId),
    () => false,
  )
}

export default function LocalProgressToggle({ userId }: { userId: string }) {
  const { t } = useI18n()
  const enabled = useLocalProgressMode(userId)
  return (
    <label className="check">
      <input
        type="checkbox"
        checked={enabled}
        onChange={(e) => setLocalProgressEnabled(userId, e.target.checked)}
      />
      {t('reader.localProgress')}
    </label>
  )
}
