import { useState } from 'react'
import type { ReactNode } from 'react'
import { list, request } from './api'
import type { Folder, Gap, Health, Round, SyncSettings } from './api'
import { Card, Empty, Failure, Notice, PageHeading, Tag, dateTime, labelFor, useAction, useQuery } from './shared'

const healthPath = '/health/sync'
const activeStates = ['queued', 'running', 'retry_wait']

// useFolderNames maps folder IDs to display names. The folder list needs the
// mail source; when it is unavailable the raw folder ID is shown instead.
export function useFolderNames() {
  const folders = useQuery<Folder[]>('/graph/folders')
  const names = new Map(list(folders.data).map(folder => [folder.id, folder.name]))
  return (id: string) => names.get(id) || id
}

// DataIncompleteBanner warns wherever mail is read that sync completeness is
// not established. It renders nothing while loading, on error, or when sync
// health is complete.
export function DataIncompleteBanner() {
  const health = useQuery<Health>(healthPath, 30_000)
  const sync = health.data?.sync
  if (!sync?.data_may_be_incomplete) return null
  const warnings = list(sync.warnings)
  const shown = warnings.length ? warnings.slice(0, 3) : [sync.paused || sync.coverage?.reason || `Sync coverage is ${sync.coverage?.status || 'unknown'}.`]
  return <Notice tone="warning">
    <strong>Data may be incomplete — missing mail is not proof that nothing was sent or replied.</strong>
    <ul className="tight">{shown.map((warning, index) => <li key={index}>{warning}</li>)}</ul>
    {warnings.length > shown.length && <p className="small">{warnings.length - shown.length} more warnings.</p>}
    <p><a href="#/health">Open System Health</a> for Sync Gaps, checkpoints and the Observation Boundary.</p>
  </Notice>
}

function sourceLabel(mode: string) {
  if (mode === 'graph_delta') return 'Microsoft Graph delta'
  if (mode === 'com_watermark') return 'Classic Outlook (local cache scan)'
  if (mode === 'unconfigured') return 'Not configured'
  return labelFor(mode)
}

function stateTone(state: string): 'good' | 'warning' | 'blue' | '' {
  if (['complete', 'completed', 'covered', 'ok', 'synced'].includes(state)) return 'good'
  if (['queued', 'running'].includes(state)) return 'blue'
  if (state === 'superseded') return ''
  return 'warning'
}

function duration(seconds?: number) {
  if (!seconds) return '—'
  if (seconds % 86400 === 0) return `${seconds / 86400} ${seconds === 86400 ? 'day' : 'days'}`
  if (seconds % 3600 === 0) return `${seconds / 3600} ${seconds === 3600 ? 'hour' : 'hours'}`
  if (seconds % 60 === 0) return `${seconds / 60} ${seconds === 60 ? 'minute' : 'minutes'}`
  return `${seconds} seconds`
}

function range(start?: string | null, end?: string | null) {
  return `${dateTime(start ?? undefined)} – ${end ? dateTime(end) : 'open'}`
}

// dayStart turns a YYYY-MM-DD input into midnight UTC; dayEnd makes the end
// date inclusive by using the following midnight, capped at now because the
// server rejects ranges ending in the future.
function dayStart(value: string) {
  return new Date(`${value}T00:00:00Z`).toISOString()
}

function dayEnd(value: string) {
  const end = new Date(`${value}T00:00:00Z`)
  end.setUTCDate(end.getUTCDate() + 1)
  return new Date(Math.min(end.valueOf(), Date.now())).toISOString()
}

function today() {
  return new Date().toISOString().slice(0, 10)
}

function Section({ title, description, children }: { title: string; description: string; children: ReactNode }) {
  return <section className="health-section">
    <header className="section-heading"><h2>{title}</h2><p className="description">{description}</p></header>
    {children}
  </section>
}

