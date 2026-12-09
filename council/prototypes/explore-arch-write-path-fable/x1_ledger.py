"""X1: throwaway SQLite prototype of the 'Case Ledger' commit, to falsify claims 1.1-1.5.
SQL-level semantics only (python stdlib sqlite3); the Go driver is not tested here.
"""
import sqlite3, json, os

P = "/tmp/explore-arch-write-path-fable/x1.db"
if os.path.exists(P):
    os.remove(P)
db = sqlite3.connect(P, isolation_level=None)
db.execute("PRAGMA foreign_keys=ON")
db.executescript("""
CREATE TABLE cases(
  id INTEGER PRIMARY KEY, lifecycle TEXT NOT NULL, version INTEGER NOT NULL DEFAULT 0);
-- one row per aspect of a case; carries its own version + authority
CREATE TABLE case_fact(
  case_id INTEGER NOT NULL REFERENCES cases(id), aspect TEXT NOT NULL, value TEXT,
  source TEXT NOT NULL CHECK(source IN('human','ai','rule')),
  confirmed INTEGER NOT NULL DEFAULT 0, aspect_version INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY(case_id, aspect));
CREATE TABLE assignee(
  case_id INTEGER NOT NULL REFERENCES cases(id), person TEXT NOT NULL,
  role TEXT NOT NULL CHECK(role IN('primary','collaborator')), active INTEGER NOT NULL DEFAULT 1);
CREATE UNIQUE INDEX one_primary ON assignee(case_id) WHERE role='primary' AND active=1;
-- one operation (the audit unit) : N case events
CREATE TABLE op(
  seq INTEGER PRIMARY KEY AUTOINCREMENT, idem_key TEXT NOT NULL UNIQUE, actor TEXT NOT NULL,
  kind TEXT NOT NULL, outcome TEXT NOT NULL, reason TEXT, recorded_at TEXT NOT NULL);
CREATE TABLE case_event(
  id INTEGER PRIMARY KEY AUTOINCREMENT, op_seq INTEGER NOT NULL REFERENCES op(seq),
  case_id INTEGER REFERENCES cases(id), type TEXT NOT NULL, event_time TEXT NOT NULL,
  payload TEXT, supersedes INTEGER REFERENCES case_event(id));
CREATE TRIGGER ev_no_upd BEFORE UPDATE ON case_event BEGIN SELECT RAISE(ABORT,'append-only'); END;
CREATE TRIGGER ev_no_del BEFORE DELETE ON case_event BEGIN SELECT RAISE(ABORT,'append-only'); END;
CREATE TRIGGER op_no_upd BEFORE UPDATE ON op BEGIN SELECT RAISE(ABORT,'append-only'); END;
""")

clock = ["2026-12-10T09:00"]


def commit(actor, kind, idem, case_id, aspect, value, basis, policy, confirm=False):
    """policy: 'case_version' | 'aspect_version' | 'aspect_version+authority'"""
    db.execute("BEGIN IMMEDIATE")
    try:
        cv = db.execute("SELECT version FROM cases WHERE id=?", (case_id,)).fetchone()[0]
        row = db.execute("SELECT source,confirmed,aspect_version FROM case_fact WHERE case_id=? AND aspect=?",
                         (case_id, aspect)).fetchone()
        src, conf, av = row if row else (None, 0, 0)
        outcome = "applied"
        if actor != "human":
            if policy == "case_version" and basis["case_version"] != cv:
                outcome = "rejected_stale"
            if policy.startswith("aspect_version") and basis.get(aspect, 0) != av:
                outcome = "rejected_stale"
            if policy.endswith("authority") and outcome == "applied" and src == "human" and conf:
                outcome = "rejected_human_authoritative"
        cur = db.execute("INSERT INTO op(idem_key,actor,kind,outcome,recorded_at) VALUES(?,?,?,?,?)",
                         (idem, actor, kind, outcome, clock[0]))
        if outcome == "applied":
            db.execute("""INSERT INTO case_fact(case_id,aspect,value,source,confirmed,aspect_version)
                          VALUES(?,?,?,?,?,1) ON CONFLICT(case_id,aspect) DO UPDATE SET
                          value=excluded.value, source=excluded.source, confirmed=excluded.confirmed,
                          aspect_version=aspect_version+1""",
                       (case_id, aspect, value, "human" if actor == "human" else actor, int(confirm)))
            db.execute("UPDATE cases SET version=version+1 WHERE id=?", (case_id,))
            db.execute("INSERT INTO case_event(op_seq,case_id,type,event_time,payload) VALUES(?,?,?,?,?)",
                       (cur.lastrowid, case_id, kind, clock[0], json.dumps({aspect: value})))
        db.execute("COMMIT")
        return outcome
    except sqlite3.IntegrityError as e:
        db.execute("ROLLBACK")
        return "dup_idempotency_key" if "idem_key" in str(e) else f"integrity:{e}"


