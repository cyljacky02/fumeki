package decision

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/cyljacky02/fumeki/internal/access"
	"github.com/cyljacky02/fumeki/internal/registry"
)

const providerPurpose = "extract-and-classify"

func (s Service) Probe(ctx context.Context, actor access.Actor) (ProbeResult, error) {
	if err := access.Check(ctx, s.DB, actor, "read", access.Resource{ID: "codex-runner", Scope: "local"}, false); err != nil {
		return ProbeResult{}, err
	}
	env, err := s.environment()
	if err != nil {
		_, cliErr := resolveCodex(s.Runner.CodexPath)
		return ProbeResult{Status: "BLOCKED", Reason: err.Error(), Mechanism: isolationMechanism, ResidualRisks: residualRisks, CLIAvailable: cliErr == nil}, nil
	}
	defer env.close()
	return s.probe(ctx, env), nil
}

// PreflightResult reports one synthetic classification through the real
// runner path: signed-in exec flags, output schema and event parser.
type PreflightResult struct {
	Probe  ProbeResult `json:"probe"`
	Status string      `json:"status"`
	Reason string      `json:"reason"`
	Issues int         `json:"issues"`
}

var preflightView = candidateView{Systems: []registry.System{
	{ID: "preflight-billing", Name: "Billing (synthetic)", PrimaryOwner: registry.Owner{ID: "preflight-owner-a", Name: "Owner A (synthetic)"}},
	{ID: "preflight-portal", Name: "Portal (synthetic)", PrimaryOwner: registry.Owner{ID: "preflight-owner-b", Name: "Owner B (synthetic)"}},
}}

var preflightEvidence = []Evidence{{RevisionID: "preflight-rev", Subject: "Two problems (synthetic preflight)",
	Text: "This is a synthetic MailOps preflight message.\n1) Invoice INV-0001 shows the wrong amount.\n2) I cannot sign in to the customer portal."}}

// Preflight makes one provider call with synthetic input only. It persists
// nothing and never reads mail; use it before analyzing real mail.
func (s Service) Preflight(ctx context.Context, actor access.Actor) (PreflightResult, error) {
	probe, err := s.Probe(ctx, actor)
	if err != nil {
		return PreflightResult{}, err
	}
	result := PreflightResult{Probe: probe, Status: "blocked", Reason: probe.Reason}
	if probe.Status != "READY" {
		return result, nil
	}
	env, err := s.environment()
	if err != nil {
		result.Reason = err.Error()
		return result, nil
	}
	defer env.close()
	basis := Basis{ID: "preflight", EvidenceRevisions: []string{"preflight-rev"}}
	if err := renderBasis(&basis, preflightView); err != nil {
		return PreflightResult{}, err
	}
	prompt, err := renderPrompt(preflightView, preflightEvidence)
	if err != nil {
		return PreflightResult{}, err
	}
	callCtx, done := context.WithTimeout(ctx, s.Runner.deadline())
	defer done()
	status, record := finishAnalysis(basis, preflightView, env.execute(callCtx, basis.RenderedSchema, prompt))
	result.Status, result.Reason, result.Issues = status, record.Reason, len(record.Issues)
	return result, nil
}

func (s Service) environment() (*runEnvironment, error) {
	config := s.Runner
	if config.DataDir != "" {
		actual, err := filepath.EvalSymlinks(config.DataDir)
		if err != nil || actual != s.DB.Dir {
			return nil, errors.New("configured runner data directory differs from the active MailOps database directory")
		}
	}
	config.DataDir = s.DB.Dir
	return prepareEnvironment(config)
}

func (s Service) probe(ctx context.Context, env *runEnvironment) ProbeResult {
	probeCtx, done := context.WithTimeout(ctx, min(s.Runner.deadline(), 10*time.Second))
	defer done()
	return env.probe(probeCtx)
}