function GapTable({ gaps, folderName, history }: { gaps: Gap[]; folderName: (id: string) => string; history?: boolean }) {
  return <div className="table-scroll"><table>
    <thead><tr><th>Folder</th><th>Kind</th><th>Interval</th><th>Opened</th><th>Detail</th>{history && <th>Status</th>}</tr></thead>
    <tbody>{gaps.map(gap => <tr key={gap.id}>
      <td>{gap.folder_id ? folderName(gap.folder_id) : 'All folders'}</td>
      <td><code>{gap.kind}</code></td>
      <td>{range(gap.interval_start, gap.interval_end)}</td>
      <td>{dateTime(gap.opened_at)}</td>
      <td>{gap.detail || '—'}</td>
      {history && <td>{gap.resolved_at
        ? <><Tag tone="good">Resolved</Tag><p className="small">{dateTime(gap.resolved_at)}{gap.resolution_detail ? ` · ${gap.resolution_detail}` : ''}</p>{gap.resolution_round_id && <p className="small">Round <code>{gap.resolution_round_id}</code></p>}</>
        : <Tag tone="warning">Open</Tag>}</td>}
    </tr>)}</tbody>
  </table></div>
}

function RoundTable({ rounds }: { rounds: Round[] }) {
  return <div className="table-scroll"><table>
    <thead><tr><th>Kind</th><th>Trigger</th><th>State</th><th>Window</th><th>Added</th><th>Updated</th><th>Removed</th><th>Missing</th><th>Unresolved</th><th>Matched</th><th>Queued</th></tr></thead>
    <tbody>{rounds.map(round => <tr key={round.id}>
      <td>{labelFor(round.kind || 'poll')}</td>
      <td>{labelFor(round.trigger || '')}</td>
      <td><Tag tone={stateTone(round.state)}>{labelFor(round.state)}</Tag>{round.reason && <p className="small">{round.reason}</p>}{round.retry_at && <p className="small">Retry after {dateTime(round.retry_at)}</p>}</td>
      <td className="small">{range(round.window_start, round.window_end)}</td>
      <td>{round.added ?? 0}</td><td>{round.updated ?? 0}</td><td>{round.removed ?? 0}</td>
      <td>{round.missing ?? 0}</td><td>{round.unresolved ?? 0}</td><td>{round.matched ?? 0}</td>
      <td>{dateTime(round.queued_at)}</td>
    </tr>)}</tbody>
  </table></div>
}

