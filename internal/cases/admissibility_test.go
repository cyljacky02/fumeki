package cases

import (
	"errors"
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
