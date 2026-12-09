"""Small offline counterexamples to the proposed cuts. Run with Python 3.13+."""

import sqlite3
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent


def case_ledger():
    db = sqlite3.connect(':memory:', isolation_level=None)
    db.executescript('''
        CREATE TABLE cases(id PRIMARY KEY, correlation, owner, revision, confirmed);
        INSERT INTO cases VALUES ('c1', 'group-a', 'AI-old', 1, 0);
        CREATE TABLE events(seq INTEGER PRIMARY KEY, operation UNIQUE, case_id,
                            effective, recorded, kind, value);
        CREATE TABLE security_audit(operation, decision);
        INSERT INTO events VALUES (1, 'deadline', 'c1', 13, 10, 'original_due', 13);
        INSERT INTO events VALUES (2, 'report-fact', 'c1', 13, 15, 'breach_assessment', 'breached');
    ''')
    considered = tuple(db.execute("SELECT id, revision FROM cases WHERE correlation='group-a'"))
    db.execute("INSERT INTO cases VALUES ('c2', 'group-a', 'B', 1, 0)")
    selected_revisions_match = tuple(db.execute("SELECT id, revision FROM cases WHERE id='c1'")) == considered
    candidate_set_matches = tuple(db.execute("SELECT id, revision FROM cases WHERE correlation='group-a'")) == considered
    assert selected_revisions_match and not candidate_set_matches
    print(f'ledger: selected revisions match={selected_revisions_match}; candidate set matches={candidate_set_matches}')

    def apply_owner(operation, actor, expected, new_owner, fail=False):
        db.execute('BEGIN IMMEDIATE')
        previous = db.execute('SELECT owner, revision, confirmed FROM cases WHERE id=?', ('c1',)).fetchone()
        if db.execute('SELECT 1 FROM events WHERE operation=?', (operation,)).fetchone():
            db.commit()
            return 'duplicate'
        if actor == 'unauthorized':
            db.execute('INSERT INTO security_audit VALUES (?, ?)', (operation, 'denied'))
            db.commit()
            return 'denied'
        if previous[1] != expected:
            db.rollback()
            return 'stale'
        if previous[2] and actor == 'automatic':
            db.rollback()
            return 'human-confirmed'
        db.execute('UPDATE cases SET owner=?, revision=revision+1, confirmed=? WHERE id=?',
                   (new_owner, actor == 'human', 'c1'))
        if fail:
            db.rollback()
            return 'rolled back'
        db.execute('INSERT INTO events VALUES (NULL, ?, ?, ?, ?, ?, ?)',
                   (operation, 'c1', 16, 16, 'owner', new_owner))
        db.commit()
        return 'applied'

    outcomes = (
        apply_owner('human', 'human', 1, 'Alice'),
        apply_owner('ai-before-human', 'automatic', 1, 'AI-new'),
        apply_owner('ai-after-human', 'automatic', 2, 'AI-new'),
        apply_owner('human', 'human', 1, 'Alice'),
        apply_owner('failed', 'human', 2, 'Later', fail=True),
        apply_owner('unauthorized', 'unauthorized', 2, 'Leak'),
    )
    assert outcomes == ('applied', 'stale', 'human-confirmed', 'duplicate', 'rolled back', 'denied')
    assert db.execute('SELECT owner, revision FROM cases WHERE id=?', ('c1',)).fetchone() == ('Alice', 2)
    print(f'ledger: {outcomes}; owner=Alice@2; denial audit={db.execute("SELECT COUNT(*) FROM security_audit").fetchone()[0]}')

    # A late correction establishes that the previous assessment was wrong.
    # The report cutoff and the late correction share the same coarse clock tick.
    cutoff = db.execute('SELECT MAX(seq) FROM events').fetchone()[0]
    db.executescript('''
        INSERT INTO events VALUES (NULL, 'late-reply', 'c1', 12, 16, 'effective_reply', 12);
        INSERT INTO events VALUES (NULL, 'correction', 'c1', 13, 16, 'breach_assessment', 'met');
        INSERT INTO events VALUES (NULL, 'extension', 'c1', 18, 17, 'new_due', 18);
    ''')
    query = "SELECT value FROM events WHERE kind='breach_assessment' AND effective<=13 AND {} ORDER BY seq DESC LIMIT 1"
    date_only = db.execute(query.format('recorded<=16')).fetchone()[0]
    original = db.execute(query.format('seq<=?'), (cutoff,)).fetchone()[0]
    corrected = db.execute(query.format('seq<=?'), (cutoff + 2,)).fetchone()[0]
    dates = tuple(db.execute("SELECT value FROM events WHERE kind IN ('original_due', 'new_due') ORDER BY seq"))
    assert (date_only, original, corrected, dates) == ('met', 'breached', 'met', ((13,), (18,)))
    print(f'ledger: clock-only={date_only}; saved cutoff={original}; corrected={corrected}; deadlines={dates}')
    db.close()

    path = ROOT / 'ledger-wal.sqlite'
    path.unlink(missing_ok=True)
    reader = sqlite3.connect(path, isolation_level=None)
    reader.executescript('PRAGMA journal_mode=WAL; CREATE TABLE revision(n); INSERT INTO revision VALUES (1);')
    writer = sqlite3.connect(path, isolation_level=None)
    reader.execute('BEGIN')
    assert reader.execute('SELECT n FROM revision').fetchone()[0] == 1
    writer.execute('UPDATE revision SET n=2')
    try:
        reader.execute('UPDATE revision SET n=3')
    except sqlite3.OperationalError as error:
        assert error.sqlite_errorname == 'SQLITE_BUSY_SNAPSHOT'
        reader.rollback()
        reader.execute('BEGIN IMMEDIATE')
        current = reader.execute('SELECT n FROM revision').fetchone()[0]
        assert current == 2
        reader.rollback()
        print(f'ledger: stale WAL read upgrade={error.sqlite_errorname}; fresh writer revision={current}')
    else:
        raise AssertionError('stale read transaction wrote')
    writer.close()
    reader.close()


