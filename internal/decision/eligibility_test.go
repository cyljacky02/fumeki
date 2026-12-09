package decision

import "testing"

// ADR 0001: automation eligibility is a pure function. M1 has no automation
// qualification, so nothing is ever Auto: classified outcomes go to Review
// and anything unclassified is Deferred.
func TestEligibilityNeverAutomatesInM1(t *testing.T) {
	for kind, want := range map[string]string{"actionable": Review, "no_case": Review, "excluded": Review, "unclassified": Deferred, "": Deferred, "anything-else": Deferred} {
		if got := eligibility(kind); got != want {
			t.Errorf("eligibility(%q) = %q, want %q", kind, got, want)
		}
	}
}
