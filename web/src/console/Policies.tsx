import { useQuery } from '@tanstack/react-query'
import { admin } from '../api/client'
import type { AdminLabel, AdminLibrary, Gate, Target } from '../api/types'
import { useI18n } from '../i18n'
import { ErrorBox, Loading } from '../ui'
import {
  Form,
  SubjectSelect,
  subject,
  useActions,
  useDirectory,
  useLibraries,
  val,
  who,
} from './shared'
function Scope({ libs, labels }: { libs: AdminLibrary[]; labels: AdminLabel[] }) {
  const { t } = useI18n()
  const ns = new Map(labels.map((l) => [l.namespace_id, l.namespace]))
  return (
    <>
      <label>
        {t('policies.scope')}
        <select name="lib">
          <option value="">{t('shell.allLibraries')}</option>
          {libs.map((l) => (
            <option key={l.id} value={l.id}>
              {l.name}
            </option>
          ))}
        </select>
      </label>
      <label>
        {t('policies.target')}
        <select name="target" required defaultValue="">
          <option value="" disabled>
            {t('policies.selectTarget')}
          </option>
          <optgroup label={t('policies.tags')}>
            {labels.map((l) => (
              <option key={l.id} value={'l:' + l.id}>
                {l.normalized_key}
              </option>
            ))}
          </optgroup>
          <optgroup label={t('policies.namespaces')}>
            {[...ns].map(([id, key]) => (
              <option key={id} value={'n:' + id}>
                {key || t('policies.noNamespace')}
              </option>
            ))}
          </optgroup>
        </select>
      </label>
    </>
  )
}
function target(d: FormData): Target {
  const [kind, id] = val(d, 'target').split(':')
  return {
    library_id: val(d, 'lib') || undefined,
    ...(kind === 'l' ? { label_id: Number(id) } : { namespace_id: Number(id) }),
  }
}
export default function Policies() {
  const { t } = useI18n()
  const libraries = useLibraries(),
    { users, groups } = useDirectory(),
    labels = useQuery({ queryKey: ['admin', 'labels'], queryFn: admin.labels }),
    gates = useQuery({ queryKey: ['admin', 'gates'], queryFn: admin.gates }),
    rules = useQuery({ queryKey: ['admin', 'rules'], queryFn: admin.rules }),
    { run, busy, feedback } = useActions()
  const queries = [libraries, users, groups, labels, gates, rules],
    error = queries.find((q) => q.error)?.error
  if (error)
    return <ErrorBox error={error} retry={() => queries.forEach((q) => void q.refetch())} />
  if (!libraries.data || !users.data || !groups.data || !labels.data || !gates.data || !rules.data)
    return <Loading />
  const ls = libraries.data.items,
    us = users.data.items,
    gs = groups.data.items,
    labs = labels.data.items
  function describe(g: Gate) {
    return (
      (g.library_id
        ? ls.find((l) => l.id === g.library_id)?.name || g.library_id
        : t('shell.allLibraries')) +
      ' / ' +
      (g.label_id
        ? g.label_key || labs.find((l) => l.id === g.label_id)?.normalized_key || g.label_id
        : t('policies.namespace', { name: g.namespace_key || t('policies.default') }))
    )
  }
  return (
    <>
      {feedback}
      <fieldset className="stack" disabled={busy}>
        <div className="console-grid">
          <Form
            title={t('policies.restrict')}
            action={t('policies.addGate')}
            submit={(d) => run(() => admin.gate(target(d)))}
          >
            <p>{t('policies.hint')}</p>
            <Scope libs={ls} labels={labs} />
          </Form>
          <Form
            title={t('policies.newRule')}
            action={t('policies.addRule')}
            submit={(d) =>
              run(() =>
                admin.rule({
                  ...subject(d),
                  ...target(d),
                  effect: val(d, 'effect') as 'allow' | 'deny',
                }),
              )
            }
          >
            <SubjectSelect users={us} groups={gs} />
            <Scope libs={ls} labels={labs} />
            <label>
              {t('policies.effect')}
              <select name="effect">
                <option value="deny">{t('policies.deny')}</option>
                <option value="allow">{t('policies.allow')}</option>
              </select>
            </label>
          </Form>
        </div>
        <section className="panel">
          <h2>{t('policies.restricted')}</h2>
          <div className="chips">
            {[':untag', 'rating:r18'].map((k) => {
              const l = labs.find((l) => l.normalized_key === k),
                exists = gates.data?.items.some((g) => !g.library_id && g.label_id === l?.id && !!l)
              return (
                <button
                  disabled={!l || exists}
                  key={k}
                  onClick={() => l && run(() => admin.gate({ label_id: l.id }))}
                >
                  {t('policies.restrictGlobal', { label: k })}
                  {!l ? ` ${t('policies.missingTag')}` : exists ? ' ✓' : ''}
                </button>
              )
            })}
          </div>
          <ul className="rows">
            {gates.data.items.map((g) => (
              <li key={g.id}>
                <b>{describe(g)}</b>
                <button className="danger" onClick={() => run(() => admin.deleteGate(g.id))}>
                  {t('policies.deleteGate')}
                </button>
              </li>
            ))}
          </ul>
          {!gates.data.items.length && <p>{t('policies.noGates')}</p>}
        </section>
        <section className="panel">
          <h2>{t('policies.rules')}</h2>
          <ul className="rows">
            {rules.data.items.map((r) => (
              <li key={r.id}>
                <div>
                  <span className="badge">{t(`policies.${r.effect}`)}</span> {who(r, us, gs, t)}
                  <p>{describe(r)}</p>
                </div>
                <button className="danger" onClick={() => run(() => admin.deleteRule(r.id))}>
                  {t('policies.deleteRule')}
                </button>
              </li>
            ))}
          </ul>
          {!rules.data.items.length && <p>{t('policies.noRules')}</p>}
        </section>
      </fieldset>
    </>
  )
}
