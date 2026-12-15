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
	return store.Open(ctx, dir, audit.Schema, jobs.Schema, mailsync.Schema, evidence.Schema, registry.Schema, decision.Schema, cases.Schema, evidence.SubjectSchema, decision.CompletionSchema, evidence.HeaderSchema, mailsync.SyncSchema, evidence.M2Schema, mailsync.BoundarySchema)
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
	now          func() time.Time
	// SchedulerInterval is how often the background scheduler wakes up.
	SchedulerInterval time.Duration
}

// SetClock replaces wall time across MailSync, the job queues and the
// scheduler (the TARGETED clock seam).
func (a *App) SetClock(now func() time.Time) {
	a.now = now
	a.Mail.SetClock(now)
}

func (a *App) enqueueRound(ctx context.Context, tx *sql.Tx, kind, roundID string) error {
	priority := 100
	if kind == mailsync.RoundBackfill {
		priority = 60
	}
	return jobs.Enqueue(ctx, tx, mailsync.JobKind(kind), roundID, roundID, priority)
}

func New(db *store.DB, mailSource mailsync.MailSource, auth *mailsync.DeviceAuth, runner decision.RunnerConfig, build string) *App {
	app := &App{DB: db, GraphAuth: auth, Build: build, now: time.Now, SchedulerInterval: 15 * time.Second}
	app.Mail = mailsync.New(db, mailSource, func(ctx context.Context, tx *sql.Tx, itemID, fingerprint, exclusion string, headers []mailsync.Header) error {
		if err := evidence.RecordObservationTx(ctx, tx, itemID, fingerprint, headers); err != nil {
			return err
		}
		if exclusion != "" {
			return jobs.Enqueue(ctx, tx, "exclude", itemID+":"+fingerprint+":"+exclusion, exclusionJob{ItemID: itemID, Reason: exclusion}, 20)
		}
		return jobs.Enqueue(ctx, tx, "evidence", itemID+":"+fingerprint, evidence.Input{ItemID: itemID, Fingerprint: fingerprint}, 50)
	})
	app.Mail.SetRoundQueue(app.enqueueRound)
	if com, ok := mailSource.(*mailsync.OutlookCOM); ok {
		// Private scratch for large COM attachment reads, swept and hardened via store (ADR 0012).
		// Any initialization error is retained on com so large reads fail closed and Doctor reports it.
		com.InitScratch(db)
	}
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
	if err != nil {
		return caseMailFrom(item, revision), err
	}
	mail := caseMailFrom(item, revision)
	if !item.Candidate {
		// Story 25: a link never orphans when its Mailbox Item is no longer
		// observed but a copy of the same Logical Email is (a COM move the
		// source could not prove as a move): resolve through that copy.
		copyItem, ok, err := a.Evidence.ActiveCopyTx(ctx, tx, id)
		if err != nil {
			return mail, err
		}
		if ok {
			mail.OutsideScope = false
			if copyItem.WebLink != "" {
				mail.OutlookURL = copyItem.WebLink
			}
		}
	}
	return mail, nil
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
	errs := make(chan error, 8)
	var group sync.WaitGroup
	clock := jobs.WithClock(a.now)
	rounds := jobs.WithTimeout(2 * time.Hour)
	// Independent durable queues: Codex analysis slowness or failure never
	// blocks mail sync, backfill, reconciliation or evidence fetch.
	group.Go(func() { errs <- jobs.Work(ctx, a.DB, "intake", a.runRound, clock, rounds) })
	group.Go(func() { errs <- jobs.Work(ctx, a.DB, "backfill", a.runRound, clock, rounds) })
	group.Go(func() { errs <- jobs.Work(ctx, a.DB, "reconcile", a.runRound, clock, rounds) })
	group.Go(func() { errs <- jobs.Work(ctx, a.DB, "evidence", a.runEvidence, clock) })
	group.Go(func() { errs <- jobs.Work(ctx, a.DB, "analysis", a.runAnalysis, clock) })
	group.Go(func() { errs <- jobs.Work(ctx, a.DB, "exclude", a.runExclusion, clock) })
	group.Go(func() { errs <- a.schedule(ctx) })
	err := <-errs
	cancel()
	group.Wait()
	return err
}

