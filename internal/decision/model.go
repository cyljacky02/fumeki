package decision

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/cyljacky02/fumeki/internal/access"
	"github.com/cyljacky02/fumeki/internal/store"
)

// CompletionSchema journals the validated provider outcome before publishing
// it to the Review queue. A restart can resume publication without re-calling Codex.
const CompletionSchema = `
CREATE TABLE decision_finished_classifications (
 basis_id TEXT PRIMARY KEY NOT NULL REFERENCES decision_bases(id),
 kind TEXT NOT NULL, disposition TEXT NOT NULL, reason TEXT NOT NULL,
 issues_json TEXT NOT NULL CHECK(json_valid(issues_json)), recorded_at TEXT NOT NULL
);
CREATE TRIGGER decision_finished_no_update BEFORE UPDATE ON decision_finished_classifications
BEGIN SELECT RAISE(ABORT, 'provider outcome is immutable'); END;
CREATE TRIGGER decision_finished_no_delete BEFORE DELETE ON decision_finished_classifications
BEGIN SELECT RAISE(ABORT, 'provider outcome is immutable'); END;
`

// Schema owns Decision Basis, Classification Records and provider provenance.
// An attempt and its result are separate append-only facts. A crash before
// the result is journaled leaves a visible unresolved attempt.
const Schema = `
CREATE TABLE decision_candidate_views (
 id TEXT PRIMARY KEY NOT NULL,
 rendered_json TEXT NOT NULL CHECK(json_valid(rendered_json))
);
CREATE TABLE decision_bases (
 id TEXT PRIMARY KEY NOT NULL,
 logical_email_id TEXT NOT NULL,
 mailbox_id TEXT NOT NULL,
 evidence_revisions_json TEXT NOT NULL CHECK(json_valid(evidence_revisions_json)),
 candidate_view_id TEXT NOT NULL REFERENCES decision_candidate_views(id),
 rendered_schema_json TEXT NOT NULL CHECK(json_valid(rendered_schema_json)),
 registry_revision INTEGER REFERENCES registry_revisions(id),
 ledger_seq INTEGER NOT NULL,
 ruleset_version TEXT,
 policy_version TEXT NOT NULL,
 prompt_version TEXT NOT NULL,
 schema_version TEXT NOT NULL,
 activation_generation INTEGER NOT NULL,
 created_at TEXT NOT NULL
);
CREATE INDEX decision_bases_mailbox ON decision_bases(mailbox_id, created_at, id);
CREATE TABLE decision_provider_attempts (
 basis_id TEXT NOT NULL REFERENCES decision_bases(id),
 config_hash TEXT NOT NULL,
 purpose TEXT NOT NULL,
 isolation_mechanism TEXT NOT NULL,
 cli_version TEXT NOT NULL,
 started_at TEXT NOT NULL,
 PRIMARY KEY (basis_id, config_hash, purpose)
);
CREATE TABLE decision_provider_runs (
 basis_id TEXT NOT NULL,
 config_hash TEXT NOT NULL,
 purpose TEXT NOT NULL,
 finished_at TEXT NOT NULL,
 duration_ms INTEGER NOT NULL CHECK(duration_ms >= 0),
 status TEXT NOT NULL,
 reason TEXT NOT NULL,
 raw_stdout TEXT NOT NULL,
 raw_stderr TEXT NOT NULL,
 output_truncated INTEGER NOT NULL CHECK(output_truncated IN (0, 1)),
 PRIMARY KEY (basis_id, config_hash, purpose),
 FOREIGN KEY (basis_id, config_hash, purpose) REFERENCES decision_provider_attempts(basis_id, config_hash, purpose)
);
CREATE TABLE decision_classifications (
 basis_id TEXT PRIMARY KEY NOT NULL REFERENCES decision_bases(id),
 kind TEXT NOT NULL CHECK(kind IN ('actionable','no_case','excluded','unclassified')),
 disposition TEXT NOT NULL CHECK(disposition IN ('review','deferred')),
 reason TEXT NOT NULL,
 issues_json TEXT NOT NULL CHECK(json_valid(issues_json)),
 recorded_at TEXT NOT NULL
);
CREATE TRIGGER decision_views_no_update BEFORE UPDATE ON decision_candidate_views
BEGIN SELECT RAISE(ABORT, 'decision candidate views are immutable'); END;
CREATE TRIGGER decision_views_no_delete BEFORE DELETE ON decision_candidate_views
BEGIN SELECT RAISE(ABORT, 'decision candidate views are immutable'); END;
CREATE TRIGGER decision_bases_no_update BEFORE UPDATE ON decision_bases
BEGIN SELECT RAISE(ABORT, 'decision bases are immutable'); END;
CREATE TRIGGER decision_bases_no_delete BEFORE DELETE ON decision_bases
BEGIN SELECT RAISE(ABORT, 'decision bases are immutable'); END;
CREATE TRIGGER decision_attempts_no_update BEFORE UPDATE ON decision_provider_attempts
BEGIN SELECT RAISE(ABORT, 'decision provider attempts are immutable'); END;
CREATE TRIGGER decision_attempts_no_delete BEFORE DELETE ON decision_provider_attempts
BEGIN SELECT RAISE(ABORT, 'decision provider attempts are immutable'); END;
CREATE TRIGGER decision_runs_no_update BEFORE UPDATE ON decision_provider_runs
BEGIN SELECT RAISE(ABORT, 'decision provider runs are immutable'); END;
CREATE TRIGGER decision_runs_no_delete BEFORE DELETE ON decision_provider_runs
BEGIN SELECT RAISE(ABORT, 'decision provider runs are immutable'); END;
CREATE TRIGGER decision_classifications_no_update BEFORE UPDATE ON decision_classifications
BEGIN SELECT RAISE(ABORT, 'classification records are immutable'); END;
CREATE TRIGGER decision_classifications_no_delete BEFORE DELETE ON decision_classifications
BEGIN SELECT RAISE(ABORT, 'classification records are immutable'); END;
`

const (
	Review   = "review"
	Deferred = "deferred"

	PromptVersion = "m1-extract-classify-v1"
	SchemaVersion = "m1-extract-classify-v1"
	PolicyVersion = "m1-review-only-v1"
)

var ErrInvalidRequest = errors.New("invalid decision request")

type Request struct {
	LogicalEmailID string `json:"logical_email_id"`
	// MailboxID names the representative Mailbox Item, not the mailbox address.
	MailboxID      string `json:"mailbox_id"`
	IdempotencyKey string `json:"idempotency_key"`
	LedgerSeq      int64  `json:"ledger_seq,omitempty"`
	// Admit, when set, re-checks that the mail is still in the analysis scope
	// immediately before the provider call. Scope locks are not held across
	// the call, so a scope change never waits for Codex.
	Admit func(context.Context) error `json:"-"`
}

// Evidence includes only the mail content that this analysis needs. RevisionID
// identifies the immutable revision containing these fields.
type Evidence struct {
	RevisionID string `json:"revision_id"`
	Subject    string `json:"subject"`
	Text       string `json:"text"`
}

type EvidenceLoader func(ctx context.Context, actor access.Actor, logicalEmailID, mailboxID string) ([]Evidence, error)

type Basis struct {
	ID                   string          `json:"id"`
	LogicalEmailID       string          `json:"logical_email_id"`
	MailboxID            string          `json:"mailbox_id"`
	EvidenceRevisions    []string        `json:"evidence_revisions"`
	CandidateViewID      string          `json:"candidate_view_id"`
	CandidateView        json.RawMessage `json:"candidate_view"`
	RenderedSchema       json.RawMessage `json:"rendered_schema"`
	RegistryRevision     int64           `json:"registry_revision"`
	LedgerSeq            int64           `json:"ledger_seq"`
	RuleSetVersion       string          `json:"ruleset_version,omitempty"`
	PolicyVersion        string          `json:"policy_version"`
	PromptVersion        string          `json:"prompt_version"`
	SchemaVersion        string          `json:"schema_version"`
	ActivationGeneration int64           `json:"activation_generation"`
	CreatedAt            string          `json:"created_at"`
}

type Issue struct {
	Slot        int      `json:"slot"`
	ProposalID  string   `json:"proposal_id"`
	Title       string   `json:"title"`
	SystemID    string   `json:"system_id"`
	OwnerID     string   `json:"owner_id"`
	EvidenceIDs []string `json:"evidence_ids"`
}

