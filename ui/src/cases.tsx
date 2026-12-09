import { useState } from 'react'
import type { FormEvent } from 'react'
import { list } from './api'
import type { CaseDetail, CaseLink, Fact, MailCase } from './api'
import { CaseForm, decisionOperations, registryNames, useRegistry } from './case-form'
import { Card, Empty, Failure, Notice, OutlookLink, PageHeading, Tag, dateTime, display, labelFor, useCommit, useQuery } from './shared'

const caseURL = (id: string) => `#/cases/${encodeURIComponent(id)}`

export function Cases() {
  const cases = useQuery<MailCase[]>('/cases')
  const registry = useRegistry()
  const names = registryNames(registry.data)
  return <>
    <PageHeading eyebrow="Work tracking" title="Mail Cases" description="Each case tracks one independent issue and its linked email evidence." />
    <Card title="Case list" action={<button type="button" className="secondary" onClick={cases.reload}>Refresh</button>}>
      {cases.loading && <Notice>Loading Mail Cases…</Notice>}
      <Failure error={cases.error} retry={cases.reload} />
      {!cases.loading && !cases.error && !list(cases.data).length && <Empty>No Mail Cases yet. <a href="#/review">Review a proposal</a> or create a case from an email.</Empty>}
      {!!list(cases.data).length && <div className="table-scroll"><table>
        <thead><tr><th>Case</th><th>Lifecycle</th><th>System</th><th>Primary Assignee</th><th>Updated</th></tr></thead>
        <tbody>{list(cases.data).map(item => <tr key={item.id}>
          <td><a href={caseURL(item.id)}>{item.title.value}</a></td><td><Tag>{labelFor(item.lifecycle.value)}</Tag></td>
          <td>{names.system(item.system_id.value) || '—'}</td><td>{names.owner(item.primary_assignee_id.value) || '—'}</td><td>{dateTime(item.updated_at)}</td>
        </tr>)}</tbody>
      </table></div>}
    </Card>
  </>
}

function CaseFact<T>({ label, value, name }: { label: string; value: Fact<T>; name: string }) {
  return <div><dt>{label}</dt><dd>{name || '—'} <Tag tone={value.confirmed ? 'good' : 'warning'}>{labelFor(value.source)} · {value.confirmed ? 'Confirmed' : 'Unconfirmed'}</Tag></dd></div>
}

function LinkInfo({ link }: { link: CaseLink }) {
  return <>
    <div className="record-line"><a href={`#/mail/${encodeURIComponent(link.mail.id)}`}>{link.mail.subject || '(No subject)'}</a> <Tag>{labelFor(link.state)}</Tag></div>
    <p className="small">{link.mail.sender || 'Unknown sender'} · {dateTime(link.event_time || link.mail.event_time)}{link.source ? ` · ${labelFor(link.source)}` : ''}</p>
    <OutlookLink value={link.mail.outlook_url} />
  </>
}

function ReplyReview({ csrf, id, link, reload }: { csrf: string; id: string; link: CaseLink; reload: () => void }) {
  const [reason, setReason] = useState('')
  const action = useCommit(csrf)
  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const kind = (event.nativeEvent as SubmitEvent).submitter?.getAttribute('value')
    if (!reason.trim() || (kind !== 'confirm_reply' && kind !== 'reject_reply')) return
    void action.commit({ kind, case_id: id, mail_id: link.mail.id, reason: reason.trim() }, reload)
  }
  return <li><LinkInfo link={link} />
    <form className="form" onSubmit={submit}>
      <label>Reason for reply decision <input required value={reason} onChange={event => setReason(event.currentTarget.value)} /></label>
      <div className="actions"><button value="confirm_reply" disabled={action.busy}>Confirm reply</button><button value="reject_reply" className="secondary" disabled={action.busy}>Reject suggestion</button></div>
      <Failure error={action.error} />
    </form>
  </li>
}

