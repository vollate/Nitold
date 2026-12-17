import { useEffect, useRef, useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { api } from '../api/client'
import type { ArchiveDetail } from '../api/types'
import { useMetadataAutoSave } from '../browser/preferences'
import { metadataPatch, pruneDraft, reconcileDraft, type MetadataDraft } from './metadataDraft'

// Keep the draft and writer alive across tab changes and drawer close/reopen.
export function useMetadataEditor(
  a: ArchiveDetail | undefined,
  update: (next: ArchiveDetail) => void,
  showDescription = true,
) {
  const client = useQueryClient()
  const { autoSave, setAutoSave } = useMetadataAutoSave()
  const [draft, setDraft] = useState<MetadataDraft>({})
  const [debounce, setDebounce] = useState(false)
  const [busy, setBusy] = useState(false)
  const [saved, setSaved] = useState(false)
  const [error, setError] = useState<unknown>()
  const inFlight = useRef(false)
  const { title, description, dirty, patch } = metadataPatch(
    a ?? { title: '', description: '' },
    draft,
    showDescription,
  )

  function change(next: MetadataDraft, text = false) {
    setDraft(next)
    setSaved(false)
    setError(null)
    setDebounce(autoSave && text && !inFlight.current)
  }

  async function save() {
    if (!a?.can_manage || inFlight.current || !Object.keys(patch).length) return
    inFlight.current = true
    setBusy(true)
    setError(null)
    setSaved(false)
    setDebounce(false)
    try {
      const next = await api.patch(a.id, patch)
      update(next)
      setDraft((current) => reconcileDraft(current, draft, patch))
      setSaved(true)
      void client.invalidateQueries({ queryKey: ['archives'] })
    } catch (e) {
      setError(e)
    } finally {
      inFlight.current = false
      setBusy(false)
    }
  }

  useEffect(() => {
    if (!a?.can_manage || busy) return
    // While saving, reverting is itself an edit against the incoming value.
    const pending = pruneDraft(a, draft)
    if (pending !== draft) {
      setDraft(pending)
      return
    }
    if (!autoSave || error || !dirty) return
    if (!debounce) {
      void save()
      return
    }
    const timer = window.setTimeout(save, 600)
    return () => window.clearTimeout(timer)
  }, [a, draft, dirty, busy, error, autoSave, debounce])

  return {
    draft,
    title,
    description,
    showDescription,
    dirty,
    busy,
    saved,
    error,
    autoSave,
    change,
    save,
    discard: () => change({}),
    flush: () => setDebounce(false),
    toggle: (value: boolean) => {
      setDebounce(false)
      if (value) setError(null)
      setAutoSave(value)
    },
  }
}

export type MetadataEditor = ReturnType<typeof useMetadataEditor>
