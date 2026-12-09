// Package cases owns Mail Case commands, the ledger, and current projections.
package cases

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/cyljacky02/fumeki/internal/store"
)

var (
	ErrInvalid     = errors.New("invalid case command")
	ErrNotFound    = errors.New("case resource not found")
	ErrConflict    = errors.New("case command conflicts with current state")
	ErrStale       = errors.New("case decision basis is stale")
	ErrAuthority   = errors.New("case command lacks authority")
	ErrIdempotency = errors.New("idempotency key was used for a different command")
	ErrUnavailable = errors.New("case dependency unavailable")
)

// Service commits all Mail Case changes through one writer transaction.
type Service struct {
	db   *store.DB
	deps Dependencies
}

func New(db *store.DB, deps Dependencies) *Service { return &Service{db: db, deps: deps} }

// Dependencies use the supplied transaction without opening another one.
// MailTx and ProposalTx return sql.ErrNoRows for unknown IDs.
type Dependencies struct {
	MailTx            func(context.Context, *sql.Tx, string) (Mail, error)
	ReplyCandidatesTx func(context.Context, *sql.Tx, string) ([]Mail, error)
	RegistryTx        func(context.Context, *sql.Tx) (Registry, error)
	ProposalTx        func(context.Context, *sql.Tx, string) (Proposal, error)
}

type Mail struct {
	ID               string    `json:"id"`
	Subject          string    `json:"subject"`
	Sender           string    `json:"sender"`
	OutlookURL       string    `json:"outlook_url"`
	EventTime        time.Time `json:"event_time"`
	EvidenceRevision string    `json:"evidence_revision"`
	OutsideScope     bool      `json:"-"`
}

type Registry struct {
	Revision            int64
	SystemIDs, OwnerIDs []string
}

// Proposal describes one validated, reviewable issue from one Decision Basis.
// CaseID and AspectVersions capture the actual target snapshot, when there is one.
type Proposal struct {
	ID, BasisID, MailID                                         string
	IssueIndex                                                  int
	EvidenceRevision                                            string
	RegistryRevision                                            int64
	Title, SystemID, PrimaryAssigneeID                          string
	EvidenceRefs                                                []string
	CaseID                                                      string
	AspectVersions                                              map[Aspect]int64
	PromptVersion, SchemaVersion, RulesetVersion, PolicyVersion string
	ActivationGeneration                                        int64
	BasisCommitSequence                                         int64
}

type Kind string

const (
	KindCreate       Kind = "create"
	KindUpdate       Kind = "update"
	KindLinkEmail    Kind = "link_email"
	KindConfirmReply Kind = "confirm_reply"
	KindRejectReply  Kind = "reject_reply"
	KindVerify       Kind = "verify"
)

type Source string

const (
	SourceHuman Source = "human"
	SourceAI    Source = "ai"
	SourceRule  Source = "rule"
)

type Aspect string

const (
	AspectTitle            Aspect = "title"
	AspectSystem           Aspect = "system_id"
	AspectPrimaryAssignee  Aspect = "primary_assignee_id"
	AspectCollaborators    Aspect = "collaborator_ids"
	AspectLifecycle        Aspect = "lifecycle"
	AspectLinks            Aspect = "links"
	AspectEvidenceRevision Aspect = "evidence_revision"
	AspectRegistryRevision Aspect = "registry_revision"
	AspectObservationScope Aspect = "observation_scope"
)

const (
	LifecyclePendingConfirmation    = "pending_confirmation"
	LifecyclePending                = "pending"
	LifecycleInProgress             = "in_progress"
	LifecycleResolvedPendingClosure = "resolved_pending_closure"
	LifecycleClosed                 = "closed"
	LinkRoleEvidence                = "evidence"
	LinkRoleReply                   = "reply"
	LinkStatePending                = "pending"
	LinkStateConfirmed              = "confirmed"
	LinkStateRejected               = "rejected"
)

type Difference struct {
	Aspect     Aspect  `json:"aspect"`
	Expected   int64   `json:"expected"`
	Actual     int64   `json:"actual"`
	ExpectedID *string `json:"expected_id,omitempty"`
	ActualID   *string `json:"actual_id,omitempty"`
}

type StaleError struct {
	Differences []Difference `json:"differences"`
}

func (e *StaleError) Error() string { return fmt.Sprintf("%s: %+v", ErrStale, e.Differences) }
func (*StaleError) Unwrap() error   { return ErrStale }

type Command struct {
	Kind              Kind             `json:"kind"`
	Source            Source           `json:"source"`
	IdempotencyKey    string           `json:"idempotency_key"`
	CaseID            string           `json:"case_id"`
	MailID            string           `json:"mail_id"`
	ProposalID        string           `json:"proposal_id"`
	Reason            string           `json:"reason"`
	EventTime         time.Time        `json:"event_time"`
	Fields            Fields           `json:"fields"`
	ExpectedVersions  map[Aspect]int64 `json:"expected_versions"`
	Correction        bool             `json:"correction"`
	Verify            bool             `json:"verify"`
	ReviewOperationID int64            `json:"review_operation_id"`
}