function SyncFreshness({ data, folderName }: { data: Health['sync']; folderName: (id: string) => string }) {
  const coverage = data.coverage
  const folders = list(data.folders)
  const gaps = list(data.open_gaps)
  const historical = list(data.historical_gaps)
  const rounds = list(data.recent_rounds)
  const warnings = list(data.warnings)
  const reconcile = data.latest_reconcile
  return <>
    <Card title="Coverage">
      <dl className="facts compact">
        <div><dt>Status</dt><dd><Tag tone={coverage?.status === 'covered' ? 'good' : 'warning'}>{labelFor(coverage?.status || 'unknown')}</Tag>{data.data_may_be_incomplete && <Tag tone="warning">Data may be incomplete</Tag>}</dd></div>
        <div><dt>Interval</dt><dd>{range(coverage?.interval?.start, coverage?.interval?.end)}</dd></div>
        <div><dt>Known at</dt><dd>{dateTime(coverage?.known_at)}</dd></div>
        {coverage?.reason && <div><dt>Reason</dt><dd>{coverage.reason}</dd></div>}
        <div><dt>Scheduler</dt><dd>{data.paused ? <><Tag tone="warning">Paused</Tag> {data.paused}</> : <Tag tone="good">Running</Tag>}</dd></div>
      </dl>
      {!!warnings.length && <Notice tone="warning"><strong>Warnings</strong><ul className="tight">{warnings.map((warning, index) => <li key={index}>{warning}</li>)}</ul></Notice>}
      {!!list(coverage?.folders).length && <><h3 className="subheading">Observed range by folder</h3><div className="table-scroll"><table>
        <thead><tr><th>Folder</th><th>Status</th><th>Observed from</th><th>Observed to</th></tr></thead>
        <tbody>{list(coverage.folders).map(folder => <tr key={folder.folder_id}>
          <td>{folderName(folder.folder_id)}</td><td><Tag tone={stateTone(folder.status)}>{labelFor(folder.status)}</Tag></td>
          <td>{dateTime(folder.observed_from)}</td><td>{dateTime(folder.observed_to)}</td>
        </tr>)}</tbody>
      </table></div></>}
    </Card>
    <Card title="Sync Checkpoints by folder">
      {!folders.length ? <Empty>No Sync Checkpoint exists yet. Save an observation scope and run a sync.</Empty> : <div className="table-scroll"><table>
        <thead><tr><th>Folder</th><th>Mode</th><th>Generation</th><th>State</th><th>Baseline</th><th>Last complete sync</th><th>Freshness</th><th>Open gaps</th></tr></thead>
        <tbody>{folders.map(folder => <tr key={folder.folder_id}>
          <td>{folderName(folder.folder_id)}</td>
          <td>{sourceLabel(folder.sync_mode)}</td>
          <td>{folder.generation}</td>
          <td><Tag tone={stateTone(folder.state)}>{labelFor(folder.state)}</Tag>{folder.reason && <p className="small">{folder.reason}</p>}</td>
          <td>{dateTime(folder.baseline_established_at ?? undefined)}</td>
          <td>{dateTime(folder.last_complete_at ?? undefined)}</td>
          <td>{folder.stale ? <Tag tone="warning">Stale</Tag> : <Tag tone="good">Fresh</Tag>}</td>
          <td>{folder.open_gaps ? <Tag tone="warning">{folder.open_gaps}</Tag> : 0}</td>
        </tr>)}</tbody>
      </table></div>}
    </Card>
    <Card title="Open Sync Gaps">
      <p className="small">A Sync Gap marks a range where mail evidence may be missing or cannot be confirmed. It is not proof that a reply is missing.</p>
      {!gaps.length ? <Empty>No open Sync Gaps.</Empty> : <GapTable gaps={gaps} folderName={folderName} />}
    </Card>
    {!!historical.length && <Card title="Unverified history before the rolling window">
      <p className="small">These unresolved gaps lie entirely before today's window, so they do not affect current coverage. Their ranges stay unverified for historical questions; a date-range Reconcile over a whole gap resolves it.</p>
      <GapTable gaps={historical} folderName={folderName} />
    </Card>}
    <Card title="Recent sync rounds">
      {!rounds.length ? <Empty>No sync rounds have run yet.</Empty> : <RoundTable rounds={rounds} />}
    </Card>
    <Card title="Latest Mail Reconciliation">
      {!reconcile ? <Empty>No Mail Reconciliation has run yet.</Empty> : <dl className="facts compact">
        <div><dt>State</dt><dd><Tag tone={stateTone(reconcile.state)}>{labelFor(reconcile.state)}</Tag>{reconcile.reason ? ` ${reconcile.reason}` : ''}</dd></div>
        <div><dt>Trigger</dt><dd>{labelFor(reconcile.trigger || '')}</dd></div>
        <div><dt>Window</dt><dd>{range(reconcile.window_start, reconcile.window_end)}</dd></div>
        <div><dt>Matched</dt><dd>{reconcile.matched ?? 0}</dd></div>
        <div><dt>Missing</dt><dd>{reconcile.missing ?? 0}</dd></div>
        <div><dt>Unresolved</dt><dd>{reconcile.unresolved ?? 0}</dd></div>
        <div><dt>Updated · Removed</dt><dd>{reconcile.updated ?? 0} · {reconcile.removed ?? 0}</dd></div>
        <div><dt>Last updated</dt><dd>{dateTime(reconcile.updated_at)}</dd></div>
      </dl>}
    </Card>
  </>
}

