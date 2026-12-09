package coverage

import (
	"fmt"
	"sort"
	"testing"
	"time"
)

type calendar func(time.Time, time.Duration) time.Time

type policy struct {
	id            string
	first, follow time.Duration
	add           calendar
}

type event struct {
	id, kind            string
	at, known, deadline time.Time
}

type result struct {
	firstDue, followDue, firstMet, start time.Time
	first                                string
	followBreach                         bool
	oldFollow                            []time.Time
	policy                               string
	closed                               bool
}

// Deliberately small spike. The input already belongs to one issue and stable
// IDs identify a normalized, per-issue fact or its correction. Production needs
// obligation-specific evidence and immutable revision ordering on equal times.
func evaluate(events []event, p policy, asOf, cutoff time.Time, adequate bool) result {
	latest := map[string]event{}
	for _, e := range events {
		prior, exists := latest[e.id]
		if !e.known.After(cutoff) && (!exists || e.known.After(prior.known)) {
			latest[e.id] = e
		}
	}
	var timeline []event
	for _, e := range latest {
		if !e.at.After(asOf) {
			timeline = append(timeline, e)
		}
	}
	sort.Slice(timeline, func(i, j int) bool {
		if timeline[i].at.Equal(timeline[j].at) {
			return timeline[i].id < timeline[j].id
		}
		return timeline[i].at.Before(timeline[j].at)
	})
	r := result{policy: p.id, first: "unknown"}
	move := func(due time.Time) {
		if !r.followDue.IsZero() {
			r.oldFollow = append(r.oldFollow, r.followDue)
		}
		r.followDue = due
	}
	for _, e := range timeline {
		if r.start.IsZero() && e.kind != "incoming" {
			continue
		}
		if !r.closed && !r.followDue.IsZero() && r.followDue.Before(e.at) && adequate {
			r.followBreach = true
		}
		switch e.kind {
		case "incoming":
			if r.start.IsZero() {
				r.start = e.at
				r.firstDue = p.add(r.start, p.first)
				move(p.add(r.start, p.follow))
			}
		case "effective":
			if r.firstMet.IsZero() {
				r.firstMet = e.at
			}
		case "progress":
			move(p.add(e.at, p.follow))
		case "extension":
			move(e.deadline)
		case "close":
			r.closed = true
		case "reopen":
			r.closed = false
			move(p.add(e.at, p.follow))
		}
	}
	if !r.closed && !r.followDue.IsZero() && r.followDue.Before(asOf) && adequate {
		r.followBreach = true
	}
	if !r.firstDue.IsZero() {
		switch {
		case !r.firstMet.IsZero() && !r.firstMet.After(r.firstDue):
			r.first = "satisfied"
		case !asOf.After(r.firstDue):
			r.first = "pending"
		case adequate:
			r.first = "breached"
		}
	}
	return r
}

func instant(h int) time.Time                      { return time.Date(2026, 12, 7, h, 0, 0, 0, time.UTC) }
func add24(t time.Time, d time.Duration) time.Time { return t.Add(d) }

func workday(holiday time.Time) calendar {
	return func(at time.Time, remaining time.Duration) time.Time {
		for {
			y, m, d := at.Date()
			start := time.Date(y, m, d, 9, 0, 0, 0, at.Location())
			end := time.Date(y, m, d, 17, 0, 0, 0, at.Location())
			if day := at.Weekday(); day != time.Saturday && day != time.Sunday && !start.Equal(holiday) && at.Before(end) {
				if at.Before(start) {
					at = start
				}
				if available := end.Sub(at); remaining <= available {
					return at.Add(remaining)
				} else {
					remaining -= available
				}
			}
			at = start.AddDate(0, 0, 1)
		}
	}
}

