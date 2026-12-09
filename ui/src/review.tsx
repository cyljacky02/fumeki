import { useState } from 'react'
import { list, mailPath } from './api'
import type { Evidence, MailItem, Proposal, Registry } from './api'
import { CaseForm, registryNames, useRegistry } from './case-form'
import { MailEvidence } from './mail'
import { Card, Empty, Failure, Notice, PageHeading, Tag, labelFor, useQuery } from './shared'

function ProposalDetail({ proposal, csrf, registry, reload }: { proposal: Proposal; csrf: string; registry?: Registry; reload: () => void }) {
  const mailID = proposal.mail_id || proposal.mailbox_id
  const evidence = useQuery<Evidence>(mailID ? mailPath(mailID) : null)
  const names = registryNames(registry)
  const [created, setCreated] = useState<Record<number, string>>({})
  return <>
    <a className="back" href="#/review">← Review Queue</a>
    <PageHeading eyebrow="Classification Record" title={evidence.data?.item.subject || 'Review proposal'} description="Compare each proposed issue with the email before creating a Mail Case." />
    <div className="grid review-grid">
      <Card title="Email evidence" action={mailID && <a href={`#/mail/${encodeURIComponent(mailID)}`}>Open Mail Inbox item</a>}>
        {evidence.loading && <Notice>Loading the proposed email…</Notice>}
        <Failure error={evidence.error} retry={evidence.reload} />
        {evidence.data ? <MailEvidence data={evidence.data} /> : !evidence.loading && !evidence.error && <Empty>No linked email is available.</Empty>}
      </Card>
      <Card title="Proposed issues" action={<Tag tone={proposal.disposition === 'deferred' ? 'warning' : 'blue'}>{labelFor(proposal.disposition)}</Tag>}>
        <p><strong>{labelFor(proposal.kind)}</strong></p>
        {proposal.reason && <p>{proposal.reason}</p>}
        <p className="small">Decision Basis <code>{proposal.basis_id}</code></p>
        {!list(proposal.issues).length && <Empty>No case creation has been proposed for this record.</Empty>}
        {list(proposal.issues).map(issue => <article className="issue" key={issue.slot}>
          <h3>{issue.title}</h3>
          <dl className="facts compact">
            <div><dt>Proposed system</dt><dd>{names.system(issue.system_id) || '—'}</dd></div>
            <div><dt>Proposed primary assignee</dt><dd>{names.owner(issue.owner_id) || '—'}</dd></div>
            <div><dt>Cited evidence revisions</dt><dd>{list(issue.evidence_ids).map(id => <code key={id}>{id}{' '}</code>)}</dd></div>
          </dl>
          {created[issue.slot] ? <Notice tone="good">Mail Case created. <a href={`#/cases/${encodeURIComponent(created[issue.slot])}`}>Open Mail Case</a></Notice>
            : proposal.disposition === 'review' && mailID && <CaseForm csrf={csrf} mailID={mailID} proposal={{ id: issue.proposal_id || `${proposal.basis_id}/${issue.slot}`, issue }} registry={registry} onSaved={id => setCreated(previous => ({ ...previous, [issue.slot]: id }))} refresh={() => { evidence.reload(); reload() }} />}
        </article>)}
      </Card>
    </div>
  </>
}

export function ReviewQueue({ csrf, id }: { csrf: string; id?: string }) {
  const proposals = useQuery<Proposal[]>('/proposals')
  const mail = useQuery<MailItem[]>(id ? null : '/mail')
  const registry = useRegistry()
  const [filter, setFilter] = useState('all')
  const records = list(proposals.data)
  const current = id && records.find(record => record.basis_id === id)
  if (current) return <ProposalDetail key={id} csrf={csrf} proposal={current} registry={registry.data} reload={registry.reload} />
  const subject = new Map(list(mail.data).map(item => [item.id, item.subject]))
  const filtered = records.filter(record => filter === 'all' || record.disposition === filter)
  return <>
    <PageHeading eyebrow="Human review" title="Review Queue" description="Review AI Predictions, exclusions, and analyses that need attention." />
    <Card title="Classification Records" action={<button type="button" className="secondary" onClick={() => { proposals.reload(); mail.reload() }}>Refresh</button>}>
      <div className="toolbar"><label>Disposition <select value={filter} onChange={event => setFilter(event.currentTarget.value)}>
        <option value="all">All records</option><option value="review">Review</option><option value="deferred">Deferred</option>
      </select></label></div>
      {proposals.loading && <Notice>Loading Classification Records…</Notice>}
      <Failure error={proposals.error} retry={proposals.reload} />
      {!proposals.loading && !proposals.error && id && <Notice tone="warning">The requested Decision Basis was not found. <a href="#/review">Back to the queue</a>.</Notice>}
      {!proposals.loading && !proposals.error && !records.length && <Empty>No classification records yet. <a href="#/mail">Analyze a candidate email</a> to start a review.</Empty>}
      {!!records.length && !filtered.length && <Empty>No classification records match this filter.</Empty>}
      <ul className="records">{filtered.map(record => <li key={record.basis_id}>
        <div className="record-line"><a href={`#/review/${encodeURIComponent(record.basis_id)}`}>
          {subject.get(record.mail_id || record.mailbox_id || '') || list(record.issues)[0]?.title || labelFor(record.kind)}
        </a><Tag tone={record.disposition === 'deferred' ? 'warning' : 'blue'}>{labelFor(record.disposition)}</Tag></div>
        <p className="small">{labelFor(record.kind)} · {list(record.issues).length} proposed issues{record.reason ? ` · ${record.reason}` : ''}</p>
      </li>)}</ul>
    </Card>
  </>
}
