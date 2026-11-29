import type { en } from './locales/en'

export type Locale = 'en' | 'zh-CN' | 'ja'
export type LocalePreference = Locale | 'auto'
export type MessageKey = keyof typeof en
export type MessageParams = Readonly<Record<string, string | number>>
export type Translate = (key: MessageKey, params?: MessageParams) => string