function ProcessingBacklog({ csrf, data, onChange }: { csrf: string; data: Health['processing_backlog']; onChange: () => void }) {
  const retry = useAction()
  const [retrying, setRetrying] = useState<number>()
  const kinds = list(data.kinds)
  const attention = list(data.attention)
  return <>
    <Card title="Jobs by kind">
      {!kinds.length ? <Empty>No jobs are waiting or running.</Empty> : <div className="table-scroll"><table>
        <thead><tr><th>Kind</th><th>Queued</th><th>Running</th><th>Retry wait</th><th>Needs attention</th></tr></thead>
        <tbody>{kinds.map(kind => <tr key={kind.kind}>
          <td>{labelFor(kind.kind)}</td><td>{kind.queued}</td><td>{kind.running}</td>
          <td>{kind.retry_wait ? <Tag tone="warning">{kind.retry_wait}</Tag> : 0}</td>
          <td>{kind.needs_attention ? <Tag tone="warning">{kind.needs_attention}</Tag> : 0}</td>
        </tr>)}</tbody>
      </table></div>}
    </Card>
    <Card title="Needs attention">
      <Failure error={retry.error} />
      {!attention.length ? <Empty>No jobs are waiting to retry or need attention.</Empty> : <ul className="records">{attention.map(job => <li key={job.id}>
        <div className="record-line"><strong>{labelFor(job.kind)} #{job.id}</strong><Tag tone="warning">{labelFor(job.state)}</Tag></div>
        <p className="small">{job.attempts} attempts{job.reason ? ` · ${job.reason}` : ''}</p>
        <button className="secondary" type="button" disabled={retry.busy} onClick={() => {
          setRetrying(job.id)
          void retry.run(async () => {
            await request(`/jobs/${job.id}/retry`, { body: {}, csrf })
            onChange()
          })
        }}>{retry.busy && retrying === job.id ? 'Retrying…' : 'Retry'}</button>
      </li>)}</ul>}
    </Card>
  </>
}

function ObservationBoundary({ data, folderName }: { data: Health['observation_boundary']; folderName: (id: string) => string }) {
  const folders = list(data.folder_ids)
  const backfills = list(data.backfills)
  return <Card title="Observation Boundary">
    {data.unobservable && <div className="boundary-limit" role="note"><strong>Never observable</strong><p>{data.unobservable}</p></div>}
    <dl className="facts compact">
      <div><dt>Mail source</dt><dd>{sourceLabel(data.source_mode)}</dd></div>
      <div><dt>Folders</dt><dd>{folders.length ? folders.map(folderName).join(', ') : 'None selected'}</dd></div>
      <div><dt>Rolling window</dt><dd>{data.days ? `Last ${data.days} days · ` : ''}{range(data.window_start, data.window_end)}</dd></div>
      <div><dt>Backfill ranges</dt><dd>{backfills.length ? <ul className="tight">{backfills.map((item, index) => <li key={index}>{range(item.start, item.end)}</li>)}</ul> : 'None'}</dd></div>
      <div><dt>Poll interval</dt><dd>{duration(data.schedule?.poll_seconds)}</dd></div>
      <div><dt>Reconcile interval</dt><dd>{duration(data.schedule?.reconcile_seconds)}</dd></div>
      <div><dt>Overlap</dt><dd>{duration(data.schedule?.overlap_seconds)}</dd></div>
      <div><dt>Offline threshold</dt><dd>{duration(data.schedule?.offline_seconds)}</dd></div>
      <div><dt>Schedule updated</dt><dd>{dateTime(data.schedule?.updated_at)}</dd></div>
    </dl>
  </Card>
}