type Classification struct {
	BasisID        string  `json:"basis_id"`
	LogicalEmailID string  `json:"logical_email_id"`
	MailboxID      string  `json:"mailbox_id"`
	Kind           string  `json:"kind"`
	Disposition    string  `json:"disposition"`
	Reason         string  `json:"reason"`
	Issues         []Issue `json:"issues"`
}

type Proposal = Classification

type Service struct {
	DB       *store.DB
	Runner   RunnerConfig
	Evidence EvidenceLoader
}

type rowReader interface{ Scan(...any) error }

const selectBasis = `SELECT b.id, b.logical_email_id, b.mailbox_id, b.evidence_revisions_json, b.candidate_view_id, v.rendered_json,
 b.rendered_schema_json, b.registry_revision, b.ledger_seq, b.ruleset_version, b.policy_version,
 b.prompt_version, b.schema_version, b.activation_generation, b.created_at
 FROM decision_bases b JOIN decision_candidate_views v ON v.id = b.candidate_view_id WHERE b.id = ?`

func scanBasis(row rowReader) (Basis, error) {
	var basis Basis
	var evidence, candidate, schema []byte
	var rules sql.NullString
	var revision sql.NullInt64
	err := row.Scan(&basis.ID, &basis.LogicalEmailID, &basis.MailboxID, &evidence, &basis.CandidateViewID, &candidate,
		&schema, &revision, &basis.LedgerSeq, &rules, &basis.PolicyVersion, &basis.PromptVersion,
		&basis.SchemaVersion, &basis.ActivationGeneration, &basis.CreatedAt)
	if err != nil {
		return Basis{}, err
	}
	if err := json.Unmarshal(evidence, &basis.EvidenceRevisions); err != nil {
		return Basis{}, err
	}
	basis.RegistryRevision, basis.RuleSetVersion = revision.Int64, rules.String
	basis.CandidateView, basis.RenderedSchema = candidate, schema
	return basis, nil
}

// GetBasisTx reads immutable input provenance in a Case writer transaction.
// The caller enforces and audits access on its command before opening the tx.
func GetBasisTx(ctx context.Context, tx *sql.Tx, actor access.Actor, basisID string) (Basis, error) {
	basis, err := scanBasis(tx.QueryRowContext(ctx, selectBasis, basisID))
	if err != nil {
		return Basis{}, err
	}
	if !access.Allowed(actor, "review", mailboxResource(basis.MailboxID)) && !access.Allowed(actor, "read", mailboxResource(basis.MailboxID)) {
		return Basis{}, access.ErrDenied
	}
	return basis, nil
}

const selectClassifications = `SELECT b.id, b.logical_email_id, b.mailbox_id,
 COALESCE(c.kind, 'unclassified'), COALESCE(c.disposition, 'deferred'),
 COALESCE(c.reason, 'provider attempt pending or interrupted'), COALESCE(c.issues_json, '[]')
 FROM decision_bases b LEFT JOIN decision_classifications c ON c.basis_id = b.id`

func scanClassification(row rowReader) (Classification, error) {
	var c Classification
	var issueJSON []byte
	if err := row.Scan(&c.BasisID, &c.LogicalEmailID, &c.MailboxID, &c.Kind, &c.Disposition, &c.Reason, &issueJSON); err != nil {
		return Classification{}, err
	}
	if err := json.Unmarshal(issueJSON, &c.Issues); err != nil {
		return Classification{}, err
	}
	return c, nil
}

// GetProposalTx returns the actionable Review slots in their original order.
// The caller enforces and audits access on its command before opening the tx.
func GetProposalTx(ctx context.Context, tx *sql.Tx, actor access.Actor, basisID string) (Proposal, error) {
	p, err := scanClassification(tx.QueryRowContext(ctx, selectClassifications+` WHERE b.id = ? AND c.kind = 'actionable'`, basisID))
	if err != nil {
		return Proposal{}, err
	}
	if !access.Allowed(actor, "review", mailboxResource(p.MailboxID)) && !access.Allowed(actor, "read", mailboxResource(p.MailboxID)) {
		return Proposal{}, access.ErrDenied
	}
	return p, nil
}

func mailboxResource(id string) access.Resource { return access.Resource{ID: id, Scope: "mailbox"} }
