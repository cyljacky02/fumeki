package cases

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"
)

func persist(ctx context.Context, tx *sql.Tx, op Operation, key, hash string, changes []Change, pending, link *Link, correction *Correction, annotation *Annotation) (int64, error) {
	projection, err := json.Marshal(op.After.Case)
	if err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO mail_cases(id,commit_sequence,projection_json) VALUES(?,?,?)
		ON CONFLICT(id) DO UPDATE SET commit_sequence=excluded.commit_sequence, projection_json=excluded.projection_json`, op.CaseID, op.CommitSequence, projection); err != nil {
		return 0, err
	}
	// The unique commit sequence gives this operation a stable identity before
	// any row is written. Canonical JSON and indexed columns are inserted once.
	op.ID = op.CommitSequence
	documents, err := encode(op.Before, op.After, op.EvidenceRefs, op)
	if err != nil {
		return 0, err
	}
	eventTime, recordedAt := clock(op.EventTime), clock(op.RecordedAt)
	v := op.Versions
	_, err = tx.ExecContext(ctx, `INSERT INTO case_operations(id,case_id,actor_id,source,kind,idempotency_key,request_hash,reason,
		decision_basis_id,proposal_id,review_operation_id,evidence_refs_json,before_json,after_json,details_json,event_time,recorded_at,
		commit_sequence,registry_revision,prompt_version,schema_version,ruleset_version,policy_version,activation_generation)
		VALUES(?,?,?,?,?,?,?,?,NULLIF(?,''),NULLIF(?,''),NULLIF(?,0),?,?,?,?,?,?,?,NULLIF(?,0),NULLIF(?,''),NULLIF(?,''),NULLIF(?,''),NULLIF(?,''),?)`,
		op.ID, op.CaseID, op.ActorID, op.Source, op.Kind, key, hash, op.Reason, op.BasisID, op.ProposalID, op.ReviewOperationID,
		documents[2], documents[0], documents[1], documents[3], eventTime, recordedAt, op.CommitSequence,
		v.RegistryRevision, v.PromptVersion, v.SchemaVersion, v.RulesetVersion, v.PolicyVersion, v.ActivationGeneration)
	if err != nil {
		return 0, err
	}
	if err := rememberKey(ctx, tx, op.ActorID, key, hash, op.ID); err != nil {
		return 0, err
	}
	if pending != nil {
		if _, err := appendLink(ctx, tx, op, *pending); err != nil {
			return 0, err
		}
	}
	if link != nil {
		id, err := appendLink(ctx, tx, op, *link)
		if err != nil {
			return 0, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO case_email_links(case_id,mail_id,role,history_id) VALUES(?,?,?,?)
			ON CONFLICT(case_id,mail_id,role) DO UPDATE SET history_id=excluded.history_id`, op.CaseID, link.Mail.ID, link.Role, id); err != nil {
			return 0, err
		}
	}
	for index, change := range changes {
		if err := appendEvent(ctx, tx, op, index, change); err != nil {
			return 0, err
		}
	}
	if correction != nil {
		correction.OperationID = op.ID
		data, err := json.Marshal(correction)
		if err != nil {
			return 0, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO case_human_corrections(operation_id,case_id,details_json) VALUES(?,?,?)`, op.ID, op.CaseID, data); err != nil {
			return 0, err
		}
	}
	if annotation != nil {
		annotation.OperationID = op.ID
		if annotation.ReviewOperationID == 0 {
			annotation.ReviewOperationID = op.ID
		}
		data, err := json.Marshal(annotation)
		if err != nil {
			return 0, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO case_verified_annotations(operation_id,case_id,review_operation_id,details_json) VALUES(?,?,?,?)`, op.ID, op.CaseID, annotation.ReviewOperationID, data); err != nil {
			return 0, err
		}
	}
	return op.ID, nil
}

func appendLink(ctx context.Context, tx *sql.Tx, op Operation, link Link) (int64, error) {
	data, err := json.Marshal(link)
	if err != nil {
		return 0, err
	}
	var id int64
	err = tx.QueryRowContext(ctx, `INSERT INTO case_email_link_history(operation_id,case_id,mail_id,role,state,source,confirmed,event_time,recorded_at,commit_sequence,details_json)
		VALUES(?,?,?,?,?,?,?,?,?,?,?) RETURNING id`, op.ID, op.CaseID, link.Mail.ID, link.Role, link.State, link.Source, link.Confirmed,
		clock(link.EventTime), clock(link.RecordedAt), link.CommitSequence, data).Scan(&id)
	return id, err
}

func appendEvent(ctx context.Context, tx *sql.Tx, op Operation, ordinal int, change Change) error {
	v := op.Versions
	// IDs reserve one slot per aspect and sort in ledger order.
	event := Event{ID: op.CommitSequence*16 + int64(ordinal), OperationID: op.ID, CaseID: op.CaseID, Aspect: change.Aspect, Before: change.Before, After: change.After,
		Versions: v, EventTime: op.EventTime, RecordedAt: op.RecordedAt, CommitSequence: op.CommitSequence}
	data, err := json.Marshal(event)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO case_events(id,operation_id,case_id,aspect,event_time,recorded_at,commit_sequence,
		registry_revision,prompt_version,schema_version,ruleset_version,policy_version,activation_generation,details_json)
		VALUES(?,?,?,?,?,?,?,NULLIF(?,0),NULLIF(?,''),NULLIF(?,''),NULLIF(?,''),NULLIF(?,''),?,?)`,
		event.ID, op.ID, op.CaseID, event.Aspect, clock(event.EventTime), clock(event.RecordedAt), op.CommitSequence,
		v.RegistryRevision, v.PromptVersion, v.SchemaVersion, v.RulesetVersion, v.PolicyVersion, v.ActivationGeneration, data)
	return err
}

func encode(values ...any) ([][]byte, error) {
	out := make([][]byte, len(values))
	for i, value := range values {
		data, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		out[i] = data
	}
	return out, nil
}

func clock(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }
