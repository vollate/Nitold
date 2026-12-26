import type {
  InstalledPlugin,
  PluginCapabilities,
  PluginConfig,
  PluginManifest,
} from '../api/types'

function isRecord(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === 'object' && !Array.isArray(value)
}

export function objectJSON(text: string): Record<string, unknown> {
  try {
    const obj = JSON.parse(text)
    if (isRecord(obj)) return obj
  } catch {
    /* Keep parsing feedback localized. */
  }
  throw 'plugin.invalidJson'
}

export function schemaProperties(schema?: Record<string, unknown>) {
  return isRecord(schema?.properties) ? schema.properties : {}
}

export function configDefaults(schema?: Record<string, unknown>): Record<string, unknown> {
  return Object.fromEntries(
    Object.entries(schemaProperties(schema)).flatMap(([name, prop]) =>
      isRecord(prop) && Object.hasOwn(prop, 'default') ? [[name, prop.default]] : [],
    ),
  )
}

export interface SchemaField {
  name: string
  label: string
  description?: string
  kind: 'boolean' | 'enum' | 'integer' | 'number' | 'string'
  options?: string[]
  defaultValue?: unknown
}

export function schemaFields(schema?: Record<string, unknown>): SchemaField[] {
  return Object.entries(schemaProperties(schema)).flatMap(([name, prop]) => {
    if (!isRecord(prop)) return []
    const options =
      Array.isArray(prop.enum) && prop.enum.length && prop.enum.every((v) => typeof v === 'string')
        ? prop.enum
        : undefined
    const kind = options ? 'enum' : prop.type
    if (
      kind !== 'enum' &&
      kind !== 'boolean' &&
      kind !== 'integer' &&
      kind !== 'number' &&
      kind !== 'string'
    )
      return []
    const label = name
      .replace(/([a-z0-9])([A-Z])/g, '$1 $2')
      .replace(/[_-]+/g, ' ')
      .replace(/\b\w/g, (c) => c.toUpperCase())
    return [
      {
        name,
        label: typeof prop.title === 'string' ? prop.title : label,
        kind,
        ...(options && { options }),
        ...(typeof prop.description === 'string' && { description: prop.description }),
        ...(Object.hasOwn(prop, 'default') && { defaultValue: prop.default }),
      },
    ]
  })
}

export function accessLevel(capabilities: PluginCapabilities): 'r' | 'rw' {
  return (capabilities['metadata.write']?.length ?? 0) > 0 ||
    !!capabilities['labels.write']?.add ||
    !!capabilities['labels.write']?.remove
    ? 'rw'
    : 'r'
}

// Copy only the validated manifest fields, never stale grants from a stored config.
export function allDeclaredGrants(c: PluginCapabilities): PluginCapabilities {
  const grants: PluginCapabilities = {}
  if (c.http)
    grants.http = {
      domains: [...(c.http.domains ?? [])],
      methods: [...(c.http.methods ?? [])],
    }
  if (c['archive.read']) grants['archive.read'] = [...c['archive.read']]
  if (c['metadata.write']) grants['metadata.write'] = [...c['metadata.write']]
  const labels = c['labels.write']
  if (labels)
    grants['labels.write'] = {
      add: !!labels.add,
      remove: !!labels.remove,
      namespaces: [...(labels.namespaces ?? [])],
    }
  return grants
}

// Show a single opt-in when only one compatible global login exists.
export function loginProviders(
  manifest: PluginManifest,
  plugins: InstalledPlugin[],
  configs: PluginConfig[],
) {
  if (manifest.types.includes('login') || !(manifest.loginFrom || manifest.secretBindings?.length))
    return []
  return plugins.flatMap((p) => {
    if (
      !p.manifest.types.includes('login') ||
      (manifest.loginFrom && manifest.loginFrom !== p.plugin_key)
    )
      return []
    const login = configs.find((c) => c.plugin_id === p.id && c.library_id == null)
    return login
      ? [
          {
            id: login.id,
            key: p.plugin_key,
            name: p.manifest.name,
            enabled: login.enabled,
            version: p.version,
          },
        ]
      : []
  })
}

export function secretFieldSpec(property: unknown) {
  const prop = isRecord(property) ? property : {}
  return {
    description: typeof prop.description === 'string' ? prop.description : undefined,
    cookieFields:
      prop.format === 'cookie-fields' && Array.isArray(prop.fields)
        ? prop.fields.filter((key): key is string => typeof key === 'string')
        : undefined,
    requiredFields: Array.isArray(prop.requiredFields) ? prop.requiredFields : [],
  }
}

// An untouched draft leaves the stored credential alone. A replacement must be complete.
export function cookieDraft(entries: [string, string][], required: string[]) {
  if (!entries.some(([, value]) => value)) return undefined
  if (required.some((key) => !entries.some(([k, v]) => k === key && v)))
    throw 'plugin.incompleteCookie'
  return composeCookie(entries)
}

export function composeCookie(entries: [string, string][]): string {
  const pairs: string[] = []
  for (const [key, value] of entries) {
    if (!value) continue
    if (!/^[!#$%&'*+.^_`|~\w-]+$/.test(key) || /[;\r\n]/.test(value))
      throw 'plugin.invalidCookieField'
    pairs.push(`${key}=${value}`)
  }
  if (!pairs.length) throw 'common.requiredField'
  return pairs.join('; ')
}
