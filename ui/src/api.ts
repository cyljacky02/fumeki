export class APIError extends Error {
  constructor(readonly status: number, message: string, readonly differences: Difference[]) {
    super(message)
  }
}

export type Difference = { aspect: string; expected: unknown; actual: unknown; expected_id?: string; actual_id?: string }
export type Session = { csrf: string }
export type Doctor = Record<string, unknown>
export type Folder = { id: string; name: string; parent_id?: string }
export type ScopeInput = { folder_ids: string[]; days: number }
export type Scope = ScopeInput & { id: string }
export type Round = { id: string; scope_id: string; state: string; reason?: string; pages: number; items: number; window_start?: string; window_end?: string; retry_at?: string }
export type Job = { id: number; kind: string; state: string; attempts: number; reason?: string }
export type MailItem = {
  id: string
  subject: string
  sender: string
  web_link?: string
  received_at?: string
  sent_at?: string
  folder_ids?: string[] | null
  candidate: boolean
  reason?: string
}
export type Evidence = {
  item: MailItem
  logical_email_id: string
  identity_state?: string
  status: string
  reason?: string
  revision?: { id: string; body_text?: string; recorded_at?: string } | null
}
export type Issue = { slot: number; title: string; system_id: string; owner_id: string; evidence_ids: string[]; proposal_id?: string }
export type Proposal = {
  basis_id: string
  logical_email_id?: string
  mail_id?: string
  mailbox_id?: string
  kind: string
  disposition: string
  reason?: string
  issues?: Issue[] | null
}
export type Owner = { id?: string; name: string }
export type System = {
  id?: string
  name: string
  aliases?: string[] | null
  description?: string
  keywords?: string[] | null
  primary_owner?: Owner | null
  alternate_owners?: Owner[] | null
}
export type Registry = { id: number; systems?: System[] | null }
export type Fact<T> = { value: T; source: string; confirmed: boolean; version: number }
export type Fields = { title: string; system_id: string; primary_assignee_id: string; collaborator_ids: string[]; lifecycle: string }
export type MailCase = { id: string; created_at: string; updated_at: string } & { [K in keyof Fields]: Fact<Fields[K]> }
export type CaseMail = { id: string; subject: string; sender: string; outlook_url?: string; event_time?: string; evidence_revision?: string }
export type CaseLink = { mail: CaseMail; role: string; state: string; source: string; confirmed: boolean; event_time?: string; recorded_at?: string; commit_sequence?: number }
export type Operation = {
  id: number
  kind?: string
  basis_id?: string
  decision_basis_id?: string
  actor?: unknown
  actor_id?: string
  reason?: string
  source?: string
  event_time?: string
  recorded_at?: string
  commit_sequence?: number
}
export type CaseDetail = {
  case: MailCase
  links?: CaseLink[] | null
  observed_replies?: CaseLink[] | null
  link_history?: CaseLink[] | null
  operations?: Operation[] | null
  events?: Record<string, unknown>[] | null
  corrections?: Record<string, unknown>[] | null
  annotations?: Record<string, unknown>[] | null
}
export type Command = {
  kind: 'create' | 'update' | 'link_email' | 'confirm_reply' | 'reject_reply' | 'verify'
  case_id?: string
  mail_id?: string
  proposal_id?: string
  reason: string
  fields?: Partial<Fields>
  expected_versions?: Record<string, number>
  correction?: boolean
  verify?: boolean
  review_operation_id?: number
}
export type Receipt = { case_id: string; operation_id: number; commit_sequence: number; replay: boolean }

const csrfStorageKey = 'mailops.csrf'

export function sessionToken() {
  return sessionStorage.getItem(csrfStorageKey)
}

export function storeSession(token?: string) {
  if (token) sessionStorage.setItem(csrfStorageKey, token)
  else sessionStorage.removeItem(csrfStorageKey)
}

export async function request<T>(path: string, { body, csrf, signal, method = body === undefined ? 'GET' : 'POST' }: {
  body?: unknown
  csrf?: string
  signal?: AbortSignal
  method?: 'GET' | 'POST' | 'DELETE'
} = {}): Promise<T> {
  const headers = new Headers({ Accept: 'application/json' })
  if (body !== undefined) headers.set('Content-Type', 'application/json')
  const token = path === '/session' && method === 'POST' ? undefined : csrf ?? sessionToken()
  if (token) headers.set('X-CSRF-Token', token)
  const response = await fetch(`/api/v1${path}`, {
    method,
    body: body === undefined ? undefined : JSON.stringify(body),
    credentials: 'same-origin',
    cache: 'no-store',
    redirect: 'error',
    headers,
    signal,
  })
  if (response.status === 204) return undefined as T
  const data = await response.json().catch(() => undefined)
  if (!response.ok) {
    const error = typeof data?.error === 'string' ? data.error : response.statusText
    throw new APIError(response.status, error || `Request failed (${response.status})`, Array.isArray(data?.differences) ? data.differences : [])
  }
  if (data === undefined) throw new Error('The local server did not return JSON.')
  return data as T
}

export function mailPath(id: string): string {
  return `/mail/${encodeURIComponent(id)}`
}

export function list<T>(value: T[] | undefined | null): T[] {
  return Array.isArray(value) ? value : []
}
