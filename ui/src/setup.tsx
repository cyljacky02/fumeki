import { useState } from 'react'
import { APIError, list, request } from './api'
import type { Doctor, Folder, Job, Round, Scope } from './api'
import { DataIncompleteBanner } from './health'
import { Card, Empty, Failure, Notice, PageHeading, Tag, dateTime, display, labelFor, useAction, useQuery } from './shared'

function DoctorArray({ items }: { items: unknown[] }) {
  if (!items.length) return <>—</>
  if (items.every(item => item && typeof item === 'object' && !Array.isArray(item))) {
    return <ul className="records">{items.map((item, index) => <li key={index}><DoctorFields data={item as Doctor} /></li>)}</ul>
  }
  return <>{items.map(display).join(', ')}</>
}

function DoctorFields({ data }: { data: Doctor }) {
  return <dl className="facts">{Object.entries(data).map(([key, value]) => <div key={key}>
    <dt>{labelFor(key.replace(/([a-z])([A-Z])/g, '$1 $2'))}</dt>
    <dd>{value && typeof value === 'object' && !Array.isArray(value)
      ? <DoctorFields data={value as Doctor} />
      : Array.isArray(value) ? <DoctorArray items={value} /> : display(value)}</dd>
  </div>)}</dl>
}

function ScopeForm({ csrf, folders, saved, onSave }: { csrf: string; folders: Folder[]; saved?: Scope; onSave: (scope: Scope) => void }) {
  const [selected, setSelected] = useState(saved?.folder_ids ?? [])
  const [days, setDays] = useState(saved?.days ?? 7)
  const save = useAction()
  return <form className="form" onSubmit={event => {
    event.preventDefault()
    void save.run(async () => onSave(await request<Scope>('/scope', { body: { folder_ids: selected, days }, csrf })))
  }}>
    <fieldset><legend>Observed folders</legend><div className="folder-list">
      {folders.map(folder => <label key={folder.id} className="check">
        <input type="checkbox" checked={selected.includes(folder.id)} onChange={event => {
          const checked = event.currentTarget.checked
          setSelected(value => checked ? [...value, folder.id] : value.filter(id => id !== folder.id))
        }} />
        {folder.name}
      </label>)}
    </div></fieldset>
    <label>Recent days (1–30) <input type="number" min="1" max="30" required value={days || ''} onChange={event => setDays(Number(event.currentTarget.value))} /></label>
    <Failure error={save.error} />
    <div><button disabled={save.busy || !selected.length}>{save.busy ? 'Saving scope…' : 'Save observation scope'}</button></div>
  </form>
}