// schedule is the single-process background scheduler: poll ticks at the
// configured interval and daily reconciliation, driven by the app clock.
func (a *App) schedule(ctx context.Context) error {
	if a.SchedulerInterval <= 0 {
		<-ctx.Done() // disabled; ticks are driven explicitly
		return ctx.Err()
	}
	ticker := time.NewTicker(a.SchedulerInterval)
	defer ticker.Stop()
	for {
		// A transient scheduler error (for example a busy database) is
		// retried on the next tick rather than stopping all workers.
		_, _ = a.SchedulerTick(ctx)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

// SchedulerTick runs one scheduler wake-up.
func (a *App) SchedulerTick(ctx context.Context) (mailsync.TickResult, error) {
	if err := a.settleAbandonedRounds(ctx); err != nil {
		return mailsync.TickResult{}, err
	}
	return a.Mail.Tick(ctx, a.enqueueRound)
}

// settleAbandonedRounds blocks active rounds whose durable job will never
// run again (needs_attention, or missing), so automatic polling is never
// stuck behind a dead round. An operator requeue of the job is unnecessary:
// the scheduler or a manual sync starts a fresh round.
func (a *App) settleAbandonedRounds(ctx context.Context) error {
	active, err := a.Mail.ActiveRounds(ctx)
	if err != nil {
		return err
	}
	for _, r := range active {
		state, reason, err := jobs.StateOf(ctx, a.DB, mailsync.JobKind(r.Kind), r.ID)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			if r.Trigger == "manual" && r.QueuedAt.After(a.now().Add(-time.Minute)) {
				continue // a synchronous caller may still be running it
			}
			reason = "worker_job_missing"
		case err != nil:
			return err
		case state == "needs_attention":
			reason = "worker_gave_up"
		default:
			continue
		}
		if err := a.Mail.AbandonRound(ctx, r.ID, reason); err != nil {
			return err
		}
	}
	return nil
}

// RetryJob is the operator requeue (story 43). For a mail round it reopens
// the blocked round in the same transaction, so the worker resumes real work
// instead of completing a no-op; rounds that may not be reopened (scope
// changed, newer sync active) are refused.
func (a *App) RetryJob(ctx context.Context, actor access.Actor, id int64) error {
	if err := access.Check(ctx, a.DB, actor, "manage", access.Resource{Scope: "local", ID: "jobs"}, false); err != nil {
		return err
	}
	var kind string
	err := a.DB.Write(ctx, func(tx *sql.Tx) error {
		job, err := jobs.GetTx(ctx, tx, id)
		if err != nil {
			return err
		}
		kind = job.Kind
		if mailsync.IsRoundJob(job.Kind) {
			if err := a.Mail.ReopenRoundTx(ctx, tx, job.Key); err != nil {
				return err
			}
		}
		return jobs.RequeueTx(ctx, tx, id)
	})
	if err != nil {
		return err
	}
	return audit.Append(context.WithoutCancel(ctx), a.DB, audit.Record{Actor: actor.ID, Action: "manage", Scope: "local", Resource: fmt.Sprintf("job/%s/%d", kind, id), Outcome: "retried"})
}

// QueueIntake queues a manual poll round (deduplicated against an active one).
func (a *App) QueueIntake(ctx context.Context, actor access.Actor) (mailsync.Round, error) {
	if err := a.settleAbandonedRounds(ctx); err != nil {
		return mailsync.Round{}, err
	}
	return a.Mail.StartRound(ctx, actor, mailsync.RoundRequest{Kind: mailsync.RoundPoll}, a.enqueueRound)
}

// QueueRound queues a manual Backfill or Mail Reconciliation for a date range.
func (a *App) QueueRound(ctx context.Context, actor access.Actor, kind string, start, end time.Time) (mailsync.Round, error) {
	if kind != mailsync.RoundBackfill && kind != mailsync.RoundReconcile {
		return mailsync.Round{}, mailsync.ErrInvalidRange
	}
	if err := a.settleAbandonedRounds(ctx); err != nil {
		return mailsync.Round{}, err
	}
	round, err := a.Mail.StartRound(ctx, actor, mailsync.RoundRequest{Kind: kind, Start: start, End: end}, a.enqueueRound)
	if err == nil {
		err = audit.Append(context.WithoutCancel(ctx), a.DB, audit.Record{Actor: actor.ID, Action: "manage", Scope: "mailbox", Resource: "mail-" + kind + "/" + round.ID, Outcome: "queued"})
	}
	return round, err
}

func (a *App) runRound(ctx context.Context, job jobs.Job) error {
	var roundID string
	if err := json.Unmarshal(job.Payload, &roundID); err != nil {
		return errors.New("invalid stored mail round job")
	}
	_, err := a.Mail.RunIntake(ctx, access.System(), roundID)
	return workerError(err, job.Kind+" failed")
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
	if errors.Is(err, mailsync.ErrIntakeBusy) {
		return jobs.Retry(err, 5*time.Second)
	}
	var backoff *mailsync.FolderBackoffError
	if errors.As(err, &backoff) {
		return jobs.Defer(backoff, backoff.RetryAfter)
	}
	var blocked *mailsync.RoundBlockedError
	if errors.As(err, &blocked) {
		return blocked // non-retryable; the reason is a non-secret failure kind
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
	Sync         DoctorSync           `json:"sync"`
}

// DoctorSync is the CLI view of the sync schedule, per-folder checkpoint
// health, open Sync Gaps and worker backlog (story 47).
type DoctorSync struct {
	SourceMode string                  `json:"source_mode"`
	Schedule   mailsync.Settings       `json:"schedule"`
	Folders    []mailsync.FolderHealth `json:"folders"`
	OpenGaps   int                     `json:"open_gaps"`
	Paused     string                  `json:"paused,omitempty"`
	Incomplete bool                    `json:"data_may_be_incomplete"`
	Warnings   []string                `json:"warnings"`
	Backlog    []jobs.KindBacklog      `json:"backlog"`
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
	health, err := a.Health(ctx, actor)
	if err != nil {
		return Diagnosis{}, err
	}
	result.Sync = DoctorSync{SourceMode: health.Boundary.SourceMode, Schedule: health.Boundary.Settings, Folders: health.Sync.Folders,
		OpenGaps: len(health.Sync.OpenGaps), Paused: health.Sync.Paused, Incomplete: health.Sync.Incomplete, Warnings: health.Sync.Warnings, Backlog: health.Backlog.Kinds}
	if a.OutlookCOM != nil && a.OutlookCOM.ScratchError() != nil {
		result.Sync.Warnings = append(result.Sync.Warnings, "attachment scratch directory unavailable: large Classic Outlook attachment downloads will fail closed")
	}
	result.Codex, err = a.Decision.Probe(ctx, actor)
	return result, err
}