function BackfillForm({ csrf, onQueued }: { csrf: string; onQueued: () => void }) {
  const [start, setStart] = useState('')
  const [end, setEnd] = useState('')
  const action = useAction()
  const [queued, setQueued] = useState<Round>()
  return <form className="form" onSubmit={event => {
    event.preventDefault()
    if (!start || !end) return
    void action.run(async () => {
      setQueued(undefined)
      setQueued(await request<Round>('/mail/backfill', { body: { start: dayStart(start), end: dayEnd(end) }, csrf }))
      onQueued()
    })
  }}>
    <p className="small">Backfill reads older mail in the selected folders. At most 90 days per request, within the last 365 days. Dates are UTC; the end date is included.</p>
    <div className="form-grid">
      <label>Start date <input type="date" required max={end || today()} value={start} onChange={event => setStart(event.currentTarget.value)} /></label>
      <label>End date <input type="date" required min={start || undefined} max={today()} value={end} onChange={event => setEnd(event.currentTarget.value)} /></label>
    </div>
    <Failure error={action.error} />
    {queued && <Notice tone="good">Backfill queued for {range(queued.window_start, queued.window_end)}.</Notice>}
    <div><button disabled={action.busy || !start || !end}>{action.busy ? 'Queueing…' : 'Queue Backfill'}</button></div>
  </form>
}

function ReconcileForm({ csrf, onQueued }: { csrf: string; onQueued: () => void }) {
  const [start, setStart] = useState('')
  const [end, setEnd] = useState('')
  const action = useAction()
  const [queued, setQueued] = useState<Round>()
  const partial = !!start !== !!end
  return <form className="form" onSubmit={event => {
    event.preventDefault()
    if (partial) return
    void action.run(async () => {
      setQueued(undefined)
      setQueued(await request<Round>('/mail/reconcile', { body: start && end ? { start: dayStart(start), end: dayEnd(end) } : {}, csrf }))
      onQueued()
    })
  }}>
    <p className="small">Mail Reconciliation compares the source with recorded mail and tracks differences. Leave both dates empty to reconcile the rolling window.</p>
    <div className="form-grid">
      <label>Start date <input type="date" max={end || today()} value={start} onChange={event => setStart(event.currentTarget.value)} /></label>
      <label>End date <input type="date" min={start || undefined} max={today()} value={end} onChange={event => setEnd(event.currentTarget.value)} /></label>
    </div>
    {partial && <Notice tone="warning">Enter both dates, or clear both to use the rolling window.</Notice>}
    <Failure error={action.error} />
    {queued && <Notice tone="good">Reconciliation queued for {range(queued.window_start, queued.window_end)}.</Notice>}
    <div><button disabled={action.busy || partial}>{action.busy ? 'Queueing…' : start ? 'Reconcile range' : 'Reconcile rolling window'}</button></div>
  </form>
}

function SettingsForm({ csrf, saved, onSaved }: { csrf: string; saved: SyncSettings; onSaved: () => void }) {
  const [poll, setPoll] = useState(Math.round(saved.poll_seconds / 60))
  const [reconcile, setReconcile] = useState(Math.round(saved.reconcile_seconds / 3600))
  const action = useAction()
  const [done, setDone] = useState(false)
  return <form className="form" onSubmit={event => {
    event.preventDefault()
    void action.run(async () => {
      setDone(false)
      await request<SyncSettings>('/mail/sync-config', { method: 'PUT', body: { poll_seconds: poll * 60, reconcile_seconds: reconcile * 3600 }, csrf })
      setDone(true)
      onSaved()
    })
  }}>
    <div className="form-grid">
      <label>Poll every (minutes, 1–1440) <input type="number" min="1" max="1440" step="1" required value={poll || ''} onChange={event => { setPoll(Number(event.currentTarget.value)); setDone(false) }} /></label>
      <label>Reconcile every (hours, 1–168) <input type="number" min="1" max="168" step="1" required value={reconcile || ''} onChange={event => { setReconcile(Number(event.currentTarget.value)); setDone(false) }} /></label>
    </div>
    <Failure error={action.error} />
    {done && <Notice tone="good">Sync schedule saved.</Notice>}
    <div><button disabled={action.busy || !poll || !reconcile}>{action.busy ? 'Saving…' : 'Save schedule'}</button></div>
  </form>
}