def basis(case_id):
    cv = db.execute("SELECT version FROM cases WHERE id=?", (case_id,)).fetchone()[0]
    b = {"case_version": cv}
    for a, v in db.execute("SELECT aspect,aspect_version FROM case_fact WHERE case_id=?", (case_id,)):
        b[a] = v
    return b


def fact(case_id, aspect):
    return db.execute("SELECT value,source,confirmed FROM case_fact WHERE case_id=? AND aspect=?",
                      (case_id, aspect)).fetchone()


print("== A. is a version check enough for 'stale AI cannot overwrite confirmed human decisions'? ==")
for pol in ("case_version", "aspect_version", "aspect_version+authority"):
    db.execute("INSERT INTO cases(lifecycle) VALUES('pending')")
    c = db.execute("SELECT max(id) FROM cases").fetchone()[0]
    commit("ai", "set_system", f"{pol}-0", c, "system", "ERP", basis(c), pol)
    # scenario 1: human confirms system=CRM; a FRESH AI analysis (new evidence, reads current versions) proposes ERP
    commit("human", "correct_system", f"{pol}-1", c, "system", "CRM", None, pol, confirm=True)
    r1 = commit("ai", "set_system", f"{pol}-2", c, "system", "ERP", basis(c), pol)
    # scenario 2: AI computes a reply-link on basis b; meanwhile human edits an unrelated aspect (priority)
    b = basis(c)
    commit("human", "set_priority", f"{pol}-3", c, "priority", "P2", None, pol, confirm=True)
    r2 = commit("ai", "link_reply", f"{pol}-4", c, "link:msg42", "linked", b, pol)
    # scenario 3: replay of the same job (same idempotency key)
    r3 = commit("ai", "link_reply", f"{pol}-4", c, "link:msg42", "linked", b, pol)
    print(f"policy={pol:26s} fresh-AI-over-confirmed-human: {r1:28s} system now={fact(c,'system')} | "
          f"AI link after unrelated human edit: {r2:15s} | replayed job: {r3}")

print("\n== B. schema-level invariants ==")
db.execute("INSERT INTO assignee VALUES(1,'alice','primary',1)")
try:
    db.execute("INSERT INTO assignee VALUES(1,'bob','primary',1)")
except sqlite3.IntegrityError as e:
    print("second active primary ->", e)
try:
    db.execute("UPDATE case_event SET payload='{}' WHERE id=1")
except sqlite3.DatabaseError as e:
    print("UPDATE case_event ->", e)

print("\n== C. audit cardinality: one operation vs case events ==")
db.execute("BEGIN")
cur = db.execute("INSERT INTO op(idem_key,actor,kind,outcome,recorded_at) VALUES('merge-1','human','merge','applied',?)", (clock[0],))
for cid, t in ((1, "merged_into:2"), (2, "absorbed:1")):
    db.execute("INSERT INTO case_event(op_seq,case_id,type,event_time) VALUES(?,?,?,?)", (cur.lastrowid, cid, t, clock[0]))
db.execute("INSERT INTO op(idem_key,actor,kind,outcome,reason,recorded_at) VALUES('deny-1','human','read_body','denied_scope','no body permission',?)", (clock[0],))
db.execute("INSERT INTO op(idem_key,actor,kind,outcome,recorded_at) VALUES('pol-1','human','approve_sla_policy_v2','applied',?)", (clock[0],))
db.execute("COMMIT")
for r in db.execute("""SELECT o.kind,o.outcome,count(e.id) FROM op o LEFT JOIN case_event e ON e.op_seq=o.seq
                       GROUP BY o.seq HAVING o.kind IN('merge','read_body','approve_sla_policy_v2','set_system','link_reply')
                       ORDER BY count(e.id) DESC, o.seq LIMIT 8"""):
    print("op kind=%-22s outcome=%-28s case_events=%d" % r)
n0 = db.execute("SELECT count(*) FROM op o WHERE NOT EXISTS(SELECT 1 FROM case_event e WHERE e.op_seq=o.seq)").fetchone()[0]
n = db.execute("SELECT count(*) FROM op").fetchone()[0]
print(f"audit-worthy operations with ZERO case events: {n0}/{n}")

print("\n== D. can known-time be added after M1? ==")
db.execute("CREATE TABLE m1_event(id INTEGER PRIMARY KEY, case_id INT, type TEXT, event_time TEXT)")
db.execute("INSERT INTO m1_event VALUES(1,1,'created','2026-12-10T09:00')")
try:
    db.execute("ALTER TABLE m1_event ADD COLUMN recorded_at TEXT NOT NULL")
except sqlite3.OperationalError as e:
    print("ALTER ADD recorded_at NOT NULL on non-empty table ->", e)
db.execute("ALTER TABLE m1_event ADD COLUMN recorded_at TEXT")
print("nullable add works; pre-existing rows:", db.execute("SELECT id,event_time,recorded_at FROM m1_event").fetchall(),
      "-> known-time of old rows is NULL (unknown) or must be invented")
