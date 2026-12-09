// Package slaproto is a throwaway prototype of "SLA as a pure evaluator"
// (council/arch-time-coverage candidate 3). No I/O, no time.Now().
package slaproto

import (
	"sort"
	"time"
)

// ---- input vocabulary (this IS the interface; count the kinds) ----

type Kind int

const (
	Actionable     Kind = iota // evidenced actionable incoming mail linked to this case
	Reply                      // observed reply linked to this case (per-case role!)
	DeadlineChange             // human-approved follow-up deadline change
	Pause
	Resume
	Close
	Reopen
)

type Event struct {
	ID         string    // stable id (logical email id / operation id)
	Kind       Kind
	At         time.Time // event time (original sent/received time, or operation time)
	RecordedAt time.Time // knowledge time: when MailOps learned / a human decided
	Effective  bool      // Reply: effective reply for THIS case
	Progress   bool      // Reply: meaningful progress for THIS case
	Pending    bool      // Reply: role not yet decided (AI backlog / human review)
	NewDue     time.Time // DeadlineChange
	Supersedes string    // correction: replaces the event with this ID
}

type Calendar interface {
	Add(t time.Time, d time.Duration) time.Time
}

type Policy struct {
	Version string
	First   time.Duration
	Follow  time.Duration
	Cal     Calendar
}

// Coverage is DATA handed to the evaluator (not a callback), expressed on the
// event-time axis, as known at some knowledge time.
type Hole struct {
	From, To time.Time
	Reason   string
}
type Coverage struct {
	BoundaryStart    time.Time // before this = outside observation boundary
	SyncedThrough    time.Time // min over selected folders of last completed delta round start
	ProcessedThrough time.Time // all ingested mail with event time <= this has been triaged; zero = ignore
	Holes            []Hole    // sync gaps (410 rebaseline, failed reconcile, scope change...)
}

func (c Coverage) check(from, to time.Time) (bool, string) {
	if from.Before(c.BoundaryStart) {
		return false, "outside-boundary"
	}
	if to.After(c.SyncedThrough) {
		return false, "sync-behind"
	}
	if !c.ProcessedThrough.IsZero() && to.After(c.ProcessedThrough) {
		return false, "processing-backlog"
	}
	for _, h := range c.Holes {
		if h.From.Before(to) && from.Before(h.To) {
			return false, "gap:" + h.Reason
		}
	}
	return true, ""
}

// ---- output ----

type State string

const (
	Open      State = "open"
	Met       State = "met"
	Breached  State = "breached"  // due passed, nothing observed, evidence adequate
	MetLate   State = "met-late"  // breached, later satisfied (breach retained)
	Unknown   State = "unknown"   // due passed, cannot decide
	Cancelled State = "cancelled" // case closed before due
)

type Obligation struct {
	ID          string
	Type        string // "first" | "follow"
	Anchor      time.Time
	Due         time.Time
	OriginalDue time.Time
	State       State
	MetAt       time.Time
	Reason      string
	Policy      string
}

type Result struct {
	Obligations []Obligation
	Paused      bool      // reminder suppression hint only; never changes a clock
	NextWake    time.Time // earliest future instant at which the answer can change by itself
}