function GapHistory({ folderName }: { folderName: (id: string) => string }) {
  const gaps = useQuery<Gap[]>('/mail/gaps')
  const [filter, setFilter] = useState('all')
  const items = list(gaps.data)
  const open = items.filter(gap => !gap.resolved_at).length
  const shown = items.filter(gap => filter === 'all' || (filter === 'open') === !gap.resolved_at)
  return <Card title="Sync Gap history" action={<button className="secondary" type="button" onClick={gaps.reload}>Refresh</button>}>
    {gaps.loading && <Notice>Loading Sync Gap history…</Notice>}
    <Failure error={gaps.error} retry={gaps.reload} />
    {!!items.length && <>
      <div className="toolbar">
        <p className="small">{open} open · {items.length - open} resolved</p>
        <label>Show <select value={filter} onChange={event => setFilter(event.currentTarget.value)}>
          <option value="all">All gaps</option><option value="open">Open</option><option value="resolved">Resolved</option>
        </select></label>
      </div>
      {shown.length ? <GapTable gaps={shown} folderName={folderName} history /> : <Empty>No Sync Gaps match this filter.</Empty>}
    </>}
    {gaps.data && !items.length && <Empty>No Sync Gaps have been recorded.</Empty>}
  </Card>
}

export function SystemHealth({ csrf }: { csrf: string }) {
  const health = useQuery<Health>(healthPath, 5000)
  const settings = useQuery<SyncSettings>('/mail/sync-config')
  const folderName = useFolderNames()
  const [gapsVersion, setGapsVersion] = useState(0)
  const sync = useAction()
  const data = health.data
  const syncing = list(data?.sync.recent_rounds).some(round => (round.kind === 'poll' || round.kind === 'baseline') && activeStates.includes(round.state))
  const refresh = () => { health.reload(); setGapsVersion(n => n + 1) }
  return <>
    <PageHeading eyebrow="Mail sync" title="System Health" description="Check whether observed mail is fresh and complete, what is still processing, and what MailOps can never observe.">
      <div className="actions">
        <button className="secondary" type="button" onClick={refresh}>Refresh</button>
        <button type="button" disabled={sync.busy || syncing} onClick={() => void sync.run(async () => {
          await request<Round>('/intake', { body: {}, csrf })
          refresh()
        })}>{sync.busy ? 'Queueing sync…' : syncing ? 'Sync in progress' : 'Sync now'}</button>
      </div>
    </PageHeading>
    <Failure error={sync.error} />
    {health.loading && <Notice>Loading sync health…</Notice>}
    <Failure error={health.error} retry={health.reload} />
    {data && <>
      <Section title="Sync Freshness & Completeness" description="Per-folder Sync Checkpoints, Sync Gaps and recent rounds. Coverage describes mail collection only, not analysis.">
        <SyncFreshness data={data.sync} folderName={folderName} />
      </Section>
      <Section title="Processing Backlog" description="Durable jobs that turn observed mail into evidence and analysis.">
        <ProcessingBacklog csrf={csrf} data={data.processing_backlog} onChange={health.reload} />
      </Section>
      <Section title="Observation Boundary" description="The mailbox, folders, time range and schedule MailOps is approved to observe.">
        <ObservationBoundary data={data.observation_boundary} folderName={folderName} />
      </Section>
    </>}
    <Section title="Sync controls" description="Queue extra rounds or change the automatic schedule. Results appear in Recent sync rounds above.">
      <div className="grid">
        <Card title="Backfill"><BackfillForm csrf={csrf} onQueued={refresh} /></Card>
        <Card title="Mail Reconciliation"><ReconcileForm csrf={csrf} onQueued={refresh} /></Card>
      </div>
      <Card title="Sync schedule">
        {settings.loading && <Notice>Loading sync schedule…</Notice>}
        <Failure error={settings.error} retry={settings.reload} />
        {settings.data && <SettingsForm csrf={csrf} saved={settings.data} onSaved={health.reload} />}
      </Card>
    </Section>
    <Section title="Sync Gap history" description="Every Sync Gap, open or resolved, with how it was resolved.">
      <GapHistory key={gapsVersion} folderName={folderName} />
    </Section>
  </>
}
