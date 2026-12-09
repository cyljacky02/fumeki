package slaproto

import (
	"fmt"
	"math/rand"
	"testing"
	"time"
)

var tpe = time.FixedZone("Asia/Taipei", 8*3600)

// 2026-12-07 is a Monday.
func at(day, hh, mm int) time.Time { return time.Date(2026, 12, day, hh, mm, 0, 0, tpe) }

var p2 = Policy{Version: "trial-v1", First: 4 * time.Hour, Follow: 8 * time.Hour, Cal: AlwaysOn{}}

func full(through time.Time) Coverage {
	return Coverage{BoundaryStart: at(1, 0, 0), SyncedThrough: through}
}

func ev(id string, k Kind, t time.Time) Event { return Event{ID: id, Kind: k, At: t, RecordedAt: t} }
func reply(id string, t time.Time, eff, prog bool) Event {
	e := ev(id, Reply, t)
	e.Effective, e.Progress = eff, prog
	return e
}

func get(r Result, id string) Obligation {
	for _, o := range r.Obligations {
		if o.ID == id {
			return o
		}
	}
	return Obligation{}
}

func show(t *testing.T, label string, r Result) {
	for _, o := range r.Obligations {
		met := ""
		if !o.MetAt.IsZero() {
			met = " metAt=" + o.MetAt.Format("02 15:04")
		}
		t.Logf("%-34s %-10s due=%s orig=%s %-9s%s %s", label, o.ID, o.Due.Format("02 15:04"), o.OriginalDue.Format("02 15:04"), o.State, met, o.Reason)
	}
}

// ---- Spec §6 worked example as a table ----
func TestSpecSection6(t *testing.T) {
	a := ev("m1", Actionable, at(7, 9, 0))
	ack := reply("m2", at(7, 10, 0), false, false)
	info := reply("m3", at(7, 11, 0), true, false)
	prog := reply("m4", at(7, 15, 0), true, true)
	chg := Event{ID: "op1", Kind: DeadlineChange, At: at(7, 16, 0), RecordedAt: at(7, 16, 0), NewDue: at(8, 10, 0)}

	steps := []struct {
		name      string
		hist      []Event
		asOf      time.Time
		firstDue  time.Time
		firstSt   State
		followID  string
		followDue time.Time
		followSt  State
	}{
		{"actionable 09:00", []Event{a}, at(7, 9, 30), at(7, 13, 0), Open, "c/follow/0", at(7, 17, 0), Open},
		{"ack 10:00 changes nothing", []Event{a, ack}, at(7, 10, 30), at(7, 13, 0), Open, "c/follow/0", at(7, 17, 0), Open},
		{"effective info request 11:00", []Event{a, ack, info}, at(7, 11, 30), at(7, 13, 0), Met, "c/follow/0", at(7, 17, 0), Open},
		{"progress 15:00 -> 23:00", []Event{a, ack, info, prog}, at(7, 15, 30), at(7, 13, 0), Met, "c/follow/1", at(7, 23, 0), Open},
		{"approved change keeps prior", []Event{a, ack, info, prog, chg}, at(7, 16, 30), at(7, 13, 0), Met, "c/follow/1", at(8, 10, 0), Open},
	}
	for _, s := range steps {
		r := Evaluate("c", s.hist, p2, full(s.asOf), s.asOf, s.asOf)
		show(t, s.name, r)
		f, fo := get(r, "c/first"), get(r, s.followID)
		if !f.Due.Equal(s.firstDue) || f.State != s.firstSt || !fo.Due.Equal(s.followDue) || fo.State != s.followSt {
			t.Errorf("%s: got first %v/%s follow %v/%s", s.name, f.Due, f.State, fo.Due, fo.State)
		}
	}
	r := Evaluate("c", []Event{a, ack, info, prog, chg}, p2, full(at(7, 16, 30)), at(7, 16, 30), at(7, 16, 30))
	if o := get(r, "c/follow/1"); !o.OriginalDue.Equal(at(7, 23, 0)) {
		t.Errorf("original deadline lost: %v", o.OriginalDue)
	}
}

func TestPauseAfterBreachCannotErase(t *testing.T) {
	a := ev("m1", Actionable, at(7, 9, 0))
	asOf := at(7, 15, 0)
	r1 := Evaluate("c", []Event{a}, p2, full(asOf), asOf, asOf)
	r2 := Evaluate("c", []Event{a, ev("op", Pause, at(7, 14, 0))}, p2, full(asOf), asOf, asOf)
	show(t, "overdue", r1)
	show(t, "overdue+pause 14:00", r2)
	if get(r1, "c/first").State != Breached || get(r2, "c/first").State != Breached || !r2.Paused {
		t.Fatal("pause erased breach")
	}
}