// Analyze returns a persisted Classification Record or a Deferred record for
// a pending/interrupted attempt. A new explicit idempotency key is needed to
// retry an interrupted or blocked basis.
func (s Service) Analyze(ctx context.Context, actor access.Actor, req Request) (Classification, error) {
	if err := validateRequest(req); err != nil {
		return Classification{}, err
	}
	if err := access.Check(ctx, s.DB, actor, "work", mailboxResource(req.MailboxID), true); err != nil {
		return Classification{}, err
	}
	basis, err := s.newBasis(ctx, req)
	if err != nil {
		return Classification{}, err
	}
	if err := s.publishFinished(ctx, basis.ID); err != nil {
		return Classification{}, err
	}
	if c, err := s.classification(ctx, basis.ID); !errors.Is(err, sql.ErrNoRows) {
		return c, err
	}

	view := candidateView{Systems: []registry.System{}}
	var evidence []Evidence
	var deferred string
	if s.Evidence == nil {
		deferred = "evidence loader unavailable"
	} else {
		evidence, err = s.Evidence(ctx, actor, req.LogicalEmailID, req.MailboxID)
		if errors.Is(err, access.ErrDenied) {
			return Classification{}, err
		}
		var notReady *EvidenceNotReady
		if errors.As(err, &notReady) {
			deferred, evidence = notReady.Reason, nil
		} else if err != nil {
			deferred = "evidence could not be loaded"
			evidence = nil
		} else {
			basis.EvidenceRevisions, deferred = evidenceStatus(evidence)
		}
	}
	if len(basis.EvidenceRevisions) == 0 && deferred == "" {
		deferred = "email evidence is not ready"
	}
	rev, err := registry.Latest(ctx, s.DB, actor)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Classification{}, err
	}
	if err == nil {
		basis.RegistryRevision, view.Systems = rev.ID, rev.Systems
	} else if deferred == "" {
		deferred = "System Registry has no imported revision"
	}
	if err := renderBasis(&basis, view); err != nil {
		return Classification{}, err
	}
	var terminal *Classification
	if deferred != "" {
		c := classificationFor(basis, "unclassified", Deferred, deferred)
		terminal = &c
	}
	inserted, err := s.persistBasis(ctx, basis, terminal)
	if err != nil {
		return Classification{}, err
	}
	if !inserted || terminal != nil {
		return s.classification(ctx, basis.ID)
	}

	config := s.Runner
	probe := ProbeResult{Mechanism: isolationMechanism, Status: "BLOCKED"}
	env, err := s.environment()
	if err != nil {
		probe.Reason = err.Error()
	} else {
		defer env.close()
		config = env.config
		probe = s.probe(ctx, env)
	}
	if ctx.Err() != nil {
		return Classification{}, ctx.Err()
	}
	configHash := hashJSON([]any{config, probe.CLIVersion, probe.Mechanism})
	started := time.Now()
	if err := s.persistAttempt(ctx, basis.ID, configHash, probe, started); err != nil {
		return Classification{}, err
	}
	var r processResult
	var record Classification
	status := "blocked"
	if req.Admit != nil {
		if err := req.Admit(ctx); err != nil {
			if ctx.Err() != nil {
				return Classification{}, ctx.Err()
			}
			probe.Status, probe.Reason = "BLOCKED", "mail left the analysis scope before the Codex call"
		}
	}
	if probe.Status != "READY" {
		record = classificationFor(basis, "unclassified", Deferred, probe.Reason)
	} else {
		prompt, err := renderPrompt(view, evidence)
		if err != nil {
			return Classification{}, err
		}
		callCtx, done := context.WithTimeout(ctx, config.deadline())
		r = env.execute(callCtx, basis.RenderedSchema, prompt)
		done()
		status, record = finishAnalysis(basis, view, r)
	}

	// Journal the result first, then make it visible in the Review queue. A
	// restart can finish publication without making another provider call.
	persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := s.finishAttempt(persistCtx, basis.ID, configHash, started, status, r, record); err != nil {
		return Classification{}, err
	}
	if err := s.publishFinished(persistCtx, basis.ID); err != nil {
		return Classification{}, err
	}
	return record, nil
}

func finishAnalysis(basis Basis, view candidateView, r processResult) (string, Classification) {
	failure := func(status, reason string) (string, Classification) {
		return status, classificationFor(basis, "unclassified", Deferred, reason)
	}
	if r.err != nil {
		switch {
		case !r.started && !r.timedOut:
			return failure("blocked", r.reason())
		case r.timedOut:
			return failure("timeout", r.reason())
		default:
			return failure("failed", r.reason())
		}
	}
	payload, err := finalMessage(r.stdout)
	if err != nil {
		return failure("invalid_output", err.Error())
	}
	result, err := validateResponse(payload, view, basis.EvidenceRevisions)
	if err != nil {
		return failure("invalid_output", err.Error())
	}
	result.BasisID, result.LogicalEmailID, result.MailboxID = basis.ID, basis.LogicalEmailID, basis.MailboxID
	for i := range result.Issues {
		result.Issues[i].ProposalID = fmt.Sprintf("%s/%d", basis.ID, result.Issues[i].Slot)
	}
	return "completed", result
}

