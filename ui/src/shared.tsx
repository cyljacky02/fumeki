import { useEffect, useRef, useState } from 'react'
import type { ReactNode } from 'react'
import { APIError, request } from './api'
import type { Command, Receipt } from './api'

export function useQuery<T>(path: string | null, pollMs?: number) {
  const [version, setVersion] = useState(0)
  const [result, setResult] = useState<{ path: string; version: number; data?: T; error?: unknown }>()
  useEffect(() => {
    if (!path) return
    const controller = new AbortController()
    let next: number | undefined
    async function load(url: string) {
      let canPoll = true
      try {
        const data = await request<T>(url, { signal: controller.signal })
        if (!controller.signal.aborted) setResult({ path: url, version, data })
      } catch (error) {
        canPoll = !(error instanceof APIError && [401, 403].includes(error.status))
        if (!controller.signal.aborted) setResult({ path: url, version, error })
      } finally {
        if (pollMs && canPoll && !controller.signal.aborted) next = window.setTimeout(() => void load(url), pollMs)
      }
    }
    void load(path)
    return () => { controller.abort(); window.clearTimeout(next) }
  }, [path, pollMs, version])
  const current = result?.path === path && result?.version === version ? result : undefined
  return { data: current?.data, error: current?.error, loading: !!path && !current, reload: () => setVersion(n => n + 1) }
}

export function useAction() {
  const running = useRef(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>()
  async function run(action: () => Promise<void>) {
    if (running.current) return
    running.current = true
    setBusy(true)
    setError(undefined)
    try {
      await action()
    } catch (failure) {
      setError(failure)
    } finally {
      running.current = false
      setBusy(false)
    }
  }
  return { run, busy, error }
}

export function useCommit(csrf: string) {
  const action = useAction()
  const attempt = useRef<{ command: string; key: string } | undefined>(undefined)
  function commit(command: Command, onSuccess: (receipt: Receipt) => void) {
    return action.run(async () => {
      const serialized = JSON.stringify(command)
      const key = attempt.current?.command === serialized ? attempt.current.key : crypto.randomUUID()
      attempt.current = { command: serialized, key }
      const receipt = await request<Receipt>('/cases/commit', { body: { ...command, idempotency_key: key }, csrf })
      attempt.current = undefined
      onSuccess(receipt)
    })
  }
  return { ...action, commit }
}

export function Notice({ children, tone = 'info' }: { children: ReactNode; tone?: 'info' | 'good' | 'warning' | 'error' }) {
  return <div className={`notice ${tone}`} role={tone === 'error' ? 'alert' : 'status'}>{children}</div>
}

export function Failure({ error: errorValue, retry }: { error: unknown; retry?: () => void }) {
  if (!errorValue) return null
  const error = errorValue instanceof APIError ? errorValue : undefined
  const status = error?.status ?? 0
  const differences = error?.differences ?? []
  const sessionRequired = status === 401 || (status === 403 && error?.message === 'valid session token required')
  const label = differences.length ? 'Stale decision' : sessionRequired ? 'Session required' : [403, 412, 422, 424, 429, 503].includes(status) ? 'Blocked' : status === 409 ? 'Conflict' : 'Request failed'
  return <Notice tone="error">
    <strong>{label}</strong>
    <p>{errorValue instanceof Error ? errorValue.message : String(errorValue)}</p>
    {sessionRequired && <p>Reload this page and enter the local session key.</p>}
    {!!differences.length && <ul>{differences.map((difference, index) => <li key={index}>{labelFor(difference.aspect)} · expected {display(difference.expected_id ?? difference.expected)}, now {display(difference.actual_id ?? difference.actual)}</li>)}</ul>}
    {retry && <button className="secondary" type="button" onClick={retry}>Retry</button>}
  </Notice>
}

export function PageHeading({ eyebrow, title, description, children }: { eyebrow: string; title: string; description?: string; children?: ReactNode }) {
  return <header className="page-heading"><div><p className="eyebrow">{eyebrow}</p><h1>{title}</h1>{description && <p className="description">{description}</p>}</div>{children}</header>
}

export function Card({ title, children, action }: { title: string; children: ReactNode; action?: ReactNode }) {
  return <section className="card"><header className="card-heading"><h2>{title}</h2>{action}</header>{children}</section>
}

export function Tag({ children, tone = '' }: { children: ReactNode; tone?: 'good' | 'warning' | 'blue' | '' }) {
  return <span className={`tag ${tone}`}>{children}</span>
}

export function Empty({ children }: { children: ReactNode }) {
  return <p className="empty">{children}</p>
}

export function labelFor(value: string): string {
  if (!value) return 'Unknown'
  if (value === 'ai') return 'AI'
  return value.replaceAll('_', ' ').replace(/^./, letter => letter.toUpperCase())
}

export function display(value: unknown): string {
  if (value === null || value === undefined || value === '') return '—'
  if (typeof value === 'boolean') return value ? 'Yes' : 'No'
  if (typeof value === 'object') return JSON.stringify(value)
  return String(value)
}

export function dateTime(value?: string) {
  if (!value || value.startsWith('0001-')) return '—'
  const date = new Date(value)
  return Number.isNaN(date.valueOf()) ? value : date.toLocaleString()
}

export function OutlookLink({ value }: { value?: string }) {
  if (!value) return null
  try {
    const url = new URL(value)
    if (url.protocol !== 'https:' || url.username || url.password || url.port || !['outlook.office.com', 'outlook.office365.com', 'outlook.live.com', 'outlook.cloud.microsoft'].includes(url.hostname)) return null
    return <a href={url.href} target="_blank" rel="noopener noreferrer">Open original in Outlook ↗</a>
  } catch {
    return null
  }
}