// Trivially true in the pure function: the risk lives in whoever builds the two histories.
func TestOneReplyTwoCases(t *testing.T) {
	asOf := at(7, 14, 0)
	a := Evaluate("A", []Event{ev("m1", Actionable, at(7, 9, 0)), reply("m9", at(7, 11, 0), true, false)}, p2, full(asOf), asOf, asOf)
	b := Evaluate("B", []Event{ev("m1", Actionable, at(7, 9, 0)), reply("m9", at(7, 11, 0), false, false)}, p2, full(asOf), asOf, asOf)
	if get(a, "A/first").State != Met || get(b, "B/first").State != Breached {
		t.Fatal(get(a, "A/first").State, get(b, "B/first").State)
	}
}

func TestReimportDoesNotResetEventTime(t *testing.T) {
	a := ev("m1", Actionable, at(7, 9, 0))
	dup := Event{ID: "m1", Kind: Actionable, At: at(9, 8, 0), RecordedAt: at(9, 8, 0)} // bad re-import stamped with import time
	asOf := at(9, 9, 0)
	r := Evaluate("c", []Event{a, dup}, p2, full(asOf), asOf, asOf)
	if !get(r, "c/first").Due.Equal(at(7, 13, 0)) {
		t.Fatal("event time reset")
	}
}

func TestBusinessCalendarAndHoliday(t *testing.T) {
	cal := BusinessHours{Loc: tpe, Start: 9, End: 18, Holidays: map[string]bool{"2026-12-14": true}}
	pol := Policy{Version: "trial-bh-v1", First: 4 * time.Hour, Follow: 8 * time.Hour, Cal: cal}
	cases := []struct {
		name      string
		anchor    time.Time
		first, fu time.Time
	}{
		{"Mon 09:00", at(7, 9, 0), at(7, 13, 0), at(7, 17, 0)},
		{"Mon 16:00 crosses close", at(7, 16, 0), at(8, 11, 0), at(8, 15, 0)},
		{"Fri 16:00 crosses weekend+holiday Mon", at(11, 16, 0), at(15, 11, 0), at(15, 15, 0)},
		{"Sat 10:00 starts next working day (Tue, Mon holiday)", at(12, 10, 0), at(15, 13, 0), at(15, 17, 0)},
		{"Mon 20:30 after hours", at(7, 20, 30), at(8, 13, 0), at(8, 17, 0)},
	}
	for _, c := range cases {
		r := Evaluate("c", []Event{ev("m1", Actionable, c.anchor)}, pol, full(c.anchor), c.anchor, c.anchor)
		f, fo := get(r, "c/first"), get(r, "c/follow/0")
		t.Logf("%-52s first=%s follow=%s policy=%s", c.name, f.Due.Format("Mon 02 15:04"), fo.Due.Format("Mon 02 15:04"), f.Policy)
		if !f.Due.Equal(c.first) || !fo.Due.Equal(c.fu) {
			t.Errorf("%s: got %v %v", c.name, f.Due, fo.Due)
		}
	}
}

func TestCloseReopen(t *testing.T) {
	h := []Event{ev("m1", Actionable, at(7, 9, 0)), reply("m3", at(7, 11, 0), true, false),
		ev("op1", Close, at(7, 12, 0)), ev("op2", Reopen, at(8, 10, 0))}
	asOf := at(8, 11, 0)
	r := Evaluate("c", h, p2, full(asOf), asOf, asOf)
	show(t, "close 12:00, reopen next 10:00", r)
	if f := get(r, "c/first"); f.State != Met || !f.Due.Equal(at(7, 13, 0)) {
		t.Fatal("reopen changed first response")
	}
	if fo := get(r, "c/follow/1"); !fo.Due.Equal(at(8, 18, 0)) || fo.State != Open {
		t.Fatal("reopen follow-up wrong", fo)
	}
}

