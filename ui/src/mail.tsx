import { useState } from 'react'
import { downloadAttachment, list, mailPath, request } from './api'
import type { Attachment, Evidence, MailCase, MailItem, Proposal } from './api'
import { CaseForm, useRegistry } from './case-form'
import { DataIncompleteBanner, useFolderNames } from './health'
import { Card, Empty, Failure, Notice, OutlookLink, PageHeading, Tag, dateTime, labelFor, useAction, useCommit, useQuery } from './shared'

export function MailInbox() {
  const mail = useQuery<MailItem[]>('/mail')
  const [filter, setFilter] = useState('all')
  const [search, setSearch] = useState('')
  const items = list(mail.data)
  const included = items.filter(item => (filter === 'all' || item.candidate === (filter === 'candidate')) && `${item.subject} ${item.sender}`.toLowerCase().includes(search.trim().toLowerCase()))
  return <>
    <PageHeading eyebrow="Observed mail" title="Mail Inbox" description="Review candidate mail and the reasons other mail was excluded." />
    <DataIncompleteBanner />
    <Card title="Mailbox Items" action={<button className="secondary" type="button" onClick={mail.reload}>Refresh</button>}>
      <div className="toolbar">
        <label>Search <input type="search" placeholder="Subject or sender" value={search} onChange={event => setSearch(event.currentTarget.value)} /></label>
        <label>Classification <select value={filter} onChange={event => setFilter(event.currentTarget.value)}>
          <option value="all">All mail</option><option value="candidate">Candidates</option><option value="excluded">Exclusions</option>
        </select></label>
      </div>
      {mail.loading && <Notice>Loading observed mail…</Notice>}
      <Failure error={mail.error} retry={mail.reload} />
      {!mail.loading && !mail.error && !items.length && <Empty>No mail has been observed. <a href="#/setup">Set up scope and run intake</a>.</Empty>}
      {!!items.length && !included.length && <Empty>No mail matches these filters.</Empty>}
      {!!included.length && <div className="table-scroll"><table>
        <thead><tr><th>Subject</th><th>Sender</th><th>Observed event time</th><th>Classification</th></tr></thead>
        <tbody>{included.map(item => <tr key={item.id}>
          <td><a href={`#/mail/${encodeURIComponent(item.id)}`}>{item.subject || '(No subject)'}</a></td>
          <td>{item.sender || '—'}</td><td>{dateTime(item.received_at || item.sent_at)}</td>
          <td><Tag tone={item.candidate ? 'blue' : ''}>{item.candidate ? 'Candidate' : 'Excluded'}</Tag>{item.reason && <p className="small">{item.reason}</p>}</td>
        </tr>)}</tbody>
      </table></div>}
    </Card>
  </>
}

const identityNotes: Record<string, string> = {
  observed: 'Matched to a single Logical Email.',
  pending_identity: 'Identity not yet confirmed. This copy is kept separate for human review and is not merged automatically.',
  collision_review: 'Same message ID but different content. This copy is kept separate for human review and is not merged automatically.',
  unresolved: 'No reliable identity evidence; this copy is not merged with any other.',
}

function formatSize(bytes: number) {
  if (!Number.isFinite(bytes) || bytes < 0) return '—'
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  return `${(bytes / 1024 / 1024).toFixed(1)} MB`
}

function Attachments({ itemID, attachments, csrf, onDownloaded }: { itemID: string; attachments: Attachment[]; csrf?: string; onDownloaded?: () => void }) {
  const download = useAction()
  const [current, setCurrent] = useState<string>()
  return <section className="attachments">
    <h3 className="subheading">Attachments</h3>
    <p className="small">Attachments are downloaded only when you ask. MailOps never opens or previews them; inspect downloaded files with care.</p>
    <Failure error={download.error} />
    <div className="table-scroll"><table>
      <thead><tr><th>Name</th><th>Type</th><th>Size</th><th>Inline</th><th>Fetch status</th><th><span className="visually-hidden">Download</span></th></tr></thead>
      <tbody>{attachments.map(attachment => <tr key={attachment.id}>
        <td>{attachment.name || '(Unnamed)'}</td>
        <td><code>{attachment.content_type || '—'}</code></td>
        <td>{formatSize(attachment.size_bytes)}</td>
        <td>{attachment.is_inline ? 'Yes' : 'No'}</td>
        <td><Tag tone={attachment.fetch_status === 'fetched' ? 'good' : attachment.fetch_status === 'unfetched' ? '' : 'warning'}>{labelFor(attachment.fetch_status)}</Tag>{attachment.fetched_at && <p className="small">{dateTime(attachment.fetched_at)}</p>}</td>
        <td>{attachment.fetch_status === 'too_large' ? <span className="small">Too large to download</span>
          : <button className="secondary" type="button" disabled={download.busy} aria-label={`Download ${attachment.name || 'attachment'}`} onClick={() => {
            setCurrent(attachment.id)
            void download.run(async () => {
              try { await downloadAttachment(itemID, attachment, csrf) }
              finally { onDownloaded?.() }
            })
          }}>{download.busy && current === attachment.id ? 'Downloading…' : 'Download'}</button>}</td>
      </tr>)}</tbody>
    </table></div>
  </section>
}

