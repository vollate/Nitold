import { useId } from 'react'
import { objectJSON, schemaFields } from './pluginSchema'

// The JSON draft is the source of truth in both modes, including unknown properties.
export function SchemaEditor({
  schema,
  text,
  change,
}: {
  schema: Record<string, unknown>
  text: string
  change: (text: string) => void
}) {
  const prefix = useId()
  const fields = schemaFields(schema)
  if (!fields.length) return null
  const values = objectJSON(text)
  function update(name: string, value: unknown) {
    change(JSON.stringify({ ...values, [name]: value }, null, 2))
  }
  return (
    <div className="plugin-schema-grid">
      {fields.map(({ name, label, description, kind, options }, index) => {
        const id = prefix + index,
          desc = description ? id + '-help' : undefined,
          value = values?.[name]
        return (
          <div key={name}>
            <label htmlFor={id} className={kind === 'boolean' ? 'check' : undefined}>
              {kind === 'boolean' && (
                <input
                  id={id}
                  type="checkbox"
                  aria-describedby={desc}
                  checked={value === true}
                  onChange={(e) => update(name, e.target.checked)}
                />
              )}
              {label}
            </label>
            {kind === 'enum' ? (
              <select
                id={id}
                aria-describedby={desc}
                value={typeof value === 'string' ? value : ''}
                onChange={(e) => update(name, e.target.value)}
              >
                {(typeof value !== 'string' || !options?.includes(value)) && (
                  <option hidden value="" />
                )}
                {options?.map((v) => (
                  <option key={v}>{v}</option>
                ))}
              </select>
            ) : (
              kind !== 'boolean' && (
                <input
                  id={id}
                  aria-describedby={desc}
                  type={kind === 'string' ? 'text' : 'number'}
                  step={kind === 'integer' ? 1 : kind === 'number' ? 'any' : undefined}
                  value={typeof value === 'string' || typeof value === 'number' ? value : ''}
                  onChange={(e) =>
                    update(
                      name,
                      kind === 'string'
                        ? e.target.value
                        : e.target.value === ''
                          ? undefined
                          : e.target.valueAsNumber,
                    )
                  }
                />
              )
            )}
            {description && <small id={desc}>{description}</small>}
          </div>
        )
      })}
    </div>
  )
}