func TestUnknownIsNotBreach(t *testing.T) {
	a := ev("m1", Actionable, at(7, 9, 0))
	asOf := at(7, 14, 0)
	gap := full(asOf)
	gap.Holes = []Hole{{at(7, 10, 0), at(7, 11, 0), "410-rebaseline"}}
	behind := full(at(7, 12, 0))
	outside := Coverage{BoundaryStart: at(7, 9, 30), SyncedThrough: asOf}
	for name, c := range map[string]Coverage{"gap": gap, "behind": behind, "outside": outside} {
		r := Evaluate("c", []Event{a}, p2, c, asOf, asOf)
		f := get(r, "c/first")
		t.Logf("%-8s -> %s (%s)", name, f.State, f.Reason)
		if f.State != Unknown {
			t.Errorf("%s: %s", name, f.State)
		}
	}
	// pending role on an observed reply
	pend := reply("m5", at(7, 12, 0), false, false)
	pend.Pending = true
	r := Evaluate("c", []Event{a, pend}, p2, full(asOf), asOf, asOf)
	t.Logf("pending  -> %s (%s)", get(r, "c/first").State, get(r, "c/first").Reason)
	if get(r, "c/first").State != Unknown {
		t.Error("pending reply role treated as breach")
	}
}

// ---- Claim 4.3: folder/interval SYNC coverage is not sufficient ----
func TestSyncCoverageAloneGivesFalseBreach(t *testing.T) {
	// An effective reply sent 12:00 IS in the mailbox and IS ingested, but Codex is down:
	// it is not yet linked to the case, so it is absent from the case history.
	a := ev("m1", Actionable, at(7, 9, 0))
	asOf := at(7, 14, 0)
	syncOnly := full(asOf)
	r := Evaluate("c", []Event{a}, p2, syncOnly, asOf, asOf)
	t.Logf("sync coverage only            -> %s", get(r, "c/first").State)
	withProc := full(asOf)
	withProc.ProcessedThrough = at(7, 11, 30)
	r2 := Evaluate("c", []Event{a}, p2, withProc, asOf, asOf)
	t.Logf("sync + processing watermark   -> %s (%s)", get(r2, "c/first").State, get(r2, "c/first").Reason)
	if get(r, "c/first").State != Breached || get(r2, "c/first").State != Unknown {
		t.Fatal("unexpected")
	}
}

// ---- late evidence: the answer is NOT monotone in knowledge time ----
func TestLateDeliveryFlipsBreach(t *testing.T) {
	a := ev("m1", Actionable, at(7, 9, 0))
	late := reply("m7", at(7, 12, 55), true, false) // sent 12:55
	late.RecordedAt = at(7, 13, 10)                 // delivered/synced 13:10
	h := []Event{a, late}
	r1 := Evaluate("c", h, p2, full(at(7, 13, 1)), at(7, 13, 2), at(7, 13, 2))
	r2 := Evaluate("c", h, p2, full(at(7, 13, 10)), at(7, 13, 10), at(7, 13, 10))
	t.Logf("as known 13:02 -> %s ; as known 13:10 -> %s", get(r1, "c/first").State, get(r2, "c/first").State)
	if get(r1, "c/first").State != Breached || get(r2, "c/first").State != Met {
		t.Fatal("unexpected")
	}
}

// ---- Claim 3.4(b): correction of "effective" under a two-timestamp log ----
func TestCorrectionBitemporal(t *testing.T) {
	a := ev("m1", Actionable, at(7, 9, 0))
	r1 := reply("m3", at(7, 11, 0), true, false) // AI said effective
	fix := reply("m3#fix", at(7, 11, 0), false, false)
	fix.Supersedes, fix.RecordedAt = "m3", at(8, 9, 0) // human: it was only an ack
	h := []Event{a, r1, fix}
	asOf := at(8, 10, 0)
	then := Evaluate("c", h, p2, full(asOf), asOf, at(7, 18, 0))
	now := Evaluate("c", h, p2, full(asOf), asOf, asOf)
	t.Logf("as known 07 18:00 -> %s ; as corrected -> %s", get(then, "c/first").State, get(now, "c/first").State)
	if get(then, "c/first").State != Met || get(now, "c/first").State != Breached {
		t.Fatal("unexpected")
	}
}