export function MailEvidence({ data, csrf, onChange }: { data: Evidence; csrf?: string; onChange?: () => void }) {
  const item = data.item
  const folderName = useFolderNames()
  const removed = list(item.removed_folder_ids)
  const attachments = list(data.revision?.attachments)
  const identity = data.identity_state || ''
  return <>
    <h3>{item.subject || '(No subject)'}</h3>
    <dl className="facts compact">
      <div><dt>Sender</dt><dd>{item.sender || '—'}</dd></div>
      <div><dt>Received</dt><dd>{dateTime(item.received_at)}</dd></div>
      <div><dt>Sent</dt><dd>{dateTime(item.sent_at)}</dd></div>
      <div><dt>Logical Email</dt><dd>{data.logical_email_id || '—'}</dd></div>
      <div><dt>Identity</dt><dd><Tag tone={identity === 'observed' ? 'good' : 'warning'}>{labelFor(identity)}</Tag>{identityNotes[identity] && <p className="small">{identityNotes[identity]}</p>}</dd></div>
      <div><dt>Folders</dt><dd>{list(item.folder_ids).length ? list(item.folder_ids).map(folderName).join(', ') : '—'}</dd></div>
      {!!removed.length && <div><dt>Removed from</dt><dd>{removed.map(folderName).join(', ')}<p className="small">No longer observed in these folders; earlier evidence is kept.</p></dd></div>}
      {data.observed_as && <div><dt>Now observed as</dt><dd><a href={`#/mail/${encodeURIComponent(data.observed_as)}`}>another copy of this email</a><p className="small">Same Logical Email in a selected folder; case links resolve through it.</p></dd></div>}
      <div><dt>Classification</dt><dd>{item.candidate ? 'Candidate' : 'Excluded'}{item.reason ? ` · ${item.reason}` : ''}</dd></div>
    </dl>
    <OutlookLink value={item.web_link} />
    <div className="evidence-status"><Tag tone={data.revision ? 'good' : 'warning'}>Evidence · {labelFor(data.status)}</Tag>{data.reason && <p>{data.reason}</p>}</div>
    {data.revision && <>
      <p className="small">Evidence revision <code>{data.revision.id}</code> · {dateTime(data.revision.recorded_at)}</p>
      {data.revision.body_text ? <div className="mail-body" tabIndex={0} aria-label="Plain-text mail body">{data.revision.body_text}</div> : <Empty>This revision has no plain-text body.</Empty>}
      {!!attachments.length && <Attachments itemID={item.id} attachments={attachments} csrf={csrf} onDownloaded={onChange} />}
    </>}
    {!data.revision && item.has_attachments && <p className="small">This email has attachments. Fetch the body to list them.</p>}
  </>
}

function LinkEmail({ csrf, id }: { csrf: string; id: string }) {
  const cases = useQuery<MailCase[]>('/cases')
  const [caseID, setCaseID] = useState('')
  const [reason, setReason] = useState('')
  const action = useCommit(csrf)
  return <>
    {cases.loading && <Notice>Loading Mail Cases…</Notice>}
    <Failure error={cases.error} retry={cases.reload} />
    {cases.data && !list(cases.data).length && <Empty>No existing Mail Cases to link.</Empty>}
    {!!list(cases.data).length && <form className="form" onSubmit={event => {
      event.preventDefault()
      if (caseID && reason.trim()) void action.commit({ kind: 'link_email', case_id: caseID, mail_id: id, reason: reason.trim() }, receipt => { location.hash = `/cases/${encodeURIComponent(receipt.case_id)}` })
    }}>
      <label>Mail Case <select value={caseID} required onChange={event => setCaseID(event.currentTarget.value)}>
        <option value="">Choose a case</option>{list(cases.data).map(item => <option value={item.id} key={item.id}>{item.title.value} · {item.id}</option>)}
      </select></label>
      <label>Reason <textarea rows={2} required value={reason} onChange={event => setReason(event.currentTarget.value)} /></label>
      <Failure error={action.error} />
      <div><button disabled={action.busy || !caseID || !reason.trim()}>{action.busy ? 'Linking…' : 'Link email'}</button></div>
    </form>}
  </>
}

