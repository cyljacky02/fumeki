// Package app composes the MailOps verticals and durable background work.
package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cyljacky02/fumeki/internal/access"
	"github.com/cyljacky02/fumeki/internal/audit"
	"github.com/cyljacky02/fumeki/internal/cases"
	"github.com/cyljacky02/fumeki/internal/decision"
	"github.com/cyljacky02/fumeki/internal/evidence"
	"github.com/cyljacky02/fumeki/internal/jobs"
	"github.com/cyljacky02/fumeki/internal/mailsync"
	"github.com/cyljacky02/fumeki/internal/registry"
	"github.com/cyljacky02/fumeki/internal/store"
)

func Open(ctx context.Context, dir string) (*store.DB, error) {
	return store.Open(ctx, dir, audit.Schema, jobs.Schema, mailsync.Schema, evidence.Schema, registry.Schema, decision.Schema, cases.Schema, evidence.SubjectSchema, decision.CompletionSchema, evidence.HeaderSchema, mailsync.SyncSchema, evidence.M2Schema)
}

type App struct {
	DB           *store.DB
	GraphAuth    *mailsync.DeviceAuth
	GraphSecrets mailsync.SecretStore
	OutlookCOM   *mailsync.OutlookCOM
	Mail         *mailsync.Service
	Evidence     *evidence.Service
	Decision     *decision.Service
	Cases        *cases.Service
	Build        string
}

func New(db *store.DB, mailSource mailsync.MailSource, auth *mailsync.DeviceAuth, runner decision.RunnerConfig, build string) *App {
	app := &App{DB: db, GraphAuth: auth, Build: build}
	app.Mail = mailsync.New(db, mailSource, func(ctx context.Context, tx *sql.Tx, itemID, fingerprint, exclusion string, headers []mailsync.Header) error {
		if err := evidence.RecordObservationTx(ctx, tx, itemID, fingerprint, headers); err != nil {
			return err
		}
		if exclusion != "" {
			return jobs.Enqueue(ctx, tx, "exclude", itemID+":"+fingerprint+":"+exclusion, exclusionJob{ItemID: itemID, Reason: exclusion}, 20)
		}
		return jobs.Enqueue(ctx, tx, "evidence", itemID+":"+fingerprint, evidence.Input{ItemID: itemID, Fingerprint: fingerprint}, 50)
	})
	app.Evidence = evidence.New(db, app.Mail)
	app.Decision = &decision.Service{DB: db, Runner: runner, Evidence: app.loadDecisionEvidence}
	app.Cases = cases.New(db, cases.Dependencies{
		MailTx: app.caseMail, ReplyCandidatesTx: app.caseReplies,
		RegistryTx: caseRegistry, ProposalTx: caseProposal,
	})
	return app
}

func (a *App) loadDecisionEvidence(ctx context.Context, actor access.Actor, logicalID, itemID string) ([]decision.Evidence, error) {
	detail, err := a.Evidence.Detail(ctx, actor, itemID)
	if err != nil {
		return nil, err
	}
	if !detail.Item.Candidate || detail.LogicalEmailID != logicalID || detail.Revision == nil {
		return nil, nil
	}
	if detail.Revision.Subject == nil {
		return nil, &decision.EvidenceNotReady{Reason: "legacy evidence revision (schema 8) lacks its immutable subject; analysis is deferred"}
	}
	return []decision.Evidence{{RevisionID: detail.Revision.ID, Subject: *detail.Revision.Subject, Text: detail.Revision.BodyText}}, nil
}

func caseMailFrom(item mailsync.Item, revision string) cases.Mail {
	event := item.SentAt
	if event.IsZero() {
		event = item.ReceivedAt
	}
	return cases.Mail{ID: item.ID, Subject: item.Subject, Sender: item.Sender, OutlookURL: item.WebLink, EventTime: event, EvidenceRevision: revision, OutsideScope: !item.Candidate}
}

func (a *App) caseMail(ctx context.Context, tx *sql.Tx, id string) (cases.Mail, error) {
	item, revision, err := a.Evidence.MailFactsTx(ctx, tx, id)
	return caseMailFrom(item, revision), err
}

