import { useState } from 'react'
import { APIError, list } from './api'
import type { Fields, Issue, MailCase, Operation, Registry } from './api'
import { Failure, Notice, useCommit, useQuery } from './shared'

function registryOwners(registry?: Registry) {
  return [...new Map(list(registry?.systems).flatMap(system => [system.primary_owner, ...list(system.alternate_owners)])
    .flatMap(owner => owner?.id ? [[owner.id, owner.name] as const] : [])).entries()]
}

export function useRegistry() {
  const registry = useQuery<Registry>('/registry')
  return { ...registry, error: registry.error instanceof APIError && registry.error.status === 404 ? undefined : registry.error }
}

export function registryNames(registry?: Registry) {
  return {
    owner: (id: string) => registryOwners(registry).find(([key]) => key === id)?.[1] ?? id,
    system: (id: string) => list(registry?.systems).find(system => system.id === id)?.name ?? id,
  }
}

function options(entries: [string, string][], selected: string[]) {
  const missing = selected.filter(id => id && !entries.some(([key]) => key === id))
  return [...entries, ...missing.map(id => [id, id] as [string, string])]
    .map(([id, name]) => <option key={id} value={id}>{name}</option>)
}

function operationBasis(operation: Operation) {
  return operation.basis_id || operation.decision_basis_id
}

