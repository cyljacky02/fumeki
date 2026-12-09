import { useState } from 'react'
import { APIError, list, request } from './api'
import type { Registry } from './api'
import { Card, Empty, Failure, Notice, PageHeading, Tag, useAction, useQuery } from './shared'

const format = '{\n  "systems": [\n    {\n      "name": "System name",\n      "aliases": [],\n      "description": "What this system supports",\n      "keywords": [],\n      "primary_owner": {"name": "Primary owner"},\n      "alternate_owners": []\n    }\n  ]\n}'

export function RegistryScreen({ csrf }: { csrf: string }) {
  const registry = useQuery<Registry>('/registry')
  const [input, setInput] = useState('')
  const [imported, setImported] = useState<Registry>()
  const [fileError, setFileError] = useState<unknown>()
  const save = useAction()
  const value = imported ?? registry.data
  const missing = registry.error instanceof APIError && registry.error.status === 404
  return <>
    <PageHeading eyebrow="Reference data" title="System Registry" description="Use the current system and owner mapping when reviewing assignments. Each import creates a revision." />
    <div className="grid registry-grid">
      <Card title="Import a revision">
        <form className="form" onSubmit={event => {
          event.preventDefault()
          void save.run(async () => {
            let source: unknown
            try { source = JSON.parse(input) } catch { throw new Error('Enter valid JSON before importing.') }
            if (!source || typeof source !== 'object' || !('systems' in source) || !Array.isArray(source.systems)) {
              throw new Error('Enter a JSON object with a systems array.')
            }
            setImported(await request<Registry>('/registry', { body: source, csrf }))
            registry.reload()
            setInput('')
          })
        }}>
          <label>Open a JSON file <input type="file" accept=".json,application/json" onChange={event => {
            const file = event.currentTarget.files?.[0]
            if (!file) return
            setFileError(undefined)
            void file.text().then(setInput, setFileError)
          }} /></label>
          <Failure error={fileError} />
          <label>Registry JSON <textarea rows={9} value={input} onChange={event => setInput(event.currentTarget.value)} placeholder={format} required spellCheck={false} /></label>
          <details><summary>Import format</summary><pre className="code-block">{format}</pre><p className="small">Use an existing stable <code>id</code> when renaming a system or owner.</p></details>
          <div><button disabled={save.busy}>{save.busy ? 'Importing…' : 'Import Registry'}</button></div>
          <Failure error={save.error} />
          {imported && <Notice tone="good">Revision {imported.id} imported.</Notice>}
        </form>
      </Card>
      <Card title="Current revision" action={value && <Tag>Revision {value.id}</Tag>}>
        {registry.loading && !value && <Notice>Loading Registry…</Notice>}
        {!missing && <Failure error={registry.error} retry={registry.reload} />}
        {(missing || (value && !list(value.systems).length)) && !list(value?.systems).length && <Empty>There are no systems in the current Registry.</Empty>}
        <ul className="records">{list(value?.systems).map(system => <li key={system.id ?? system.name}>
          <strong>{system.name}</strong>{system.description && <p>{system.description}</p>}
          <dl className="facts compact">
            <div><dt>Primary owner</dt><dd>{system.primary_owner?.name || '—'}</dd></div>
            <div><dt>Alternate owners</dt><dd>{list(system.alternate_owners).map(owner => owner.name).join(', ') || '—'}</dd></div>
            <div><dt>Aliases</dt><dd>{list(system.aliases).join(', ') || '—'}</dd></div>
            <div><dt>Keywords</dt><dd>{list(system.keywords).join(', ') || '—'}</dd></div>
          </dl>
        </li>)}</ul>
      </Card>
    </div>
  </>
}