func (a *App) caseReplies(ctx context.Context, tx *sql.Tx, id string) ([]cases.Mail, error) {
	items, err := a.Evidence.ReplyCandidatesTx(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	result := make([]cases.Mail, 0, len(items))
	for _, match := range items {
		result = append(result, caseMailFrom(match.Item, match.EvidenceID))
	}
	return result, nil
}

func caseRegistry(ctx context.Context, tx *sql.Tx) (cases.Registry, error) {
	revision, err := registry.LatestTx(ctx, tx, access.Operator())
	if errors.Is(err, sql.ErrNoRows) {
		return cases.Registry{}, nil
	}
	if err != nil {
		return cases.Registry{}, err
	}
	result := cases.Registry{Revision: revision.ID}
	for _, sys := range revision.Systems {
		result.SystemIDs = append(result.SystemIDs, sys.ID)
		result.OwnerIDs = append(result.OwnerIDs, sys.PrimaryOwner.ID)
		for _, owner := range sys.AlternateOwners {
			result.OwnerIDs = append(result.OwnerIDs, owner.ID)
		}
	}
	return result, nil
}

func caseProposal(ctx context.Context, tx *sql.Tx, id string) (cases.Proposal, error) {
	basisID, rawSlot, ok := strings.Cut(id, "/")
	slot, err := strconv.Atoi(rawSlot)
	if !ok || err != nil || slot < 1 || strconv.Itoa(slot) != rawSlot {
		return cases.Proposal{}, sql.ErrNoRows
	}
	actor := access.Operator()
	basis, err := decision.GetBasisTx(ctx, tx, actor, basisID)
	if err != nil {
		return cases.Proposal{}, err
	}
	proposal, err := decision.GetProposalTx(ctx, tx, actor, basisID)
	if err != nil {
		return cases.Proposal{}, err
	}
	for _, issue := range proposal.Issues {
		if issue.Slot != slot {
			continue
		}
		if len(basis.EvidenceRevisions) != 1 {
			return cases.Proposal{}, errors.New("unsupported evidence basis")
		}
		return cases.Proposal{ID: id, BasisID: basis.ID, MailID: basis.MailboxID, IssueIndex: slot - 1,
			EvidenceRevision: basis.EvidenceRevisions[0], RegistryRevision: basis.RegistryRevision,
			Title: issue.Title, SystemID: issue.SystemID, PrimaryAssigneeID: issue.OwnerID, EvidenceRefs: issue.EvidenceIDs,
			PromptVersion: basis.PromptVersion, SchemaVersion: basis.SchemaVersion, RulesetVersion: basis.RuleSetVersion, PolicyVersion: basis.PolicyVersion,
			ActivationGeneration: basis.ActivationGeneration, BasisCommitSequence: basis.LedgerSeq}, nil
	}
	return cases.Proposal{}, sql.ErrNoRows
}

func (a *App) Workers(ctx context.Context) error {
	if err := a.Decision.Recover(ctx, access.System()); err != nil {
		return err
	}
	if err := jobs.Recover(ctx, a.DB); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	errs := make(chan error, 4)
	var group sync.WaitGroup
	group.Go(func() { errs <- jobs.Work(ctx, a.DB, "intake", a.runIntake) })
	group.Go(func() { errs <- jobs.Work(ctx, a.DB, "evidence", a.runEvidence) })
	group.Go(func() { errs <- jobs.Work(ctx, a.DB, "analysis", a.runAnalysis) })
	group.Go(func() { errs <- jobs.Work(ctx, a.DB, "exclude", a.runExclusion) })
	err := <-errs
	cancel()
	group.Wait()
	return err
}

func (a *App) QueueIntake(ctx context.Context, actor access.Actor) (mailsync.Round, error) {
	return a.Mail.StartIntake(ctx, actor, func(ctx context.Context, tx *sql.Tx, roundID string) error {
		return jobs.Enqueue(ctx, tx, "intake", roundID, roundID, 100)
	})
}

func (a *App) runIntake(ctx context.Context, job jobs.Job) error {
	var roundID string
	if err := json.Unmarshal(job.Payload, &roundID); err != nil {
		return errors.New("invalid stored intake job")
	}
	_, err := a.Mail.RunIntake(ctx, access.System(), roundID)
	return workerError(err, "intake failed")
}

func (a *App) runEvidence(ctx context.Context, job jobs.Job) error {
	var input evidence.Input
	if err := json.Unmarshal(job.Payload, &input); err != nil {
		return errors.New("invalid stored evidence job")
	}
	_, err := a.Evidence.Process(ctx, access.System(), input)
	if errors.Is(err, evidence.ErrStale) {
		return nil
	}
	return workerError(err, "evidence fetch failed")
}

type exclusionJob struct {
	ItemID string `json:"item_id"`
	Reason string `json:"reason"`
}

func (a *App) runExclusion(ctx context.Context, job jobs.Job) error {
	var input exclusionJob
	if err := json.Unmarshal(job.Payload, &input); err != nil {
		return errors.New("invalid stored exclusion job")
	}
	_, err := a.Decision.Exclude(ctx, access.System(), decision.Request{
		MailboxID: input.ItemID, LogicalEmailID: input.ItemID, IdempotencyKey: job.Key,
	}, input.Reason)
	return workerError(err, "exclusion record failed")
}

type analysisJob struct {
	ItemID           string `json:"item_id"`
	Fingerprint      string `json:"fingerprint"`
	RegistryRevision int64  `json:"registry_revision"`
}

func (a *App) QueueAnalysis(ctx context.Context, actor access.Actor, id string) error {
	if err := access.Check(ctx, a.DB, actor, "review", access.Resource{Scope: "mailbox", ID: id}, false); err != nil {
		return err
	}
	item, err := a.Mail.Item(ctx, actor, id)
	if err != nil {
		return err
	}
	if !item.Candidate {
		return ErrOutOfScope
	}
	registered, err := registry.Latest(ctx, a.DB, actor)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrRegistryRequired
	}
	if err != nil {
		return err
	}
	input := analysisJob{ItemID: id, Fingerprint: item.Fingerprint, RegistryRevision: registered.ID}
	key := fmt.Sprintf("%s:%s:%d", id, item.Fingerprint, registered.ID)
	var existing jobs.Job
	var inserted bool
	if err := a.DB.Write(ctx, func(tx *sql.Tx) error {
		existing, inserted, err = jobs.Submit(ctx, tx, "analysis", key, input, 10)
		return err
	}); err != nil || inserted {
		return err
	}
	// The operator asked again for the same mail revision and Registry.
	switch existing.State {
	case "needs_attention":
		return jobs.Requeue(ctx, a.DB, existing.ID) // A new retry generation is a new Decision Basis.
	case "succeeded":
		return ErrAlreadyAnalyzed
	default:
		return nil // Already queued, running or waiting to retry.
	}
}

