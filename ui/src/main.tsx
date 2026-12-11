import { useEffect, useState } from 'react'
import { createRoot } from 'react-dom/client'
import { APIError, request, sessionToken, storeSession } from './api'
import type { Session } from './api'
import { Cases, CaseScreen } from './cases'
import { SystemHealth } from './health'
import { MailDetail, MailInbox } from './mail'
import { RegistryScreen } from './registry'
import { ReviewQueue } from './review'
import { Setup } from './setup'
import { Card, Failure, Notice, PageHeading, useAction, useQuery } from './shared'
import './styles.css'

const pages = [
  ['setup', 'Setup & Doctor'],
  ['health', 'System Health'],
  ['mail', 'Mail Inbox'],
  ['review', 'Review Queue'],
  ['cases', 'Mail Cases'],
  ['registry', 'System Registry'],
] as const

function readRoute() {
  const [page, id] = location.hash.replace(/^#\/?/, '').split('/')
  try { return { page: page || 'setup', id: id && decodeURIComponent(id) } }
  catch { return { page: 'unknown', id: '' } }
}

function SignIn({ onSignedIn }: { onSignedIn: (csrf: string) => void }) {
  const [key, setKey] = useState('')
  const action = useAction()
  return <div className="login">
    <PageHeading eyebrow="Local workspace" title="Sign in to MailOps" description="Enter the local session key shown in the terminal where you started MailOps." />
    <Card title="Operator sign-in">
      <form className="form" onSubmit={event => {
        event.preventDefault()
        if (!key.trim()) return
        void action.run(async () => {
          const result = await request<Session>('/session', { body: { key: key.trim() } })
          if (!result.csrf) throw new Error('The local server did not return a session token.')
          storeSession(result.csrf)
          setKey('')
          onSignedIn(result.csrf)
        })
      }}>
        <label>Local session key <input type="password" required autoComplete="off" spellCheck={false} value={key} onChange={event => setKey(event.currentTarget.value)} /></label>
        <Failure error={action.error} />
        <div><button disabled={action.busy || !key.trim()}>{action.busy ? 'Signing in…' : 'Sign in'}</button></div>
      </form>
    </Card>
  </div>
}

function Workspace({ csrf, onSignOut }: { csrf: string; onSignOut: () => void }) {
  const [route, setRoute] = useState(readRoute)
  const logout = useAction()
  useEffect(() => {
    const callback = () => {
      setRoute(readRoute())
      window.scrollTo(0, 0)
    }
    window.addEventListener('hashchange', callback)
    return () => { window.removeEventListener('hashchange', callback) }
  }, [])
  useEffect(() => {
    const label = pages.find(([page]) => page === route.page)?.[1]
    document.title = label ? `${label} · MailOps` : 'MailOps'
  }, [route.page])
  const { page, id } = route
  return <>
    <header className="shell-header">
      <div className="shell-width shell-inner">
        <a href="#/setup" className="wordmark">MailOps</a>
        <nav aria-label="Workspace">{pages.map(([value, label]) => <a href={`#/${value}`} key={value} aria-current={page === value ? 'page' : undefined}>{label}</a>)}</nav>
        <button className="secondary sign-out" type="button" disabled={logout.busy} onClick={() => void logout.run(async () => {
          try { await request<void>('/session', { method: 'DELETE', csrf }) }
          catch (error) { if (!(error instanceof APIError && [401, 403].includes(error.status))) throw error }
          storeSession()
          onSignOut()
        })}>{logout.busy ? 'Signing out…' : 'Sign out'}</button>
      </div>
    </header>
    <main className="shell-width workspace" id="main">
      <Failure error={logout.error} />
      {page === 'setup' ? <Setup csrf={csrf} />
        : page === 'health' ? <SystemHealth csrf={csrf} />
        : page === 'mail' ? id ? <MailDetail key={id} id={id} csrf={csrf} /> : <MailInbox />
        : page === 'review' ? <ReviewQueue key={id || 'queue'} id={id} csrf={csrf} />
        : page === 'cases' ? id ? <CaseScreen key={id} id={id} csrf={csrf} /> : <Cases />
        : page === 'registry' ? <RegistryScreen csrf={csrf} />
        : <><PageHeading eyebrow="MailOps" title="Page not found" /><a href="#/setup">Go to Setup & Doctor</a></>}
    </main>
  </>
}

function App() {
  const [stored, setStored] = useState(sessionToken)
  const [signedIn, setSignedIn] = useState<string>()
  const probe = useQuery<Session>(stored && !signedIn ? '/session' : null)
  const expired = probe.error instanceof APIError && [401, 403].includes(probe.error.status)
  useEffect(() => {
    if (expired) {
      storeSession()
      setStored(null)
    }
  }, [expired])
  const csrf = signedIn ?? probe.data?.csrf
  if (csrf) return <Workspace csrf={csrf} onSignOut={() => { setStored(null); setSignedIn(undefined) }} />
  return <main className="shell-width" id="main">
    {probe.loading ? <Notice>Checking the local session…</Notice>
      : probe.error && !expired ? <Failure error={probe.error} retry={probe.reload} />
      : <SignIn onSignedIn={setSignedIn} />}
  </main>
}

createRoot(document.getElementById('root')!).render(<App />)
