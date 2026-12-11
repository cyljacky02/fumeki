package cases

import "fmt"

// admissible checks only facts the command proposes to change. Existing human
// decisions retain authority independently of when a new basis was captured.
func admissible(source Source, aspects []Aspect, expected map[Aspect]int64, current *Case) error {
	stale := &StaleError{}
	for _, aspect := range aspects {
		want, checked := expected[aspect]
		actual, _ := aspectMetadata(current, aspect)
		if checked && want != actual {
			stale.Differences = append(stale.Differences, Difference{Aspect: aspect, Expected: want, Actual: actual})
		}
	}
	if len(stale.Differences) > 0 {
		return stale
	}
	if source == SourceHuman {
		return nil
	}
	for _, aspect := range aspects {
		_, confirmedHuman := aspectMetadata(current, aspect)
		if confirmedHuman {
			return fmt.Errorf("%w: %s is human-confirmed", ErrAuthority, aspect)
		}
	}
	return nil
}

// A confirmed fact carries human authority whatever its origin: a human
// accepting an AI or rule value confirms it (GLOSSARY 暫定判斷).
func factMetadata[T any](fact Fact[T]) (int64, bool) {
	return fact.Version, fact.Confirmed
}

func aspectMetadata(c *Case, aspect Aspect) (int64, bool) {
	if c == nil {
		return 0, false
	}
	switch aspect {
	case AspectTitle:
		return factMetadata(c.Title)
	case AspectSystem:
		return factMetadata(c.SystemID)
	case AspectPrimaryAssignee:
		return factMetadata(c.PrimaryAssigneeID)
	case AspectCollaborators:
		return factMetadata(c.CollaboratorIDs)
	case AspectLifecycle:
		return factMetadata(c.Lifecycle)
	case AspectLinks:
		return c.LinkVersion, c.LinkVersion > 0
	default:
		return 0, false
	}
}