func (s Service) Exclude(ctx context.Context, actor access.Actor, req Request, reason string) (Classification, error) {
	if err := validateRequest(req); err != nil {
		return Classification{}, err
	}
	reason = strings.TrimSpace(reason)
	if reason == "" || len(reason) > 2048 {
		return Classification{}, fmt.Errorf("%w: exclusion requires a bounded reason", ErrInvalidRequest)
	}
	if err := access.Check(ctx, s.DB, actor, "work", mailboxResource(req.MailboxID), false); err != nil {
		return Classification{}, err
	}
	basis, err := s.newBasis(ctx, req)
	if err != nil {
		return Classification{}, err
	}
	if err := renderBasis(&basis, candidateView{Systems: []registry.System{}}); err != nil {
		return Classification{}, err
	}
	excluded := classificationFor(basis, "excluded", Review, reason)
	if _, err := s.persistBasis(ctx, basis, &excluded); err != nil {
		return Classification{}, err
	}
	return s.classification(ctx, basis.ID)
}

func (s Service) List(ctx context.Context, actor access.Actor, mailboxID string) ([]Classification, error) {
	if err := access.Check(ctx, s.DB, actor, "read", mailboxResource(mailboxID), true); err != nil {
		return nil, err
	}
	query := selectClassifications
	var args []any
	if mailboxID != "" {
		query += ` WHERE b.mailbox_id = ?`
		args = append(args, mailboxID)
	}
	rows, err := s.DB.Read.QueryContext(ctx, query+` ORDER BY b.created_at DESC, b.id DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Classification{}
	for rows.Next() {
		item, err := scanClassification(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s Service) Proposal(ctx context.Context, actor access.Actor, basisID string) (Proposal, error) {
	var mailbox string
	if err := s.DB.Read.QueryRowContext(ctx, `SELECT mailbox_id FROM decision_bases WHERE id = ?`, basisID).Scan(&mailbox); err != nil {
		return Proposal{}, err
	}
	if err := access.Check(ctx, s.DB, actor, "read", mailboxResource(mailbox), true); err != nil {
		return Proposal{}, err
	}
	return scanClassification(s.DB.Read.QueryRowContext(ctx, selectClassifications+` WHERE b.id = ? AND c.kind = 'actionable'`, basisID))
}

func (s Service) classification(ctx context.Context, basisID string) (Classification, error) {
	return scanClassification(s.DB.Read.QueryRowContext(ctx, selectClassifications+` WHERE b.id = ?`, basisID))
}

func validateRequest(req Request) error {
	if strings.TrimSpace(req.MailboxID) == "" || strings.TrimSpace(req.LogicalEmailID) == "" || strings.TrimSpace(req.IdempotencyKey) == "" || len(req.IdempotencyKey) > 512 || req.LedgerSeq < 0 {
		return ErrInvalidRequest
	}
	return nil
}

func (s Service) newBasis(ctx context.Context, req Request) (Basis, error) {
	basis := Basis{ID: hashJSON([]string{req.MailboxID, req.LogicalEmailID, req.IdempotencyKey}),
		LogicalEmailID: req.LogicalEmailID, MailboxID: req.MailboxID, EvidenceRevisions: []string{},
		PolicyVersion: PolicyVersion, PromptVersion: PromptVersion, SchemaVersion: SchemaVersion,
		CreatedAt: timestamp(time.Now())}
	if err := s.DB.Read.QueryRowContext(ctx, `SELECT seq FROM commit_clock WHERE id = 1`).Scan(&basis.LedgerSeq); err != nil {
		return Basis{}, err
	}
	if req.LedgerSeq > basis.LedgerSeq {
		return Basis{}, fmt.Errorf("%w: ledger sequence is in the future", ErrInvalidRequest)
	}
	if req.LedgerSeq > 0 {
		basis.LedgerSeq = req.LedgerSeq
	}
	return basis, nil
}

// EvidenceNotReady lets an evidence loader defer analysis with a precise,
// non-sensitive reason.
type EvidenceNotReady struct{ Reason string }

func (e *EvidenceNotReady) Error() string { return e.Reason }

func evidenceStatus(evidence []Evidence) ([]string, string) {
	revisions := make([]string, 0, len(evidence))
	seen := make(map[string]bool)
	bytes := 0
	ready := false
	invalid := false
	for _, e := range evidence {
		if strings.TrimSpace(e.RevisionID) == "" || seen[e.RevisionID] {
			invalid = true
			continue
		}
		revisions = append(revisions, e.RevisionID)
		seen[e.RevisionID] = true
		bytes += len(e.RevisionID) + len(e.Subject) + len(e.Text)
		ready = ready || strings.TrimSpace(e.Text) != ""
	}
	if invalid {
		return revisions, "invalid or duplicate evidence revision IDs"
	}
	if bytes > maxMailBytes {
		return revisions, "email evidence exceeds this task's input size limit"
	}
	if !ready {
		return revisions, "email body evidence is not ready"
	}
	return revisions, ""
}

func renderBasis(basis *Basis, view candidateView) error {
	candidate, err := json.Marshal(view)
	if err != nil {
		return err
	}
	basis.CandidateView, basis.CandidateViewID = candidate, hashBytes(candidate)
	basis.RenderedSchema, err = renderSchema(view, basis.EvidenceRevisions)
	return err
}

func (s Service) persistBasis(ctx context.Context, b Basis, terminal *Classification) (bool, error) {
	var inserted bool
	err := s.DB.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO decision_candidate_views VALUES (?, ?) ON CONFLICT(id) DO NOTHING`, b.CandidateViewID, b.CandidateView); err != nil {
			return err
		}
		evidence, err := json.Marshal(b.EvidenceRevisions)
		if err != nil {
			return err
		}
		ret, err := tx.ExecContext(ctx, `INSERT INTO decision_bases (id, logical_email_id, mailbox_id, evidence_revisions_json,
			candidate_view_id, rendered_schema_json, registry_revision, ledger_seq, ruleset_version,
			policy_version, prompt_version, schema_version, activation_generation, created_at)
			VALUES (?,?,?,?,?,?,NULLIF(?,0),?,NULLIF(?,''),?,?,?,?,?) ON CONFLICT(id) DO NOTHING`,
			b.ID, b.LogicalEmailID, b.MailboxID, evidence, b.CandidateViewID, b.RenderedSchema, b.RegistryRevision,
			b.LedgerSeq, b.RuleSetVersion, b.PolicyVersion, b.PromptVersion, b.SchemaVersion, b.ActivationGeneration, b.CreatedAt)
		if err != nil {
			return err
		}
		n, err := ret.RowsAffected()
		if err != nil {
			return err
		}
		inserted = n == 1
		if inserted && terminal != nil {
			return insertClassification(ctx, tx, *terminal)
		}
		return nil
	})
	return inserted, err
}

