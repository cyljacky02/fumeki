package cases

import (
	"errors"
	"fmt"
	"testing"
)

func TestAdmissibility(t *testing.T) {
	tests := []struct {
		name      string
		source    Source
		confirmed bool
		expected  int64
		current   Case
		want      error
	}{
		{"human confirms fresh pending title", SourceHuman, false, 7, Case{Title: Fact[string]{Version: 7}}, nil},
		{"human can edit confirmed title", SourceHuman, true, 7, Case{Title: Fact[string]{Version: 7}}, nil},
		{"human review cannot apply stale unconfirmed title", SourceHuman, false, 7, Case{Title: Fact[string]{Version: 8}}, ErrStale},
		{"human review cannot apply stale confirmed title", SourceHuman, true, 7, Case{Title: Fact[string]{Version: 8}}, ErrStale},
		{"AI cannot overwrite confirmed title", SourceAI, true, 7, Case{Title: Fact[string]{Version: 7}}, ErrAuthority},
		{"rule cannot overwrite confirmed title", SourceRule, true, 7, Case{Title: Fact[string]{Version: 7}}, ErrAuthority},
		{"fresh unconfirmed title has no human authority lock against AI", SourceAI, false, 7, Case{Title: Fact[string]{Version: 7}}, nil},
		{"fresh unconfirmed title has no human authority lock against rules", SourceRule, false, 7, Case{Title: Fact[string]{Version: 7}}, nil},
		{"AI stale even when title unconfirmed", SourceAI, false, 7, Case{Title: Fact[string]{Version: 8}}, ErrStale},
		{"AI stale even when title confirmed", SourceAI, true, 7, Case{Title: Fact[string]{Version: 8}}, ErrStale},
		{"rule stale even when title unconfirmed", SourceRule, false, 7, Case{Title: Fact[string]{Version: 8}}, ErrStale},
		{"rule stale even when title confirmed", SourceRule, true, 7, Case{Title: Fact[string]{Version: 8}}, ErrStale},
		{"unrelated assignee change leaves title fresh", SourceHuman, true, 7, Case{Title: Fact[string]{Version: 7}, PrimaryAssigneeID: Fact[string]{Version: 8}, CommitSequence: 8}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.current.Title.Source = SourceHuman
			tt.current.Title.Confirmed = tt.confirmed
			got := admissible(tt.source, []Aspect{AspectTitle}, map[Aspect]int64{AspectTitle: tt.expected, AspectPrimaryAssignee: 6}, &tt.current)
			if !errors.Is(got, tt.want) {
				t.Fatalf("admissible = %v, want %v", got, tt.want)
			}
			if tt.want == ErrStale {
				var stale *StaleError
				if !errors.As(got, &stale) || len(stale.Differences) != 1 || stale.Differences[0] != (Difference{Aspect: AspectTitle, Expected: 7, Actual: 8}) {
					t.Fatalf("staleness should describe the edited title: %v", got)
				}
			}
		})
	}
}

// TARGETED (SB-09): the commit decision table across every case aspect.
// Source x confirmed x fresh/stale x aspect; a stale expectation on another
// aspect never flags the aspect being changed.
func TestAdmissibilityEveryAspect(t *testing.T) {
	aspects := []Aspect{AspectTitle, AspectSystem, AspectPrimaryAssignee, AspectCollaborators, AspectLifecycle, AspectLinks}
	// caseAt sets every aspect to version v; confirmed facts may come from any source.
	caseAt := func(v int64, confirmed bool, origin Source) Case {
		c := Case{
			Title:             Fact[string]{Version: v, Confirmed: confirmed, Source: origin},
			SystemID:          Fact[string]{Version: v, Confirmed: confirmed, Source: origin},
			PrimaryAssigneeID: Fact[string]{Version: v, Confirmed: confirmed, Source: origin},
			CollaboratorIDs:   Fact[[]string]{Version: v, Confirmed: confirmed, Source: origin},
			Lifecycle:         Fact[string]{Version: v, Confirmed: confirmed, Source: origin},
		}
		if confirmed {
			c.LinkVersion = v // a link exists only once a human committed it
		}
		return c
	}
	for _, aspect := range aspects {
		for _, source := range []Source{SourceHuman, SourceAI, SourceRule} {
			for _, confirmed := range []bool{false, true} {
				for _, origin := range []Source{SourceHuman, SourceAI, SourceRule} {
					if aspect == AspectLinks && !confirmed && origin != SourceHuman {
						continue // links carry no separate origin
					}
					current := caseAt(7, confirmed, origin)
					fresh, _ := aspectMetadata(&current, aspect)
					name := fmt.Sprintf("%s/%s over %s-origin confirmed=%v", aspect, source, origin, confirmed)
					var want error
					if source != SourceHuman && confirmed {
						want = ErrAuthority
					}
					if got := admissible(source, []Aspect{aspect}, map[Aspect]int64{aspect: fresh}, &current); !errors.Is(got, want) || (want == nil && got != nil) {
						t.Errorf("%s fresh = %v, want %v", name, got, want)
					}
					stale := admissible(source, []Aspect{aspect}, map[Aspect]int64{aspect: fresh + 1}, &current)
					var se *StaleError
					if !errors.As(stale, &se) || len(se.Differences) != 1 || se.Differences[0] != (Difference{Aspect: aspect, Expected: fresh + 1, Actual: fresh}) {
						t.Errorf("%s stale = %v, want one %s difference", name, stale, aspect)
					}
					for _, other := range aspects {
						if other == aspect {
							continue
						}
						otherVersion, _ := aspectMetadata(&current, other)
						expected := map[Aspect]int64{aspect: fresh, other: otherVersion + 3}
						if got := admissible(source, []Aspect{aspect}, expected, &current); !errors.Is(got, want) || (want == nil && got != nil) {
							t.Errorf("%s with stale %s = %v, want %v", name, other, got, want)
						}
						expected[aspect] = fresh + 1
						if !errors.As(admissible(source, []Aspect{aspect}, expected, &current), &se) || len(se.Differences) != 1 || se.Differences[0].Aspect != aspect {
							t.Errorf("%s with stale %s flags %+v, want only %s", name, other, se, aspect)
						}
					}
				}
			}
		}
	}
	// A new case (no current state) admits any source; M1's human-only rule is
	// enforced separately in the commit path.
	for _, aspect := range aspects {
		if err := admissible(SourceAI, []Aspect{aspect}, nil, nil); err != nil {
			t.Errorf("AI on a new case %s = %v", aspect, err)
		}
	}
}
