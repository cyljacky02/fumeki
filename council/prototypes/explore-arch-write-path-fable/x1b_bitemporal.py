"""X1b: is a bitemporal (event_time + known seq/time) append-only case event log sufficient for
'report cutoff + explicit corrections' (tickets/16 Q49) and 'preserve original breaches' (Spec s6)?
Scenario adapted from Spec s6 worked example (test-only P2 4h first response, 24x7).
"""
import sqlite3

db = sqlite3.connect(":memory:")
db.executescript("""
CREATE TABLE ev(seq INTEGER PRIMARY KEY AUTOINCREMENT, case_id INT, type TEXT, event_time TEXT,
                recorded_at TEXT, supersedes INT, note TEXT);
CREATE TABLE coverage(seq INTEGER PRIMARY KEY AUTOINCREMENT, folder TEXT, from_t TEXT, to_t TEXT,
                state TEXT, recorded_at TEXT);
""")
E = lambda *a: db.execute("INSERT INTO ev(case_id,type,event_time,recorded_at,supersedes,note) VALUES(?,?,?,?,?,?)", a)
# day 1
E(1, "actionable_arrival", "D1 09:00", "D1 09:05", None, "sync+AI")
db.execute("INSERT INTO coverage(folder,from_t,to_t,state,recorded_at) VALUES('Sent','D1 11:00','D1 15:00','gap','D1 11:10')")  # sync outage
# reply was SENT 12:30 (inside 13:00 due) but only observed after the outage, 15:00
E(1, "effective_reply", "D1 12:30", "D1 15:05", None, "late import; AI classified effective")
db.execute("INSERT INTO coverage(folder,from_t,to_t,state,recorded_at) VALUES('Sent','D1 11:00','D1 15:00','observed','D1 15:00')")
# day 2: human correction - that reply was only an acknowledgement
E(1, "reply_reclassified_ack", "D1 12:30", "D2 10:00", 2, "human correction")


def first_response(case_id, known_cutoff, evaluator="v1", use_coverage=True):
    """Pure evaluator over the log as known at `known_cutoff`; as-of evaluation time = D1 14:00 or later."""
    rows = db.execute("""SELECT seq,type,event_time FROM ev e WHERE case_id=? AND recorded_at<=?
        AND NOT EXISTS(SELECT 1 FROM ev c WHERE c.supersedes=e.seq AND c.recorded_at<=?) ORDER BY event_time""",
                      (case_id, known_cutoff, known_cutoff)).fetchall()
    start = next(t for _, ty, t in rows if ty == "actionable_arrival")
    due = start[:3] + "13:00"
    ok = {"effective_reply"} if evaluator == "v1" else {"effective_reply", "reply_reclassified_ack"}  # v2 = a (buggy/changed) evaluator
    sat = [t for _, ty, t in rows if ty in ok and t <= due]
    if sat:
        return f"SATISFIED at {sat[0]}"
    cov = db.execute("""SELECT state FROM coverage WHERE recorded_at<=? ORDER BY seq DESC LIMIT 1""", (known_cutoff,)).fetchone()
    if use_coverage and cov and cov[0] == "gap":
        return "UNKNOWN (observation gap)"
    return "BREACHED (due %s)" % due


for cutoff in ("D1 14:00", "D1 16:00", "D2 12:00"):
    print(f"report cutoff {cutoff}: first-response = {first_response(1, cutoff)}")
print("after the D2 correction, re-running the D1 16:00 report still gives:", first_response(1, "D1 16:00"))
print("same D1 14:00 cutoff WITHOUT coverage-as-known-then:", first_response(1, "D1 14:00", use_coverage=False))
print("same D2 12:00 cutoff, evaluator code changed (v2):", first_response(1, "D2 12:00", evaluator="v2"))
print("\nrows needed for the as-of answer that are NOT case events:",
      db.execute("SELECT count(*) FROM coverage").fetchone()[0], "coverage rows (+ policy version, calendar, evaluator version)")