var (
	ErrOutOfScope       = errors.New("mail is outside the current analysis scope")
	ErrRegistryRequired = errors.New("import a System Registry before requesting analysis")
	ErrEvidencePending  = errors.New("mail body is pending; check evidence jobs and retry")
	ErrAlreadyAnalyzed  = errors.New("this mail revision was already analyzed with the current System Registry; see the Review queue")
)

func (a *App) runAnalysis(ctx context.Context, job jobs.Job) error {
	var input analysisJob
	if err := json.Unmarshal(job.Payload, &input); err != nil {
		return errors.New("invalid stored analysis job")
	}
	actor := access.System()
	detail, err := a.Evidence.Detail(ctx, actor, input.ItemID)
	if err != nil {
		return workerError(err, "analysis evidence unavailable")
	}
	if !detail.Item.Candidate || detail.Item.Fingerprint != input.Fingerprint {
		return errors.New("mail or scope changed; request a new analysis")
	}
	if detail.Revision == nil {
		return jobs.Retry(ErrEvidencePending, 5*time.Second)
	}
	revision, err := registry.Latest(ctx, a.DB, actor)
	if err != nil || revision.ID != input.RegistryRevision {
		return errors.New("System Registry changed; request a new analysis")
	}
	var outcome decision.Classification
	err = a.Mail.WithCandidate(ctx, actor, input.ItemID, input.Fingerprint, func(_ mailsync.Item) error {
		var runErr error
		outcome, runErr = a.Decision.Analyze(ctx, actor, decision.Request{
			LogicalEmailID: detail.LogicalEmailID, MailboxID: input.ItemID,
			IdempotencyKey: fmt.Sprintf("%s:%d", job.Key, job.RetryGeneration),
			Admit: func(ctx context.Context) error {
				_, err := a.Mail.CheckCandidate(ctx, actor, input.ItemID, input.Fingerprint)
				return err
			},
		})
		return runErr
	})
	if err != nil {
		return workerError(err, "analysis failed; check Doctor and the Review queue")
	}
	if outcome.Disposition == decision.Deferred && outcome.Kind == "unclassified" {
		return errors.New(outcome.Reason)
	}
	return nil
}

