import { useState, useSyncExternalStore } from 'react'
import { completedReopenModes, type CompletedReopen } from '../browser/display'
import { useCompletedReopen } from '../browser/preferences'
import LocalProgressToggle from '../reader/LocalProgressToggle'
import {
  clearLocalProgress,
  countLocalProgress,
  subscribeLocalProgress,
} from '../reader/localProgress'
import { useMutation, useQuery } from '@tanstack/react-query'
import { api } from '../api/client'
import { useConfirmation } from '../console/shared'
import { useI18n } from '../i18n'
import { ErrorBox, Loading } from '../ui'
import { ReaderFields } from '../reader/SettingsPanel'
import type { ReaderPreferences } from '../reader/preferences'
import { readerSettings, settingChange, type ReaderSettings } from '../reader/settings'
import {
  clearDeviceReaderSettings,
  readDeviceReaderSettings,
  writeDeviceReaderSettings,
} from '../reader/deviceSettings'

export default function ReaderDefaults({
  userId,
  preferences,
}: {
  userId: string
  preferences: ReaderPreferences
}) {
  const account = useQuery({
    queryKey: ['settings-reader-defaults'],
    staleTime: 0,
    gcTime: 0,
    queryFn: async () => {
      // A journaled offline edit is newer than the cloud snapshot. If its write
      // is in flight, don't mount the editor with what preceded that write.
      await preferences.flush().catch(() => {})
      return preferences.pending ?? readerSettings((await api.getPreferences()).reader_settings)
    },
  })
  if (!account.data)
    return account.error ? <ErrorBox error={account.error} retry={account.refetch} /> : <Loading />
  return <Editors userId={userId} initial={account.data} preferences={preferences} />
}

function Editors({
  userId,
  initial,
  preferences,
}: {
  userId: string
  initial: ReaderSettings
  preferences: ReaderPreferences
}) {
  const { t } = useI18n()
  const { confirm, dialog } = useConfirmation()
  const { completedReopen, setCompletedReopen } = useCompletedReopen()
  const count = useSyncExternalStore(subscribeLocalProgress, () => countLocalProgress(userId))
  const clearLabel = t('reader.clearLocalProgress', { count })
  const [account, setAccount] = useState(initial)
  const [globalDraft, setGlobalDraft] = useState(initial)
  const [cookie, setCookie] = useState(readDeviceReaderSettings)
  const [devicePatch, setDevicePatch] = useState<Partial<ReaderSettings>>({})
  const [deviceSaved, setDeviceSaved] = useState(false)
  const device = { ...account, ...cookie, ...devicePatch }
  const active = Object.keys(cookie).length > 0
  const save = useMutation({
    mutationFn: (settings: ReaderSettings) => preferences.save(settings),
    onSuccess: (_, settings) => setAccount(settings),
  })
  return (
    <div className="stack">
      <div>
        <h2>{t('settings.tab.reader')}</h2>
        <p>{t('settings.reader.priority')}</p>
      </div>
      <div className="settings-cards">
        <section className="panel stack" aria-labelledby="global-heading">
          <h3 id="global-heading">{t('settings.reader.global')}</h3>
          <p>{t('settings.reader.globalHint')}</p>
          <fieldset className="stack" disabled={save.isPending}>
            <ReaderFields
              all
              settings={globalDraft}
              change={(patch) => {
                save.reset()
                setGlobalDraft({ ...globalDraft, ...settingChange(globalDraft, patch) })
              }}
            />
            <button
              className="primary"
              title={t('reader.saveDefaults')}
              aria-label={t('reader.saveDefaults')}
              aria-busy={save.isPending}
              onClick={() => save.mutate(globalDraft)}
            >
              {t('reader.saveDefaults.short')}
            </button>
          </fieldset>
          {save.isPending && <small role="status">{t('reader.saving')}</small>}
          {save.isSuccess && <small role="status">{t('reader.saved')}</small>}
          {save.error && <ErrorBox error={save.error} />}
          <label>
            {t('reader.completedReopen')}
            <select
              value={completedReopen}
              onChange={(e) => setCompletedReopen(e.target.value as CompletedReopen)}
            >
              {completedReopenModes.map((mode) => (
                <option key={mode} value={mode}>
                  {t(`reader.completedReopen.${mode}`)}
                </option>
              ))}
            </select>
          </label>
        </section>
        <section className="panel stack" aria-labelledby="device-heading">
          <h3 id="device-heading">{t('settings.reader.device')}</h3>
          <details className="device-defaults-disclosure" open={active}>
            <summary>{t(active ? 'reader.deviceActive' : 'settings.reader.inactive')}</summary>
            <div className="stack mt-4">
              <ReaderFields
                all
                settings={device}
                change={(patch) => {
                  setDeviceSaved(false)
                  setDevicePatch({ ...devicePatch, ...settingChange(device, patch) })
                }}
              />
              <div className="actions">
                <button
                  title={t('reader.saveDevice')}
                  aria-label={t('reader.saveDevice')}
                  onClick={() => {
                    setCookie(writeDeviceReaderSettings(device))
                    setDevicePatch({})
                    setDeviceSaved(true)
                  }}
                >
                  {t('reader.saveDevice.short')}
                </button>
                {active && (
                  <button
                    title={t('reader.clearDevice')}
                    aria-label={t('reader.clearDevice')}
                    onClick={() => {
                      clearDeviceReaderSettings()
                      setCookie({})
                      setDevicePatch({})
                      setDeviceSaved(false)
                    }}
                  >
                    {t('reader.clearDevice.short')}
                  </button>
                )}
              </div>
              {deviceSaved && <small role="status">{t('reader.deviceSaved')}</small>}
            </div>
          </details>
          <LocalProgressToggle userId={userId} />
          <small>{t('reader.localProgressHint')}</small>
          <div className="actions">
            <button
              className="danger"
              title={clearLabel}
              aria-label={clearLabel}
              disabled={!count}
              onClick={async () => {
                if (await confirm(clearLabel, t('reader.confirmClearLocalProgress', { count })))
                  clearLocalProgress(userId)
              }}
            >
              {t('reader.clearLocalProgress.short', { count })}
            </button>
          </div>
          {dialog}
        </section>
      </div>
    </div>
  )
}
