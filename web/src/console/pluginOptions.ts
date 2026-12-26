import type { MessageKey, Translate } from '../i18n/types'
import type { SchemaField } from './pluginSchema'

const search = [
  'useExhentai',
  'strictMatch',
  'includeExpunged',
  'searchByGid',
  'stripBrackets',
  'languageFilter',
  'extraCategories',
] as const
const cover = ['useCoverSearch', 'searchByCoverFirst', 'allowCoverUpload'] as const
const tags = [
  'includeSourceTag',
  'includeCategoryTag',
  'includeUploaderTag',
  'includeTimestampTag',
  'includeRatingTag',
] as const
const title = ['overwriteTitle', 'useJapaneseTitle', ...tags] as const
const builtins = {
  'org.nitold.neo-ehentai': [...search, ...cover, ...title],
  'org.nitold.date-added': ['namespace', 'overwrite'],
  'org.nitold.eh-login': ['verifyExhentai'],
} as const
type Option = (typeof builtins)[keyof typeof builtins][number]

const help: Partial<Record<Option, MessageKey>> = {
  verifyExhentai: 'plugin.help.verifyExhentai',
  useExhentai: 'plugin.help.useExhentai',
  strictMatch: 'plugin.help.strictMatch',
  stripBrackets: 'plugin.help.stripBrackets',
  languageFilter: 'plugin.help.languageFilter',
  extraCategories: 'plugin.help.extraCategories',
  useCoverSearch: 'plugin.help.useCoverSearch',
  allowCoverUpload: 'plugin.help.allowCoverUpload',
}

export type OptionField = SchemaField & { value: unknown; disabled?: boolean }
type Section = {
  title?: string
  summary?: string
  fields: OptionField[]
}

export function pluginOptions(
  pluginKey: string | undefined,
  fields: SchemaField[],
  values: Record<string, unknown>,
  t: Translate,
): Section[] {
  const generic = () => [
    { fields: fields.map((field) => ({ ...field, value: values[field.name] })) },
  ]
  if (!pluginKey || !Object.hasOwn(builtins, pluginKey)) return generic()
  const names: readonly Option[] = builtins[pluginKey as keyof typeof builtins]
  const byName = new Map(fields.map((field) => [field.name, field]))
  // Older versions and plugins with a different schema retain their own labels and order.
  if (fields.length !== names.length || !names.every((name) => byName.has(name))) return generic()
  function localize(name: Option) {
    const field = byName.get(name)!
    const hint = help[name]
    return {
      ...field,
      label: t(`plugin.field.${name}`),
      description: hint ? t(hint) : undefined,
      value:
        values[name] ??
        (field.kind === 'boolean' || field.kind === 'enum' ? field.defaultValue : undefined),
    }
  }
  if (pluginKey !== 'org.nitold.neo-ehentai') return [{ fields: names.map(localize) }]

  const value = (name: Option) => values[name] ?? byName.get(name)?.defaultValue
  const changed = (name: Option) => value(name) !== byName.get(name)?.defaultValue
  const custom = (items: readonly Option[]) =>
    items.some(changed) ? ' · ' + t('plugin.options.custom') : ''
  const count = tags.filter(value).length
  const tagCount = count === 1 ? t('plugin.options.singleTag') : t('plugin.options.tags', { count })
  const titleMode = value('overwriteTitle')
    ? t('plugin.field.overwriteTitle')
    : t('plugin.options.keepTitle')

  // The runner treats the old cover-first flag as opt-in when the newer switch is absent.
  const enabled = values.useCoverSearch ?? values.searchByCoverFirst ?? false
  const retained = !enabled && (changed('allowCoverUpload') || changed('searchByCoverFirst'))
  const coverFields: OptionField[] = [{ ...localize('useCoverSearch'), value: enabled }]
  let coverSummary = t('plugin.options.coverOff')
  if (enabled || retained)
    coverFields.push(...cover.slice(1).map((name) => ({ ...localize(name), disabled: !enabled })))
  if (retained) {
    coverSummary = t('plugin.options.coverPaused')
    coverFields[0].description = t('plugin.help.coverPaused')
  } else if (enabled) {
    coverSummary = t(
      value('allowCoverUpload') ? 'plugin.options.coverUpload' : 'plugin.options.coverHash',
    )
    if (!value('searchByCoverFirst')) coverSummary += ' · ' + t('plugin.options.coverLast')
  }

  return [
    {
      title: t('plugin.options.search'),
      summary: (value('useExhentai') ? 'ExHentai' : 'E-Hentai') + custom(search.slice(1)),
      fields: search.map(localize),
    },
    {
      title: t('plugin.options.cover'),
      summary: coverSummary,
      fields: coverFields,
    },
    {
      title: t('plugin.options.title'),
      summary: titleMode + ' · ' + tagCount + custom(title.slice(1)),
      fields: title.map(localize),
    },
  ]
}