func (s Service) persistAttempt(ctx context.Context, basisID, configHash string, probe ProbeResult, started time.Time) error {
	return s.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO decision_provider_attempts VALUES (?, ?, ?, ?, ?, ?)`,
			basisID, configHash, providerPurpose, probe.Mechanism, probe.CLIVersion, timestamp(started))
		return err
	})
}

func (s Service) finishAttempt(ctx context.Context, basisID, configHash string, started time.Time, status string, r processResult, result Classification) error {
	return s.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO decision_provider_runs VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			basisID, configHash, providerPurpose, timestamp(time.Now()), time.Since(started).Milliseconds(), status, result.Reason,
			string(r.stdout), string(r.stderr), r.truncated)
		if err != nil {
			return err
		}
		issues, err := json.Marshal(result.Issues)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO decision_finished_classifications VALUES (?,?,?,?,?,?)`,
			result.BasisID, result.Kind, result.Disposition, result.Reason, issues, timestamp(time.Now()))
		return err
	})
}

func (s Service) Recover(ctx context.Context, actor access.Actor) error {
	if err := access.Check(ctx, s.DB, actor, "work", mailboxResource("decision-recovery"), false); err != nil {
		return err
	}
	sweepRunDirectories(2 * s.Runner.deadline())
	return s.publishFinished(ctx, "")
}

func (s Service) publishFinished(ctx context.Context, basisID string) error {
	return s.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO decision_classifications
			SELECT f.* FROM decision_finished_classifications f
			WHERE (? = '' OR f.basis_id = ?) AND NOT EXISTS
			(SELECT 1 FROM decision_classifications c WHERE c.basis_id = f.basis_id)`, basisID, basisID)
		return err
	})
}

func insertClassification(ctx context.Context, tx *sql.Tx, c Classification) error {
	issues, err := json.Marshal(c.Issues)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO decision_classifications VALUES (?, ?, ?, ?, ?, ?)`, c.BasisID, c.Kind, c.Disposition, c.Reason, issues, timestamp(time.Now()))
	return err
}

func classificationFor(basis Basis, kind, disposition, reason string) Classification {
	return Classification{BasisID: basis.ID, LogicalEmailID: basis.LogicalEmailID, MailboxID: basis.MailboxID, Kind: kind,
		Disposition: disposition, Reason: reason, Issues: []Issue{}}
}

func hashJSON(value any) string {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err) // Callers pass only internal string-based structs and slices.
	}
	return hashBytes(data)
}

func hashBytes(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }
func timestamp(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000000000Z") }