func TestSection6(t *testing.T) {
	p := policy{"trial-1", 4 * time.Hour, 8 * time.Hour, add24}
	arrival := event{id: "arrival", kind: "incoming", at: instant(9), known: instant(9)}
	ack := event{id: "ack", kind: "ack", at: instant(10), known: instant(10)}
	request := event{id: "reply-47", kind: "effective", at: instant(11), known: instant(11)}
	progress := event{id: "progress", kind: "progress", at: instant(15), known: instant(15)}
	pause := event{id: "pause", kind: "pause", at: instant(18), known: instant(18)}
	resume := event{id: "resume", kind: "resume", at: instant(19), known: instant(19)}
	extension := event{id: "extension", kind: "extension", at: instant(20), known: instant(20), deadline: instant(25)}
	closeEvent := event{id: "close", kind: "close", at: instant(19), known: instant(19)}
	reopen := event{id: "reopen", kind: "reopen", at: instant(30), known: instant(30)}
	imported := arrival
	imported.known = instant(48)
	for _, row := range []struct {
		name                           string
		events                         []event
		asOf                           int
		first                          string
		follow                         int
		adequate, followBreach, closed bool
		old                            int
	}{
		{"initial", []event{arrival}, 9, "pending", 17, true, false, false, 0},
		{"ack", []event{arrival, ack}, 10, "pending", 17, true, false, false, 0},
		{"effective-request-case-A", []event{arrival, ack, request}, 11, "satisfied", 17, true, false, false, 0},
		{"progress", []event{arrival, request, progress}, 15, "satisfied", 23, true, false, false, 1},
		{"approved-extension", []event{arrival, request, progress, extension}, 20, "satisfied", 25, true, false, false, 2},
		{"pause-resume-after-breach", []event{arrival, pause, resume}, 19, "breached", 17, true, true, false, 0},
		{"same-email-no-supported-reply-for-case-B", []event{arrival, ack}, 16, "breached", 17, true, false, false, 0},
		{"evidence-gap", []event{arrival}, 18, "unknown", 17, false, false, false, 0},
		{"reimport-idempotent", []event{imported, request, arrival}, 48, "satisfied", 17, true, true, false, 0},
		{"closed", []event{arrival, request, closeEvent}, 21, "satisfied", 17, true, true, true, 0},
		{"reopen-fresh-follow-up", []event{arrival, request, closeEvent, reopen}, 32, "satisfied", 38, true, true, false, 1},
	} {
		t.Run(row.name, func(t *testing.T) {
			r := evaluate(row.events, p, instant(row.asOf), instant(row.asOf), row.adequate)
			if !r.start.Equal(instant(9)) || !r.firstDue.Equal(instant(13)) || !r.followDue.Equal(instant(row.follow)) || r.first != row.first || r.followBreach != row.followBreach || r.closed != row.closed || len(r.oldFollow) != row.old || r.policy != "trial-1" {
				t.Fatalf("unexpected result %+v", r)
			}
			if row.old > 0 && !r.oldFollow[0].Equal(instant(17)) {
				t.Fatalf("original follow-up missing: %v", r.oldFollow)
			}
			if row.old == 2 && !r.oldFollow[1].Equal(instant(23)) {
				t.Fatalf("intermediate follow-up missing: %v", r.oldFollow)
			}
		})
	}
}

func TestCalendar(t *testing.T) {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	local := func(year int, month time.Month, day, hour int) time.Time {
		return time.Date(year, month, day, hour, 0, 0, 0, loc)
	}
	// Friday starts on EST. Monday is a configured holiday. Tuesday is EDT.
	arrival := local(2026, 3, 6, 16)
	p := policy{"calendar-1", 4 * time.Hour, 8 * time.Hour, workday(local(2026, 3, 9, 9))}
	r := evaluate([]event{{id: "arrival", kind: "incoming", at: arrival, known: arrival}}, p, arrival, arrival, true)
	if want1, want2 := local(2026, 3, 10, 12), local(2026, 3, 10, 16); !r.firstDue.Equal(want1) || !r.followDue.Equal(want2) || r.policy != "calendar-1" {
		t.Fatalf("unexpected result %+v", r)
	}
	t.Logf("calendar first=%s follow=%s", r.firstDue.Format(time.RFC3339), r.followDue.Format(time.RFC3339))
}

func TestCorrectionSameBusinessTime(t *testing.T) {
	p := policy{"trial-1", 4 * time.Hour, 8 * time.Hour, add24}
	for _, row := range []struct{ initial, corrected, before, after string }{
		{"ack", "effective", "breached", "satisfied"},
		{"effective", "ack", "satisfied", "breached"},
	} {
		t.Run(fmt.Sprintf("%s-to-%s", row.initial, row.corrected), func(t *testing.T) {
			events := []event{
				{id: "arrival", kind: "incoming", at: instant(9), known: instant(9)},
				{id: "reply", kind: row.initial, at: instant(11), known: instant(11)},
				{id: "reply", kind: row.corrected, at: instant(11), known: instant(16)},
			}
			old := evaluate(events, p, instant(14), instant(14), true)
			revised := evaluate(events, p, instant(14), instant(17), true)
			if old.first != row.before || revised.first != row.after || !old.firstDue.Equal(revised.firstDue) {
				t.Fatalf("unexpected %s -> %s", old.first, revised.first)
			}
			t.Logf("14:00 as of cutoff 14:00=%s, restated at cutoff 17:00=%s", old.first, revised.first)
		})
	}
}
