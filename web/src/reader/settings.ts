const choices = {
  mode: ['single', 'double', 'webtoon'],
  direction: ['rtl', 'ltr'],
  fit: ['height', 'width', 'original'],
  preset: ['original', 'desktop'],
  webtoon_width: ['auto', '640px', '800px', '960px', '100%'],
  webtoon_fit: ['height', 'width', 'original'],
} as const

type Choices = { [K in keyof typeof choices]: (typeof choices)[K][number] }
export type ReaderSettings = Omit<Choices, 'webtoon_width' | 'webtoon_fit'> &
  Partial<Pick<Choices, 'webtoon_width' | 'webtoon_fit'>> & { cover_offset: boolean }

export function validOverrides(raw: Record<string, unknown> = {}): Partial<ReaderSettings> {
  const result: Record<string, unknown> = {}
  for (const [key, values] of Object.entries(choices)) {
    if ((values as readonly unknown[]).includes(raw[key])) result[key] = raw[key]
  }
  if (typeof raw.cover_offset === 'boolean') result.cover_offset = raw.cover_offset
  return result
}

export function readerSettings(raw?: Record<string, unknown>): ReaderSettings {
  return {
    mode: 'single',
    fit: 'height',
    preset: 'original',
    direction: 'rtl',
    cover_offset: true,
    ...validOverrides(raw),
  }
}

export function settingChange(settings: ReaderSettings, change: Partial<ReaderSettings>) {
  if (change.mode === 'webtoon')
    return {
      ...change,
      fit: settings.webtoon_fit ?? (settings.fit === 'height' ? 'width' : settings.fit),
    }
  if (settings.mode === 'webtoon' && change.fit) return { ...change, webtoon_fit: change.fit }
  return change
}