function VerifyDecision({ data, csrf, reload }: { data: CaseDetail; csrf: string; reload: () => void }) {
  const [selected, setSelected] = useState<number>()
  const [reason, setReason] = useState('')
  const action = useCommit(csrf)
  const verified = new Set(list(data.annotations).map(annotation => annotation.review_operation_id))
  const available = decisionOperations(data.operations).filter(op => op.kind !== 'verify' && !verified.has(op.id))
  if (!available.length) return <Empty>No unverified operations tied to a Decision Basis.</Empty>
  return <form className="form" onSubmit={event => {
    event.preventDefault()
    if (selected && reason.trim()) void action.commit({ kind: 'verify', case_id: data.case.id, reason: reason.trim(), review_operation_id: selected }, reload)
  }}>
    <label>Reviewed operation <select required value={selected ?? ''} onChange={event => setSelected(Number(event.currentTarget.value) || undefined)}>
      <option value="">Choose an operation</option>{available.map(op => <option key={op.id} value={op.id}>#{op.id} · {op.reason}</option>)}
    </select></label>
    <label>Verification reason <textarea rows={2} required value={reason} onChange={event => setReason(event.currentTarget.value)} /></label>
    <div><button disabled={action.busy || !selected || !reason.trim()}>{action.busy ? 'Saving…' : 'Record Verified Annotation'}</button></div>
    <Failure error={action.error} />
  </form>
}

export function CaseScreen({ id, csrf }: { id: string; csrf: string }) {
  const detail = useQuery<CaseDetail>(`/cases/${encodeURIComponent(id)}`)
  const registry = useRegistry()
  const names = registryNames(registry.data)
  const current = detail.data?.case
  const evidences = list(detail.data?.links).filter(link => link.role === 'evidence')
  const pending = list(detail.data?.links).filter(link => link.role === 'reply' && link.state === 'pending')
  const observed = list(detail.data?.observed_replies)
  return <>
    <a className="back" href="#/cases">← Mail Cases</a>
    <PageHeading eyebrow="Mail Case" title={current?.title.value || 'Case detail'} description={current && `Created ${dateTime(current.created_at)}`}>
      <button className="secondary" type="button" onClick={detail.reload}>Refresh case</button>
    </PageHeading>
    {detail.loading && <Notice>Loading the case, links, and history…</Notice>}
    <Failure error={detail.error} retry={detail.reload} />
    {current && detail.data && <>
      <div className="grid"><Card title="Case facts">
        <dl className="facts">
          <CaseFact label="Title" value={current.title} name={current.title.value} />
          <CaseFact label="Lifecycle" value={current.lifecycle} name={labelFor(current.lifecycle.value)} />
          <CaseFact label="System" value={current.system_id} name={names.system(current.system_id.value)} />
          <CaseFact label="Primary Assignee" value={current.primary_assignee_id} name={names.owner(current.primary_assignee_id.value)} />
          <CaseFact label="Collaborators" value={current.collaborator_ids} name={list(current.collaborator_ids.value).map(names.owner).join(', ')} />
        </dl>
      </Card><Card title="Edit case facts">
        <Failure error={registry.error} retry={registry.reload} />
        <CaseForm key={current.updated_at} csrf={csrf} current={current} registry={registry.data} operations={list(detail.data.operations)} onSaved={detail.reload} refresh={detail.reload} />
      </Card></div>
      <div className="grid"><Card title="Evidence links">
        {!evidences.length && <Empty>No email evidence is linked.</Empty>}
        <ul className="records">{evidences.map(link => <li key={link.mail.id}><LinkInfo link={link} />{link.mail.evidence_revision && <p className="small">Evidence revision <code>{link.mail.evidence_revision}</code></p>}</li>)}</ul>
      </Card><Card title="Observed Replies">
        {!observed.length && <Empty>No observed reply in the selected folders and time window.</Empty>}
        <ul className="records">{observed.map(link => <li key={link.mail.id}><LinkInfo link={link} /></li>)}</ul>
        {!!pending.length && <><h3>Reply link suggestions</h3><ul className="records">{pending.map(link => <ReplyReview csrf={csrf} id={id} link={link} key={link.mail.id} reload={detail.reload} />)}</ul></>}
      </Card></div>
      <Card title="History">
        {!list(detail.data.operations).length && <Empty>No case operations have been recorded.</Empty>}
        <ul className="records">{list(detail.data.operations).map(operation => <li key={operation.id}>
          <div className="record-line"><strong>#{operation.id} · {labelFor(operation.kind || '')}</strong><Tag>{labelFor(operation.source || '')}</Tag></div>
          <p>{operation.reason}</p>
          <p className="small">Actor {operation.actor_id || display(operation.actor)} · Event {dateTime(operation.event_time)} · Recorded {dateTime(operation.recorded_at)} · Commit {operation.commit_sequence}</p>
          {operation.decision_basis_id && <p className="small">Decision Basis <a href={`#/review/${encodeURIComponent(operation.decision_basis_id)}`}>{operation.decision_basis_id}</a></p>}
          <dl className="facts compact">{list(detail.data?.events).filter(event => event.operation_id === operation.id).map((event, index) => <div key={index}>
            <dt>{labelFor(String(event.aspect))}</dt><dd>{display(event.before)} → {display(event.after)}</dd>
          </div>)}</dl>
        </li>)}</ul>
      </Card>
      <div className="grid"><Card title="Human Corrections">
        {!list(detail.data.corrections).length && <Empty>No Human Corrections recorded.</Empty>}
        <ul className="records">{list(detail.data.corrections).map((item, index) => <li key={index}>Operation #{display(item.operation_id)}<pre className="code-block">{JSON.stringify(item.changes, null, 2)}</pre></li>)}</ul>
      </Card><Card title="Verified Annotations">
        <ul className="records">{list(detail.data.annotations).map((item, index) => <li key={index}>Operation #{display(item.operation_id)} · verified review #{display(item.review_operation_id)}</li>)}</ul>
        <VerifyDecision data={detail.data} csrf={csrf} reload={detail.reload} />
      </Card></div>
    </>}
  </>
}
