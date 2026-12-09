package vconfig

// Each test is one doc-stated requirement, written against the core AS PROPOSED
// (artifact supplies only Validate + Preview). A test that cannot be expressed without
// widening the generic interface is marked t.Skip("NEEDS KNOB: ...") so the count is visible.

import (
	"errors"
	"strings"
	"testing"
)

type art struct{}

func (art) Validate(p string) error {
	if strings.Contains(p, "bad") {
		return errors.New("invalid")
	}
	return nil
}
func (art) Preview(p string) string { return "preview:" + p }

func live(t *testing.T, s *Store, payload string) int {
	id := s.NewDraft("op", payload)
	if err := s.Validate(id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Preview(id); err != nil {
		t.Fatal(err)
	}
	if err := s.Approve(id, "policy-admin", "ok"); err != nil {
		t.Fatal(err)
	}
	if err := s.Activate(id, "policy-admin"); err != nil {
		t.Fatal(err)
	}
	return id
}

// ---- shared by SLA (16 Q53) and rules (14 lifecycle / Q35)
func TestShared_ImmutableVersionsApprovalAudit(t *testing.T) {
	s := New(art{})
	id := live(t, s, "p1")
	if s.Approve(id, "x", "again") == nil {
		t.Fatal("approved version must not be re-approvable/mutable")
	}
	if len(s.Audit) != 3 {
		t.Fatalf("audit %v", s.Audit)
	}
}
func TestShared_InvalidPayloadCannotAdvance(t *testing.T) {
	s := New(art{})
	if s.Validate(s.NewDraft("op", "bad")) == nil {
		t.Fatal("expected validation failure")
	}
}

// ---- Rule set: tickets/14 line 24 "原子切換與回滾", Q35
func TestRules_AtomicSwitchAndRollback(t *testing.T) {
	s := New(art{})
	a := live(t, s, "rs1")
	live(t, s, "rs2")
	if err := s.Rollback("policy-admin"); err != nil {
		t.Fatal(err)
	}
	if c, _ := s.Current(); c.ID != a {
		t.Fatal("rollback failed")
	}
}

// ---- SLA: 16 Q53 "既有案件預設保留所屬版本" — consumer pins by id; core only needs get-by-id
func TestSLA_ExistingCasePinsVersionByID(t *testing.T) {
	s := New(art{})
	a := live(t, s, "sla1")
	casePinned := a
	live(t, s, "sla2")
	if v, _ := s.ByID(casePinned); v.Payload != "sla1" {
		t.Fatal("pinned version changed")
	}
}

// ---- requirements NOT expressible with the proposed interface
func TestSLA_EffectiveAtFutureTime(t *testing.T) {
	t.Skip("NEEDS KNOB effective_at + time-based resolver: 16 Q53 '人工核准與生效時間' — Activate() is an instant pointer switch; 'which version applies to a case created at T' cannot be asked")
}
func TestSLA_RollbackDoesNotUndoPinnedCases(t *testing.T) {
	t.Skip("SEMANTIC MISMATCH: Rollback() flips the pointer but cases created under the bad version stay pinned (16 Q53); real undo is an authorized, audited per-case migration preserving original deadlines/breaches = a case event, not a config op. tickets/16 and /06 contain no rollback for SLA policy (grep)")
}
func TestSLA_PreviewNeedsCaseHistory(t *testing.T) {
	t.Skip("NEEDS WIDER HOOK: Preview(payload) has no access to cases; '預覽影響/模擬' (16 Q53) = SLA evaluator over case event history as-of now, scoped to operator")
}
func TestRules_ShadowRunsConcurrentlyWithActive(t *testing.T) {
	t.Skip("NEEDS KNOB second pointer/channel: 14 line 24 'replay/shadow' before 'approved'; A07 'approved isolated Shadow activation' while current rules stay active")
}
func TestRules_TwoLevelRuleVersionAndRulesetVersion(t *testing.T) {
	t.Skip("NEEDS KNOB composition: 14 line 24 '不可變 rule version、active ruleset version' — lifecycle states are per rule candidate, the switch is per rule set")
}
func TestRules_ImmediateDisableBypassesPreview(t *testing.T) {
	t.Skip("NEEDS KNOB fast path: Q35 '停用', 12 Q60 'affected automation freeze/fallback' — a disable must not wait for draft->validate->preview->approve")
}
func TestRules_ApprovalRequiresGateEvidenceAndTwoKinds(t *testing.T) {
	t.Skip("NEEDS THIRD HOOK CanApprove(evidence): 12 Q59 comparative gate on a versioned replay; spec §6 'isolated approved test execution is not operational release' = two distinct approvals")
}
func TestRules_PreviewIsAJobOverFrozenDataset(t *testing.T) {
	t.Skip("NEEDS ASYNC PREVIEW: three-way replay (12 Q59) is an Evaluation job with dataset version + holdout isolation, not a synchronous Preview(payload)")
}
func TestQualification_KeyedByOperationAndScope(t *testing.T) {
	t.Skip("NEEDS KNOB keyed pointers: 12 Q61 'one operation/system scope at a time'; payload is one enum, 'preview' is an Evaluation report, and regression reverts automatically-proposed (Q60)")
}
func TestRegistry_EditWithoutApprovalCeremony(t *testing.T) {
	t.Skip("NEEDS KNOB skip-states: 04 Q20 '由 UI 管理', R01 'import/manage' — no doc requires draft/preview/approve for registry edits; forcing it changes product behaviour")
}
func TestMailScope_EffectiveIsAnAsyncRebaseline(t *testing.T) {
	t.Skip("NEEDS KNOB async activation + no rollback: 05 Q70 '變更觀測範圍需新 baseline'; body already captured outside a narrowed window cannot be 'rolled back' by a pointer")
}
