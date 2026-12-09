import sqlite3

# Minimal reporting oracle from 16 Q49-Q52 and 05 Q75. All IDs and rows are invented.
db = sqlite3.connect(':memory:')
db.executescript('''
CREATE TABLE case_version(id INTEGER, sys TEXT, known_at INTEGER, due INTEGER, outcome TEXT);
INSERT INTO case_version VALUES (1,'A',1,4,'unknown'), (1,'A',8,4,'met'), (2,'B',1,4,'breached');
CREATE TABLE grant_scope(actor TEXT, sys TEXT);
INSERT INTO grant_scope VALUES ('reader','A'), ('admin','A'), ('worker','A');
CREATE TABLE grant_action(actor TEXT, action TEXT);
INSERT INTO grant_action VALUES ('reader','case'), ('admin','case'), ('worker','body'), ('worker','replay');
CREATE TABLE evidence_context(id INTEGER, case_id INTEGER, sys TEXT);
INSERT INTO evidence_context VALUES (9,1,'A'), (9,2,'B');
''')


def report(actor, known_by, due_by):
    return db.execute('''
        WITH visible AS (
          SELECT c.*, row_number() OVER(PARTITION BY c.id ORDER BY c.known_at DESC) AS rank
          FROM case_version c WHERE c.known_at <= ?
        )
        SELECT count(*), count(*) FILTER(WHERE outcome != 'unknown'),
               count(*) FILTER(WHERE outcome = 'met')
        FROM visible v WHERE rank=1 AND due <= ?
          AND EXISTS(SELECT 1 FROM grant_scope g WHERE g.actor=? AND g.sys=v.sys)
          AND EXISTS(SELECT 1 FROM grant_action a WHERE a.actor=? AND a.action='case')
    ''', (known_by, due_by, actor, actor)).fetchone()


def evidence_allowed(actor, evidence_id, case_id, use):
    return bool(db.execute('''
        SELECT EXISTS(
          SELECT 1 FROM evidence_context e
          JOIN grant_scope g ON g.sys=e.sys AND g.actor=?
          WHERE e.id=? AND e.case_id=?
            AND EXISTS(SELECT 1 FROM grant_action a WHERE a.actor=g.actor AND a.action='body')
            AND EXISTS(SELECT 1 FROM grant_action a WHERE a.actor=g.actor AND a.action=?)
        )
    ''', (actor, evidence_id, case_id, use)).fetchone()[0])


outcomes = report('reader', 5, 5), report('reader', 9, 5)
assert outcomes == ((1, 0, 0), (1, 1, 1))
print('due population / determinate / met at original and corrected cutoffs:', outcomes)
checks = (
    evidence_allowed('admin', 9, 1, 'body'),
    evidence_allowed('reader', 9, 1, 'body'),
    evidence_allowed('worker', 9, 1, 'replay'),
    evidence_allowed('worker', 9, 2, 'replay'),
    evidence_allowed('worker', 9, 1, 'export'),
)
assert checks == (False, False, True, False, False)
print('admin body / reader body / scoped replay / cross-scope replay / export:', checks)
db.execute("DELETE FROM grant_scope WHERE actor='worker'")
assert not evidence_allowed('worker', 9, 1, 'replay')
print('queued replay denied after scope revocation')
