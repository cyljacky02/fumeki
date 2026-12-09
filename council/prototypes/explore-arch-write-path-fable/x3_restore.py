"""X3b: 'restored-readonly' runtime mode - is the Case Ledger write the right enforcement point?
Take a consistent snapshot of the X1 DB, open it the way a restored copy would be opened, and see
which layer stops writes. Also list what a restored copy would do that is NOT a case write.
"""
import sqlite3, os

src = "/tmp/explore-arch-write-path-fable/x1.db"
dst = "/tmp/explore-arch-write-path-fable/restored.db"
if os.path.exists(dst):
    os.remove(dst)
s = sqlite3.connect(src)
s.execute("CREATE TABLE IF NOT EXISTS job(id INTEGER PRIMARY KEY, kind TEXT, state TEXT)")
s.execute("DELETE FROM job")
s.executemany("INSERT INTO job(kind,state) VALUES(?,?)",
              [("analysis", "queued"), ("sync:inbox(deltaLink@backup)", "queued"), ("sla_reminder", "queued")])
s.commit()
s.execute("VACUUM INTO ?", (dst,))  # consistent snapshot (stand-in for Online Backup API)
s.close()

r = sqlite3.connect(dst)
r.execute("PRAGMA query_only=ON")
for sql in ("INSERT INTO op(idem_key,actor,kind,outcome,recorded_at) VALUES('x','ai','set_system','applied','t')",
            "UPDATE job SET state='running' WHERE kind='analysis'"):
    try:
        r.execute(sql)
        print("write accepted:", sql[:40])
    except sqlite3.OperationalError as e:
        print("query_only connection ->", e, "|", sql[:28])
print("integrity_check:", r.execute("PRAGMA integrity_check").fetchone()[0])
print("queued work carried inside the snapshot (would run on resume, none is a Case write):")
for k, st in r.execute("SELECT kind,state FROM job"):
    print("   ", k, st)
r.close()
ro = sqlite3.connect(f"file:{dst}?mode=ro", uri=True)
try:
    ro.execute("DELETE FROM job")
except sqlite3.OperationalError as e:
    print("mode=ro connection ->", e)
