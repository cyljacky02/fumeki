import sqlite3


def run(typed):
    db = sqlite3.connect(':memory:')
    db.executescript('''
        CREATE TABLE revision(kind TEXT, id INTEGER, payload TEXT, PRIMARY KEY(kind,id));
        INSERT INTO revision VALUES ('sla',1,'4h'), ('sla',2,'8h'), ('rule',1,'r1'), ('rule',2,'owner X'),
          ('registry',1,'owner X'), ('registry',2,'owner Y'), ('mail',1,'old scope'), ('mail',2,'new scope'),
          ('qualification',1,'insufficient'), ('qualification',2,'sufficient');
        CREATE TABLE head(kind TEXT PRIMARY KEY, rev INTEGER, generation INTEGER DEFAULT 0,
          FOREIGN KEY(kind,rev) REFERENCES revision(kind,id));
        INSERT INTO head(kind,rev) SELECT DISTINCT kind,1 FROM revision;
        CREATE TABLE cases(id INTEGER PRIMARY KEY, policy INTEGER, original_due INTEGER);
        INSERT INTO cases VALUES (1,1,4);
        CREATE TABLE decisions(id INTEGER PRIMARY KEY, rules INTEGER);
        CREATE TABLE cursor(generation INTEGER, marker TEXT);
        INSERT INTO cursor VALUES (0,'old cursor');
        CREATE TABLE operational(approved INTEGER, frozen INTEGER);
        INSERT INTO operational VALUES (0,0);
    ''')
    db.execute('PRAGMA foreign_keys=ON')

    def head(kind):
        return db.execute('SELECT rev,generation FROM head WHERE kind=?', (kind,)).fetchone()

    def publish(kind, revision, expected_generation):
        return bool(db.execute('''UPDATE head SET rev=?, generation=generation+1
                                 WHERE kind=? AND generation=?''', (revision, kind, expected_generation)).rowcount)

    assert publish('sla', 2, 0)
    db.execute('INSERT INTO cases VALUES (2,?,8)', (head('sla')[0],))
    if typed:
        earlier_policy = db.execute('SELECT policy FROM cases WHERE id=1').fetchone()[0]
        db.execute('UPDATE cases SET policy=? WHERE id=1', (head('sla')[0],))  # explicitly migrated case
    else:
        earlier_policy = head('sla')[0]
    sla = (earlier_policy, *db.execute('SELECT policy FROM cases WHERE id=2').fetchone(),
           *db.execute('SELECT policy,original_due FROM cases WHERE id=1').fetchone())

    assert publish('rule', 2, 0)
    db.execute('INSERT INTO decisions VALUES (1,?)', (head('rule')[0],))
    assert publish('rule', 1, 1)
    old_rules = db.execute('SELECT rules FROM decisions').fetchone()[0] if typed else head('rule')[0]
    rules = (head('rule')[0], old_rules)
    tested_registry = head('registry')[0]
    assert publish('registry', 2, 0)  # removes X, the only owner produced by r2
    with db:
        release = (not typed or tested_registry == head('registry')[0]) and publish('rule', 2, 2)

    assert publish('mail', 2, 0)
    submitted = db.execute('''UPDATE cursor SET marker='advanced' WHERE generation=0
                          AND (?=0 OR generation=(SELECT generation FROM head WHERE kind='mail'))''', (typed,)).rowcount

    def allowed():
        approved, frozen = db.execute('SELECT approved,frozen FROM operational').fetchone()
        sufficient = head('qualification')[0] == 2
        return sufficient and (not typed or (bool(approved) and not frozen))

    assert publish('qualification', 2, 0)
    before = allowed()
    db.execute('UPDATE operational SET approved=1')
    after = allowed()
    db.execute('UPDATE operational SET frozen=1')
    frozen = allowed()
    qualification = (before, after, frozen, head('qualification')[0])
    db.close()
    return sla, rules, (release,), (submitted,), qualification


expected = {
    'SLA pinning and migration (16 Q53)': (1, 2, 2, 4),
    'rule rollback and frozen decision (14 Q35, 12 Q59)': (1, 2),
    'rule release after removal of referenced candidate (12 Q58/Q59)': (False,),
    'old cursor after scope edit (05 Q70)': (0,),
    'quality record through approval and freeze (12 Q60/Q61)': (False, True, False, 2),
}
for typed in (False, True):
    observed = run(typed)
    mismatches = [name for (name, required), actual in zip(expected.items(), observed, strict=True) if actual != required]
    assert len(mismatches) == (0 if typed else len(expected))
    print(f'{"typed commands" if typed else "head-only contract"}: {len(expected) - len(mismatches)}/{len(expected)} matched')
    for (name, _), actual in zip(expected.items(), observed, strict=True):
        print(f'  {name} = {actual}')