// ---- Claim 3.5: merge as "union of histories" erases a breach ----
func TestNaiveMergeErasesBreach(t *testing.T) {
	asOf := at(7, 16, 0)
	A := []Event{ev("a1", Actionable, at(7, 9, 0)), reply("a2", at(7, 10, 0), true, false)}
	B := []Event{ev("b1", Actionable, at(7, 8, 0))} // duplicate report, never answered
	rb := Evaluate("B", B, p2, full(asOf), asOf, asOf)
	union := append(append([]Event{}, A...), B...)
	ru := Evaluate("A", union, p2, full(asOf), asOf, asOf)
	t.Logf("before merge: B/first=%s ; after union-merge into A: A/first=%s due=%s", get(rb, "B/first").State, get(ru, "A/first").State, get(ru, "A/first").Due.Format("15:04"))
	if get(rb, "B/first").State != Breached || get(ru, "A/first").State != Met {
		t.Fatal("unexpected")
	}
	// mirror: union can also CREATE a breach on a case that was answered in time
	A2 := []Event{ev("a1", Actionable, at(7, 9, 0)), reply("a2", at(7, 9, 30), true, false)}
	B2 := []Event{ev("b1", Actionable, at(7, 5, 0))}
	ra := Evaluate("A", A2, p2, full(asOf), asOf, asOf)
	ru2 := Evaluate("A", append(append([]Event{}, A2...), B2...), p2, full(asOf), asOf, asOf)
	t.Logf("mirror: A/first before=%s after union=%s", get(ra, "A/first").State, get(ru2, "A/first").State)
}

// ---- invariants as properties (A06 "not reset" rules in general form) ----
func randHist(r *rand.Rand) []Event {
	h := []Event{ev("m0", Actionable, at(7, 9, 0))}
	n := r.Intn(6)
	for i := 0; i < n; i++ {
		tm := at(7, 9, 0).Add(time.Duration(r.Intn(36*60)) * time.Minute)
		switch r.Intn(5) {
		case 0:
			h = append(h, reply(fmt.Sprint("r", i), tm, false, false))
		case 1:
			h = append(h, reply(fmt.Sprint("r", i), tm, true, false))
		case 2:
			h = append(h, reply(fmt.Sprint("r", i), tm, true, true))
		case 3:
			h = append(h, ev(fmt.Sprint("x", i), Actionable, tm))
		case 4:
			e := ev(fmt.Sprint("d", i), DeadlineChange, tm)
			e.NewDue = tm.Add(time.Duration(1+r.Intn(10)) * time.Hour)
			h = append(h, e)
		}
	}
	return h
}

func sig(r Result) string {
	s := ""
	for _, o := range r.Obligations {
		s += fmt.Sprintf("%s|%s|%s|%s;", o.ID, o.Due.Format(time.RFC3339), o.OriginalDue.Format(time.RFC3339), o.State)
	}
	return s
}

func TestProperties(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	const N = 20000
	asOf := at(9, 0, 0)
	cov := full(asOf)
	for i := 0; i < N; i++ {
		h := randHist(rng)
		base := Evaluate("c", h, p2, cov, asOf, asOf)
		// P1: pause/resume anywhere changes no obligation
		tm := at(7, 9, 0).Add(time.Duration(rng.Intn(36*60)) * time.Minute)
		hp := append(append([]Event{}, h...), ev("p", Pause, tm), ev("q", Resume, tm.Add(3*time.Hour)))
		if sig(Evaluate("c", hp, p2, cov, asOf, asOf)) != sig(base) {
			t.Fatalf("P1 pause changed obligations: %v", h)
		}
		// P2: re-importing any event later changes nothing
		d := h[rng.Intn(len(h))]
		d.RecordedAt = asOf
		if sig(Evaluate("c", append(append([]Event{}, h...), d), p2, cov, asOf, asOf)) != sig(base) {
			t.Fatalf("P2 re-import changed obligations")
		}
		// P3: close+reopen never changes the first-response obligation
		hc := append(append([]Event{}, h...), ev("c1", Close, tm), ev("c2", Reopen, tm.Add(2*time.Hour)))
		if a, b := get(Evaluate("c", hc, p2, cov, asOf, asOf), "c/first"), get(base, "c/first"); a.State != b.State || !a.Due.Equal(b.Due) {
			t.Fatalf("P3 reopen changed first response")
		}
		// P4: with fixed knowledge and full coverage, a first-response breach never un-happens as asOf advances
		mid := at(7, 9, 0).Add(time.Duration(rng.Intn(30*60)) * time.Minute)
		early := get(Evaluate("c", h, p2, full(mid), mid, asOf), "c/first")
		lateS := get(base, "c/first")
		if (early.State == Breached || early.State == MetLate) && !(lateS.State == Breached || lateS.State == MetLate) {
			t.Fatalf("P4 breach disappeared with time: %v", h)
		}
	}
	t.Logf("4 properties x %d random histories OK", N)
}