// Evaluate is the whole module interface.
func Evaluate(caseID string, hist []Event, p Policy, cov Coverage, asOf, knownAt time.Time) Result {
	ev := view(hist, knownAt)
	var res Result
	var anchor time.Time
	found := false
	for _, e := range ev {
		if e.Kind == Actionable && (!found || e.At.Before(anchor)) {
			anchor, found = e.At, true
		}
	}
	if !found {
		return res
	}

	// ---------- first response ----------
	fr := Obligation{ID: caseID + "/first", Type: "first", Anchor: anchor, Policy: p.Version}
	fr.Due = p.Cal.Add(anchor, p.First)
	fr.OriginalDue = fr.Due
	var firstEff *Event
	pendingBeforeDue := false
	for i := range ev {
		e := &ev[i]
		if e.Kind != Reply || e.At.Before(anchor) {
			continue
		}
		if e.Pending && !e.At.After(fr.Due) {
			pendingBeforeDue = true
		}
		if e.Effective && (firstEff == nil || e.At.Before(firstEff.At)) {
			firstEff = e
		}
	}
	closedAt, isClosed := closedBefore(ev, asOf)
	switch {
	case firstEff != nil && !firstEff.At.After(fr.Due):
		fr.State, fr.MetAt = Met, firstEff.At
	case !asOf.After(fr.Due):
		if isClosed {
			fr.State, fr.Reason = Cancelled, "closed-before-due"
		} else {
			fr.State = Open
		}
	default:
		// due has passed without an in-time effective reply: breach or unknown?
		upto := fr.Due
		ok, why := cov.check(anchor, upto)
		switch {
		case pendingBeforeDue:
			fr.State, fr.Reason = Unknown, "reply-role-pending"
		case !ok:
			fr.State, fr.Reason = Unknown, why
		case firstEff != nil:
			fr.State, fr.MetAt = MetLate, firstEff.At
		default:
			fr.State = Breached
		}
		_ = closedAt
	}
	res.Obligations = append(res.Obligations, fr)

	// ---------- follow-up chain ----------
	n := 0
	cur := &Obligation{ID: caseID + "/follow/0", Type: "follow", Anchor: anchor, Policy: p.Version}
	cur.Due = p.Cal.Add(anchor, p.Follow)
	cur.OriginalDue = cur.Due
	closed := false
	next := func(at time.Time, due time.Time) {
		res.Obligations = append(res.Obligations, *cur)
		n++
		cur = &Obligation{ID: caseID + "/follow/" + itoa(n), Type: "follow", Anchor: at, Due: due, OriginalDue: due, Policy: p.Version}
	}
	settle := func(o *Obligation, upTo time.Time) { // decide an unmet obligation whose due <= upTo
		if ok, why := cov.check(o.Anchor, o.Due); !ok {
			o.State, o.Reason = Unknown, why
		} else {
			o.State = Breached
		}
	}
	for _, e := range ev {
		if e.At.After(asOf) || e.At.Before(anchor) {
			continue
		}
		switch e.Kind {
		case Pause:
			res.Paused = true
		case Resume:
			res.Paused = false
		case Reply:
			if !e.Progress || closed {
				continue
			}
			if !e.At.After(cur.Due) {
				cur.State, cur.MetAt = Met, e.At
			} else {
				settle(cur, e.At)
				if cur.State == Breached {
					cur.State, cur.MetAt = MetLate, e.At
				}
			}
			next(e.At, p.Cal.Add(e.At, p.Follow))
		case DeadlineChange:
			if closed {
				continue
			}
			if e.At.After(cur.Due) { // too late to save this one: breach stays, new obligation
				settle(cur, e.At)
				next(e.At, e.NewDue)
				cur.Reason = "approved-change"
			} else {
				cur.Due = e.NewDue // OriginalDue retained
				cur.Reason = "approved-change"
			}
		case Close:
			if e.At.After(cur.Due) {
				settle(cur, e.At)
			} else {
				cur.State, cur.Reason = Cancelled, "closed"
			}
			closed = true
		case Reopen:
			if closed {
				closed = false
				next(e.At, p.Cal.Add(e.At, p.Follow)) // anchor = reopen op time (ASSUMPTION; spec silent)
				cur.Reason = "reopen"
			}
		}
	}
	if !closed {
		if asOf.After(cur.Due) {
			settle(cur, asOf)
		} else {
			cur.State = Open
		}
		res.Obligations = append(res.Obligations, *cur)
	} else {
		res.Obligations = append(res.Obligations, *cur)
	}
	for _, o := range res.Obligations {
		if o.State == Open && (res.NextWake.IsZero() || o.Due.Before(res.NextWake)) {
			res.NextWake = o.Due
		}
	}
	return res
}

// view = history as known at knownAt, corrections applied, duplicates collapsed, time-ordered.
func view(hist []Event, knownAt time.Time) []Event {
	byID := map[string]Event{}
	var order []string
	super := map[string]bool{}
	for _, e := range hist {
		if e.RecordedAt.After(knownAt) {
			continue
		}
		if e.Supersedes != "" {
			super[e.Supersedes] = true
		}
		if old, ok := byID[e.ID]; ok {
			if e.At.Before(old.At) { // re-import never moves event time later
				byID[e.ID] = e
			}
			continue
		}
		byID[e.ID] = e
		order = append(order, e.ID)
	}
	var out []Event
	for _, id := range order {
		if !super[id] {
			out = append(out, byID[id])
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	return out
}

func closedBefore(ev []Event, asOf time.Time) (time.Time, bool) {
	var at time.Time
	closed := false
	for _, e := range ev {
		if e.At.After(asOf) {
			break
		}
		if e.Kind == Close {
			closed, at = true, e.At
		}
		if e.Kind == Reopen {
			closed = false
		}
	}
	return at, closed
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	s := ""
	for n > 0 {
		s = string(rune('0'+n%10)) + s
		n /= 10
	}
	return s
}

// ---- calendars ----

type AlwaysOn struct{}

func (AlwaysOn) Add(t time.Time, d time.Duration) time.Time { return t.Add(d) }

type BusinessHours struct {
	Loc        *time.Location
	Start, End int // hours
	Holidays   map[string]bool
}

func (b BusinessHours) working(day time.Time) bool {
	wd := day.Weekday()
	return wd != time.Saturday && wd != time.Sunday && !b.Holidays[day.Format("2006-01-02")]
}

func (b BusinessHours) Add(t time.Time, d time.Duration) time.Time {
	t = t.In(b.Loc)
	for {
		day := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, b.Loc)
		open := day.Add(time.Duration(b.Start) * time.Hour)
		cls := day.Add(time.Duration(b.End) * time.Hour)
		if !b.working(day) || !t.Before(cls) {
			t = day.AddDate(0, 0, 1).Add(time.Duration(b.Start) * time.Hour)
			continue
		}
		if t.Before(open) {
			t = open
		}
		if left := cls.Sub(t); d <= left {
			return t.Add(d)
		} else {
			d -= left
			t = day.AddDate(0, 0, 1).Add(time.Duration(b.Start) * time.Hour)
		}
	}
}