export function CaseForm({ csrf, mailID, proposal, current, operations = [], registry, onSaved, refresh }: {
  csrf: string
  mailID?: string
  proposal?: { id: string; issue: Issue }
  current?: MailCase
  operations?: Operation[]
  registry?: Registry
  onSaved: (id: string) => void
  refresh?: () => void
}) {
  const initial: Fields = {
    title: current?.title.value ?? proposal?.issue.title ?? '',
    system_id: current?.system_id.value ?? proposal?.issue.system_id ?? '',
    primary_assignee_id: current?.primary_assignee_id.value ?? proposal?.issue.owner_id ?? '',
    collaborator_ids: current?.collaborator_ids.value ?? [],
    lifecycle: current?.lifecycle.value ?? 'pending_confirmation',
  }
  const [fields, setFields] = useState(initial)
  const [reason, setReason] = useState('')
  const [correctionChoice, setCorrectionChoice] = useState(false)
  const [proposalChange, setProposalChange] = useState<'' | 'correction' | 'business'>('')
  const [verify, setVerify] = useState(false)
  const [operationID, setOperationID] = useState<number>()
  const commit = useCommit(csrf)
  const systems = list(registry?.systems).flatMap(system => system.id ? [[system.id, system.name] as [string, string]] : [])
  const owners = registryOwners(registry)
  const reviewOperations = operations.filter(operationBasis)
  const changedAspects = (Object.keys(fields) as (keyof Fields)[]).filter(key => JSON.stringify(fields[key]) !== JSON.stringify(initial[key]))
  const expectedVersions = current ? Object.fromEntries(changedAspects.map(key => [key, current[key].version])) : undefined
  const changed = current ? Object.fromEntries(changedAspects.map(key => [key, fields[key]])) : fields
  // A value changed from Codex's proposal must be classified explicitly, so a
  // real prediction error is never silently recorded as a routine change.
  const proposed = proposal && !current ? { title: proposal.issue.title.trim(), system_id: proposal.issue.system_id, primary_assignee_id: proposal.issue.owner_id } : undefined
  const proposalChanged = !!proposed && (fields.title.trim() !== proposed.title || fields.system_id !== proposed.system_id || fields.primary_assignee_id !== proposed.primary_assignee_id)
  const correction = proposed ? proposalChanged && proposalChange === 'correction' : correctionChoice
  function set<K extends keyof Fields>(key: K, value: Fields[K]) { setFields(previous => ({ ...previous, [key]: value })) }
  return <form className="form" onSubmit={event => {
    event.preventDefault()
    if (!reason.trim() || !fields.title.trim()) return
    void commit.commit({
      kind: current ? 'update' : 'create',
      case_id: current?.id,
      mail_id: mailID,
      proposal_id: proposal?.id,
      fields: { ...changed, ...(!current || changedAspects.includes('title') ? { title: fields.title.trim() } : {}) },
      expected_versions: expectedVersions,
      reason: reason.trim(),
      correction,
      verify,
      review_operation_id: correction && current ? operationID : undefined,
    }, receipt => onSaved(receipt.case_id))
  }}>
    <label>Case title <input required value={fields.title} onChange={event => set('title', event.currentTarget.value)} /></label>
    <div className="form-grid">
      <label>System <select value={fields.system_id} onChange={event => set('system_id', event.currentTarget.value)}>
        <option value="">Unassigned</option>{options(systems, [fields.system_id])}
      </select></label>
      <label>Primary Assignee <select value={fields.primary_assignee_id} onChange={event => setFields(previous => ({
        ...previous, primary_assignee_id: event.target.value, collaborator_ids: previous.collaborator_ids.filter(id => id !== event.target.value),
      }))}><option value="">Unassigned</option>{options(owners, [fields.primary_assignee_id])}</select></label>
    </div>
    {options(owners, fields.collaborator_ids).length > 0 && <label>Collaborators <select multiple size={Math.min(4, Math.max(2, owners.length))} value={fields.collaborator_ids}
      onChange={event => set('collaborator_ids', Array.from(event.currentTarget.selectedOptions, option => option.value))}>
      {options(owners.filter(([id]) => id !== fields.primary_assignee_id), fields.collaborator_ids)}
    </select></label>}
    <label>Case Lifecycle <select value={fields.lifecycle} onChange={event => set('lifecycle', event.currentTarget.value)}>
      <option value="pending_confirmation">Pending confirmation</option><option value="pending">Pending</option>
      {current && <option value="closed">Closed</option>}
    </select></label>
    <label>Reason <textarea required rows={2} value={reason} onChange={event => setReason(event.currentTarget.value)} /></label>
    {proposalChanged && <fieldset><legend>You changed Codex's proposal. How should this be recorded?</legend>
      <label className="check"><input type="radio" name="proposal-change" required checked={proposalChange === 'correction'} onChange={() => setProposalChange('correction')} /> Human Correction: the proposal was wrong for this evidence</label>
      <label className="check"><input type="radio" name="proposal-change" required checked={proposalChange === 'business'} onChange={() => setProposalChange('business')} /> Business change: the proposal fit the evidence, but the case is organised differently</label>
    </fieldset>}
    {!proposed && reviewOperations.length > 0 && <label className="check"><input type="checkbox" checked={correctionChoice} onChange={event => setCorrectionChoice(event.currentTarget.checked)} /> Record a Human Correction</label>}
    {current && correction && <label>Earlier reviewed decision <select required value={operationID ?? ''} onChange={event => setOperationID(Number(event.currentTarget.value) || undefined)}>
      <option value="">Choose an operation</option>{reviewOperations.map(operation => <option key={operation.id} value={operation.id}>#{operation.id} · {operation.reason}</option>)}
    </select></label>}
    {proposal && <label className="check"><input type="checkbox" checked={verify} onChange={event => setVerify(event.currentTarget.checked)} /> Mark as a Verified Annotation</label>}
    <Failure error={commit.error} />
    {commit.error instanceof APIError && commit.error.differences.length > 0 && refresh && <Notice tone="warning">
      Refresh the current state and review the changes before committing again. <button type="button" className="secondary" onClick={refresh}>Refresh</button>
    </Notice>}
    <div><button disabled={commit.busy || !reason.trim() || !fields.title.trim() || (!!current && !changedAspects.length) || (proposalChanged && !proposalChange)}>{commit.busy ? 'Saving…' : current ? 'Save case changes' : 'Create Mail Case'}</button></div>
  </form>
}

export function decisionOperations(operations?: Operation[] | null) {
  return list(operations).filter(operationBasis)
}