export function MailDetail({ csrf, id }: { csrf: string; id: string }) {
  const path = mailPath(id)
  const detail = useQuery<Evidence>(path)
  const registry = useRegistry()
  const body = useAction()
  const analyze = useAction()
  const [evidence, setEvidence] = useState<Evidence>()
  const [queuedRevision, setQueuedRevision] = useState<string>()
  const shown = evidence ?? detail.data
  const queued = !!queuedRevision && queuedRevision === shown?.revision?.id
  const hasRegistry = !!registry.data?.id
  const classifications = useQuery<Proposal[]>(`/proposals?mail_id=${encodeURIComponent(id)}`, queued ? 2500 : undefined)
  return <>
    <a className="back" href="#/mail">← Mail Inbox</a>
    <PageHeading eyebrow="Mailbox Item" title={shown?.item.subject || 'Mail detail'} description="Read the evidence and choose how this email should be handled." />
    <Card title="Email evidence" action={shown?.item.candidate && <button className="secondary" type="button" disabled={body.busy} onClick={() => void body.run(async () => {
      setEvidence(await request<Evidence>(`${path}/body`, { body: {}, csrf }))
    })}>{body.busy ? 'Fetching body…' : shown.revision ? 'Refresh body' : 'Fetch body'}</button>}>
      {detail.loading && !evidence && <Notice>Loading email evidence…</Notice>}
      <Failure error={detail.error} retry={detail.reload} />
      <Failure error={body.error} />
      {shown && <MailEvidence data={shown} csrf={csrf} onChange={() => { setEvidence(undefined); detail.reload() }} />}
    </Card>
    {shown && <>
      <Card title="Classification and analysis">
        <p>Analyze candidate evidence with Codex. Any proposed Mail Case requires human review.</p>
        {!shown.item.candidate && <Notice tone="warning">This item is excluded from analysis. You can still create a Mail Case manually.</Notice>}
        {!shown.revision && shown.item.candidate && <Notice tone="warning">Fetch the email body before starting analysis.</Notice>}
        {shown.item.candidate && !registry.loading && !registry.error && !hasRegistry && <Notice tone="warning"><a href="#/registry">Import a System Registry</a> before starting analysis.</Notice>}
        <button disabled={!shown.item.candidate || !shown.revision || !hasRegistry || analyze.busy || body.busy || queued} onClick={() => void analyze.run(async () => {
          await request<{ status: 'queued' }>(`${path}/analyze`, { body: {}, csrf })
          setQueuedRevision(shown.revision?.id)
        })}>{analyze.busy ? 'Queueing…' : queued ? 'Analysis requested' : 'Analyze with Codex'}</button>
        <Failure error={analyze.error} />
        {queued && <Notice>Analysis was queued. Check the <a href="#/setup">processing backlog</a> for its progress or blocker.</Notice>}
        <Failure error={classifications.error} retry={classifications.reload} />
        {!!list(classifications.data).length && <ul className="records">{list(classifications.data).map(result => <li key={result.basis_id}>
          <a href={`#/review/${encodeURIComponent(result.basis_id)}`}>{labelFor(result.kind)} · {labelFor(result.disposition)}</a>{result.reason && <p>{result.reason}</p>}
        </li>)}</ul>}
      </Card>
      <div className="grid"><Card title="Create a Mail Case manually">
        <Failure error={registry.error} retry={registry.reload} />
        <CaseForm csrf={csrf} mailID={id} registry={registry.data} onSaved={caseID => { location.hash = `/cases/${encodeURIComponent(caseID)}` }} />
      </Card><Card title="Link to an existing Mail Case"><LinkEmail csrf={csrf} id={id} /></Card></div>
    </>}
  </>
}
