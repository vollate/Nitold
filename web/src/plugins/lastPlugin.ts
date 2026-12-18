import { useSyncExternalStore } from 'react'
import type { RunnableConfigList } from '../api/types'

const key = (userId: string) => `nitold.lastPluginConfig.${userId}`
const changed = 'nitold:last-plugin-change'

export function lastPluginId(userId: string) {
  try {
    return localStorage.getItem(key(userId)) || null
  } catch {
    return null
  }
}

export function rememberPlugin(userId: string, id: string) {
  try {
    localStorage.setItem(key(userId), id)
  } catch {
    // A blocked storage write must not turn a successful run into an error.
    return
  }
  window.dispatchEvent(new Event(changed))
}

function subscribe(notify: () => void) {
  window.addEventListener(changed, notify)
  window.addEventListener('storage', notify)
  return () => {
    window.removeEventListener(changed, notify)
    window.removeEventListener('storage', notify)
  }
}

export function useLastPlugin(userId: string) {
  return useSyncExternalStore(
    subscribe,
    () => lastPluginId(userId),
    () => null,
  )
}

export function pluginChoices(
  data: RunnableConfigList | undefined,
  targets: { library_id: string }[],
  lastId: string | null,
) {
  const eligible = (data?.items ?? []).filter(
    (c) =>
      c.enabled &&
      !c.types?.includes('login') &&
      (!c.library_id || targets.every((a) => a.library_id === c.library_id)),
  )
  const last = eligible.find((c) => c.id === lastId)
  const runtime = data?.runtime
  const quick =
    targets.length &&
    runtime?.enabled !== false &&
    runtime?.available !== false &&
    !last?.input_schema?.required?.length
      ? last
      : undefined
  return { eligible, preferred: last ?? eligible[0], quick }
}