def decision_basis():
    # Same stored inputs/outputs, two possible omitted AI predictions.
    # The fixture is a counterexample, not a provider quality test.
    basis = {'allowed_owners': ['a', 'b']}
    stored_hybrid = {'owner': 'a', 'owner_source': 'rule', 'ai_extraction': 'issue-1'}
    latest_registry = {'allowed_owners': ['a', 'b', 'c']}
    independent_worlds = [{'owner': 'a'}, {'owner': 'b'}]
    assert all(world['owner'] in basis['allowed_owners'] for world in independent_worlds)
    assert latest_registry != basis and stored_hybrid.get('ai_owner') is None
    print('basis: frozen owners=a,b; current owners=a,b,c; identical hybrid record permits AI-only owner=a or b')

    # Call counts for a one-call-per-candidate stratum. A sample restricted to
    # fallbacks sees no full rule answer and cannot observe its baseline gap.
    population = [True, True, True, False]  # True = rule answered completely.
    baseline_storage = [None if solved else 'prediction' for solved in population]
    number_missing = baseline_storage.count(None)
    fallback_sample_missing = [result for solved, result in zip(population, baseline_storage) if not solved].count(None)
    assert (number_missing, fallback_sample_missing) == (3, 0)
    print(f'basis: missing original AI-only outputs={number_missing}/{len(population)}; fallback-only sample={fallback_sample_missing}/1')

    # Assignment by case or by thread alone can leak after a bridge is discovered.
    assigned = {'case-a': 'development', 'case-b': 'holdout'}
    links = {'case-a': {'thread-a'}, 'case-b': {'thread-b'}}
    assert not links['case-a'] & links['case-b']
    links['case-b'].add('thread-a')
    collision = links['case-a'] & links['case-b'] and assigned['case-a'] != assigned['case-b']
    assert collision
    print('basis: late bridge between frozen development and holdout groups detected')


def shadow():
    live_path = ROOT / 'shadow-live.sqlite'
    restore_path = ROOT / 'shadow-restored.sqlite'
    for path in (live_path, restore_path):
        path.unlink(missing_ok=True)
    live = sqlite3.connect(live_path)
    with live:
        live.executescript('''
            CREATE TABLE cases(id PRIMARY KEY, owner);
            INSERT INTO cases VALUES ('production-local', 'Alice');
            CREATE TABLE isolated_run_result(run, rule_version, candidate_owner, reminder_kind);
        ''')
    # A mutable shared projection tagged as simulated can affect real reads.
    with live:
        live.execute('ALTER TABLE cases ADD COLUMN simulated DEFAULT 0')
    live.execute("UPDATE cases SET owner='Bob', simulated=1 WHERE id='production-local'")
    visible, real_count = (live.execute(query).fetchone()[0] for query in (
        'SELECT owner FROM cases', 'SELECT COUNT(*) FROM cases WHERE simulated=0',
    ))
    live.rollback()
    assert (visible, real_count) == ('Bob', 0)
    print(f'shadow: in-place tagged owner={visible}; even filtered real cases={real_count}')
    with live:
        live.execute("INSERT INTO isolated_run_result VALUES ('shadow-run', 42, 'Bob', 'simulated')")
    assert live.execute('SELECT owner FROM cases').fetchone()[0] == 'Alice'
    print('shadow: isolated run recorded candidate=Bob and simulated reminder; live owner=Alice')

    restored = sqlite3.connect(restore_path)
    live.backup(restored)
    restored.close()
    live.close()
    with sqlite3.connect(restore_path.as_uri() + '?mode=ro', uri=True) as check:
        assert check.execute('PRAGMA integrity_check').fetchone()[0] == 'ok'
        try:
            check.execute('DELETE FROM cases')
        except sqlite3.OperationalError as error:
            assert error.sqlite_errorname == 'SQLITE_READONLY'
            print(f'shadow: backup integrity=ok; restored write={error.sqlite_errorname}')
        else:
            raise AssertionError('restored database accepted a write')
    check.close()


if __name__ == '__main__':
    experiments = {'ledger': case_ledger, 'basis': decision_basis, 'shadow': shadow}
    for name in sys.argv[1:] or experiments:
        experiments[name]()