export function Setup({ csrf }: { csrf: string }) {
  const doctor = useQuery<Doctor>('/doctor')
  const folders = useQuery<Folder[]>('/graph/folders')
  const current = useQuery<Scope>('/scope')
  const [savedScope, setSavedScope] = useState<Scope>()
  const scope = savedScope ?? current.data
  const rounds = useQuery<Round[]>('/intake', 2500)
  const jobs = useQuery<Job[]>('/jobs', 2500)
  const [queued, setQueued] = useState<Round>()
  const intake = useAction()
  const retry = useAction()
  const noScope = current.error instanceof APIError && [404, 409].includes(current.error.status)
  const recentRounds = list(rounds.data)
  const displayedRounds = queued && !recentRounds.some(round => round.id === queued.id) ? [queued, ...recentRounds] : recentRounds
  const active = displayedRounds.some(round => round.scope_id === scope?.id && ['queued', 'running', 'retry_wait'].includes(round.state))
  return <>
    <PageHeading eyebrow="Local workspace" title="Setup & Doctor" description="Connect your Outlook mailbox, define what MailOps can observe, and check the runtime before analysis." />
    <DataIncompleteBanner />
    <div className="grid setup-grid">
      <Card title="Outlook connection">
        <p>Stop the server, then run <code>mailops setup -tenant &lt;tenant-id&gt; -client-id &lt;app-id&gt;</code> for delegated read-only Graph sign-in, or <code>mailops setup -source outlook-com</code> on Windows with Classic Outlook desktop open. Start MailOps again and refresh the connection.</p>
        <button className="secondary" type="button" onClick={() => { doctor.reload(); folders.reload(); current.reload() }}>Refresh connection</button>
      </Card>
      <Card title="System Registry">
        <p>Import your systems and owners so Codex can propose assignments using real Registry candidates.</p>
        <a className="button secondary" href="#/registry">Open Registry</a>
      </Card>
      <Card title="Observation scope">
        {folders.loading || current.loading ? <Notice>Loading folders and scope…</Notice> : null}
        <Failure error={folders.error} retry={folders.reload} />
        {!noScope && <Failure error={current.error} retry={current.reload} />}
        {folders.data && !list(folders.data).length && <Empty>No accessible folders were returned.</Empty>}
        {list(folders.data).length > 0 && !current.loading && <ScopeForm csrf={csrf} folders={list(folders.data)} saved={scope} key={scope?.id ?? 'new'} onSave={setSavedScope} />}
        {scope && <p className="small"><Tag tone="good">Saved scope</Tag> {scope.folder_ids?.length ?? 0} folders · {scope.days} days</p>}
      </Card>
      <Card title="Bounded intake">
        <p>Read mail metadata in the saved observation scope. MailOps queues evidence retrieval separately.</p>
        {!scope && !current.loading && <Notice tone="warning">Save an observation scope first.</Notice>}
        <button disabled={!scope || intake.busy || active} type="button" onClick={() => void intake.run(async () => {
          setQueued(await request<Round>('/intake', { body: {}, csrf }))
        })}>{intake.busy ? 'Queueing intake…' : active ? 'Intake in progress' : 'Run intake'}</button>
        <Failure error={intake.error} />
        {rounds.loading && <Notice>Loading intake rounds…</Notice>}
        <Failure error={rounds.error} retry={rounds.reload} />
        {!!displayedRounds.length && <>
          <ul className="records">{displayedRounds.slice(0, 5).map(round => <li key={round.id}>
            <div className="record-line"><Tag tone={['completed', 'complete'].includes(round.state) ? 'good' : 'warning'}>{labelFor(round.state)}</Tag><span className="small">{round.pages} pages · {round.items} items</span></div>
            {round.window_start && <p className="small">{dateTime(round.window_start)} – {dateTime(round.window_end)}</p>}
            {round.reason && <p>{round.reason}</p>}
            {round.retry_at && <p className="small">Retry after {dateTime(round.retry_at)}</p>}
          </li>)}</ul><p><a href="#/mail">Open Mail Inbox</a> · <a href="#/health">Open System Health</a></p>
        </>}
      </Card>
    </div>
    <Card title="Processing backlog" action={<button className="secondary" type="button" onClick={() => { jobs.reload(); rounds.reload() }}>Refresh status</button>}>
      {jobs.loading && <Notice>Loading durable jobs…</Notice>}
      <Failure error={jobs.error} retry={jobs.reload} />
      <Failure error={retry.error} />
      {!jobs.loading && !jobs.error && !list(jobs.data).length && <Empty>No jobs are waiting or running.</Empty>}
      <ul className="records">{list(jobs.data).map(job => <li key={job.id}>
        <div className="record-line"><strong>{labelFor(job.kind)} #{job.id}</strong><Tag tone={['retry_wait', 'needs_attention'].includes(job.state) ? 'warning' : 'blue'}>{labelFor(job.state)}</Tag></div>
        <p className="small">{job.attempts} attempts{job.reason ? ` · ${job.reason}` : ''}</p>
        {['retry_wait', 'needs_attention'].includes(job.state) && <button className="secondary" type="button" disabled={retry.busy} onClick={() => void retry.run(async () => {
          await request(`/jobs/${job.id}/retry`, { body: {}, csrf })
          jobs.reload()
          rounds.reload()
        })}>Retry job</button>}
      </li>)}</ul>
    </Card>
    <Card title="Doctor" action={<button className="secondary" type="button" onClick={doctor.reload}>Run checks</button>}>
      {doctor.loading && <Notice>Checking the runtime and Version Manifest…</Notice>}
      <Failure error={doctor.error} retry={doctor.reload} />
      {doctor.data && <DoctorFields data={doctor.data} />}
    </Card>
  </>
}