func workerError(err error, fallback string) error {
	if err == nil {
		return nil
	}
	var failure *mailsync.Failure
	if errors.As(err, &failure) {
		if failure.Retryable() {
			return jobs.Retry(failure, failure.RetryAfter)
		}
		return failure
	}
	if errors.Is(err, mailsync.ErrNoScope) || errors.Is(err, mailsync.ErrInvalidScope) || errors.Is(err, mailsync.ErrMailboxChanged) || errors.Is(err, mailsync.ErrOutOfScope) || errors.Is(err, mailsync.ErrStaleItem) {
		return err
	}
	return errors.New(fallback)
}

type Manifest struct {
	Build    string `json:"build"`
	Schema   int    `json:"schema"`
	Prompt   string `json:"prompt"`
	Registry int64  `json:"registry"`
	Ruleset  string `json:"ruleset"`
	Policy   string `json:"policy"`
}

type GraphStatus struct {
	Status          string   `json:"status"`
	Source          string   `json:"source,omitempty"`
	Reason          string   `json:"reason,omitempty"`
	CredentialStore string   `json:"credential_store,omitempty"`
	SignedIn        bool     `json:"signed_in"`
	Scopes          []string `json:"scopes"`
}

type Diagnosis struct {
	OS           string               `json:"os"`
	Architecture string               `json:"architecture"`
	Database     string               `json:"database"`
	Versions     Manifest             `json:"versions"`
	Graph        GraphStatus          `json:"graph"`
	Codex        decision.ProbeResult `json:"codex"`
	Operator     access.Actor         `json:"operator"`
}

func (a *App) Doctor(ctx context.Context, actor access.Actor) (Diagnosis, error) {
	if err := access.Check(ctx, a.DB, actor, "read", access.Resource{Scope: "local", ID: "doctor"}, false); err != nil {
		return Diagnosis{}, err
	}
	result := Diagnosis{OS: runtime.GOOS, Architecture: runtime.GOARCH, Database: a.DB.Path(), Operator: actor,
		Versions: Manifest{Build: a.Build, Schema: a.DB.Version, Prompt: decision.PromptVersion, Ruleset: "none", Policy: decision.PolicyVersion},
		Graph:    GraphStatus{Status: "BLOCKED", Source: "graph", Reason: "configure a tenant-authorized public client using mailops setup (or -source outlook-com on Windows Classic Outlook)", Scopes: []string{}},
	}
	rev, err := registry.Latest(ctx, a.DB, actor)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Diagnosis{}, err
	}
	result.Versions.Registry = rev.ID
	if a.OutlookCOM != nil {
		result.Graph.Source = "outlook-com"
		result.Graph.CredentialStore = "outlook-classic-session"
		st, err := a.OutlookCOM.Status(ctx)
		if err == nil && st.Ready {
			err = a.Mail.CheckMailbox(ctx, actor)
		}
		if err != nil {
			result.Graph.Reason = workerError(err, "Classic Outlook COM unavailable").Error()
		} else {
			result.Graph = GraphStatus{
				Status:          "READY",
				Source:          "outlook-com",
				CredentialStore: "outlook-classic-session",
				SignedIn:        true,
				Scopes:          []string{"outlook-com:read-only"},
			}
		}
	} else {
		if a.GraphSecrets != nil {
			result.Graph.CredentialStore = a.GraphSecrets.Backend()
		}
		if a.GraphAuth != nil {
			status, err := a.GraphAuth.Status(ctx)
			if err == nil && status.SignedIn {
				err = a.Mail.CheckMailbox(ctx, actor)
			}
			if err != nil {
				result.Graph.Reason = workerError(err, "Graph authentication unavailable").Error()
			} else {
				result.Graph = GraphStatus{Status: "SIGNED_IN", Source: "graph", CredentialStore: result.Graph.CredentialStore, SignedIn: status.SignedIn, Scopes: status.Scopes}
			}
		} else if a.GraphSecrets != nil {
			if err := a.GraphSecrets.Check(ctx); err != nil {
				result.Graph.Reason = workerError(err, "Graph credential store unavailable").Error()
			}
		}
	}
	result.Codex, err = a.Decision.Probe(ctx, actor)
	return result, err
}
