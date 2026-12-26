import { useId } from 'react'
import { useI18n } from '../i18n'
import { pluginOptions, type OptionField } from './pluginOptions'
import { objectJSON, schemaFields } from './pluginSchema'

// The JSON draft is the source of truth in both modes, including unknown properties.
export function SchemaEditor({
  pluginKey,
  schema,
  text,
  change,
}: {
  pluginKey?: string
  schema: Record<string, unknown>
  text: string
  change: (text: string) => void
}) {
  const { t } = useI18n()
  const fields = schemaFields(schema)
  if (!fields.length) return null
  const values = objectJSON(text)
  function update(name: string, value: unknown) {
    // Editing search order must not inadvertently toggle a legacy cover search.
    if (pluginKey === 'org.nitold.neo-ehentai' && name === 'searchByCoverFirst')
      values.useCoverSearch ??= values.searchByCoverFirst ?? false
    change(JSON.stringify({ ...values, [name]: value }, null, 2))
  }
  const groups = pluginOptions(pluginKey, fields, values, t).map(({ title, summary, fields }) => {
    const grid = <FieldGrid key="fields" fields={fields} update={update} />
    return title ? (
      <details
        key={fields[0].name}
        className="plugin-options"
        onInvalidCapture={(event) => {
          event.currentTarget.open = true
        }}
      >
        <summary>
          <span>{title}</span>
          <small>{summary}</small>
        </summary>
        {grid}
      </details>
    ) : (
      grid
    )
  })
  return groups.length > 1 ? <div>{groups}</div> : groups
}

function FieldGrid({
  fields,
  update,
}: {
  fields: OptionField[]
  update: (name: string, value: unknown) => void
}) {
  const prefix = useId()
  return (
    <div className="plugin-schema-grid">
      {fields.map(({ name, label, description, kind, options, value, disabled }, index) => {
        const id = prefix + index,
          desc = description ? id + '-help' : undefined
        return (
          <div key={name}>
            <label htmlFor={id} className={kind === 'boolean' ? 'check' : undefined}>
              {kind === 'boolean' && (
                <input
                  id={id}
                  type="checkbox"
                  disabled={disabled}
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