type Fields struct {
	Title             *string   `json:"title"`
	SystemID          *string   `json:"system_id"`
	PrimaryAssigneeID *string   `json:"primary_assignee_id"`
	CollaboratorIDs   *[]string `json:"collaborator_ids"`
	Lifecycle         *string   `json:"lifecycle"`
}

type Fact[T any] struct {
	Value     T      `json:"value"`
	Source    Source `json:"source"`
	Confirmed bool   `json:"confirmed"`
	Version   int64  `json:"version"`
}

type Case struct {
	ID                string         `json:"id"`
	Title             Fact[string]   `json:"title"`
	SystemID          Fact[string]   `json:"system_id"`
	PrimaryAssigneeID Fact[string]   `json:"primary_assignee_id"`
	CollaboratorIDs   Fact[[]string] `json:"collaborator_ids"`
	Lifecycle         Fact[string]   `json:"lifecycle"`
	LinkVersion       int64          `json:"link_version"`
	CreatedAt         time.Time      `json:"created_at"`
	UpdatedAt         time.Time      `json:"updated_at"`
	CommitSequence    int64          `json:"commit_sequence"`
}

type Link struct {
	OperationID    int64     `json:"operation_id,omitempty"`
	Mail           Mail      `json:"mail"`
	Role           string    `json:"role"`
	State          string    `json:"state"`
	Source         Source    `json:"source"`
	Confirmed      bool      `json:"confirmed"`
	EventTime      time.Time `json:"event_time"`
	RecordedAt     time.Time `json:"recorded_at"`
	CommitSequence int64     `json:"commit_sequence"`
}

type VersionRefs struct {
	RegistryRevision     int64  `json:"registry_revision"`
	PromptVersion        string `json:"prompt_version"`
	SchemaVersion        string `json:"schema_version"`
	RulesetVersion       string `json:"ruleset_version"`
	PolicyVersion        string `json:"policy_version"`
	ActivationGeneration int64  `json:"activation_generation"`
	BasisCommitSequence  int64  `json:"basis_commit_sequence"`
}

type EvidenceRef struct {
	MailID   string   `json:"mail_id"`
	Revision string   `json:"revision"`
	CitedIDs []string `json:"cited_ids,omitempty"`
}

type Snapshot struct {
	Case  *Case  `json:"case"`
	Links []Link `json:"links"`
}

type Operation struct {
	ID                int64         `json:"id"`
	CaseID            string        `json:"case_id"`
	ActorID           string        `json:"actor_id"`
	Source            Source        `json:"source"`
	Kind              Kind          `json:"kind"`
	Reason            string        `json:"reason"`
	BasisID           string        `json:"decision_basis_id,omitempty"`
	ProposalID        string        `json:"proposal_id,omitempty"`
	ReviewOperationID int64         `json:"review_operation_id,omitempty"`
	EvidenceRefs      []EvidenceRef `json:"evidence_refs"`
	Before            Snapshot      `json:"before"`
	After             Snapshot      `json:"after"`
	Versions          VersionRefs   `json:"versions"`
	EventTime         time.Time     `json:"event_time"`
	RecordedAt        time.Time     `json:"recorded_at"`
	CommitSequence    int64         `json:"commit_sequence"`
}

type Event struct {
	ID             int64           `json:"id"`
	OperationID    int64           `json:"operation_id"`
	CaseID         string          `json:"case_id"`
	Aspect         Aspect          `json:"aspect"`
	Before         json.RawMessage `json:"before"`
	After          json.RawMessage `json:"after"`
	Versions       VersionRefs     `json:"versions"`
	EventTime      time.Time       `json:"event_time"`
	RecordedAt     time.Time       `json:"recorded_at"`
	CommitSequence int64           `json:"commit_sequence"`
}

type Change struct {
	Aspect Aspect          `json:"aspect"`
	Before json.RawMessage `json:"before"`
	After  json.RawMessage `json:"after"`
}

type Correction struct {
	OperationID       int64    `json:"operation_id"`
	ReviewOperationID int64    `json:"review_operation_id,omitempty"`
	BasisID           string   `json:"decision_basis_id"`
	Changes           []Change `json:"changes"`
}

type Annotation struct {
	OperationID       int64         `json:"operation_id"`
	ReviewOperationID int64         `json:"review_operation_id"`
	BasisID           string        `json:"decision_basis_id"`
	EvidenceRefs      []EvidenceRef `json:"evidence_refs"`
	Answer            Snapshot      `json:"answer"`
}

type Detail struct {
	Case            Case         `json:"case"`
	Links           []Link       `json:"links"`
	ObservedReplies []Link       `json:"observed_replies"`
	LinkHistory     []Link       `json:"link_history"`
	Operations      []Operation  `json:"operations"`
	Events          []Event      `json:"events"`
	Corrections     []Correction `json:"corrections"`
	Annotations     []Annotation `json:"annotations"`
}

type Receipt struct {
	CaseID         string `json:"case_id"`
	OperationID    int64  `json:"operation_id"`
	CommitSequence int64  `json:"commit_sequence"`
	Replay         bool   `json:"replay"`
}
