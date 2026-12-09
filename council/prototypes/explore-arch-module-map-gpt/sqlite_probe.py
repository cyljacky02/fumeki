import fcntl
import os
from pathlib import Path
import sqlite3
import subprocess
import sys
import tempfile

ROOT = Path(__file__).resolve().parent


def connect(path):
    db = sqlite3.connect(path, isolation_level=None, timeout=0.05)
    db.execute('PRAGMA foreign_keys=ON')
    return db


def apply_page(db, atomic, fail):
    if atomic:
        db.execute('BEGIN IMMEDIATE')
    db.execute('INSERT OR IGNORE INTO evidence VALUES (1, 1)')
    db.execute('INSERT OR IGNORE INTO jobs VALUES (1, 1, 1, 0)')
    if fail:
        os._exit(19)
    db.execute('UPDATE checkpoint SET cursor = 2')
    if atomic:
        db.execute('COMMIT')


def commit_analysis(db, basis, fail=False):
    db.execute('BEGIN IMMEDIATE')
    updated = db.execute('''
        UPDATE jobs SET done = 1
        WHERE id = 1 AND done = 0 AND lease = ?
          AND (SELECT revision FROM evidence WHERE id = jobs.evidence_id) = ?
          AND (SELECT revision FROM case_state) = ?
          AND (SELECT generation FROM rules) = ?
    ''', basis).rowcount
    if updated:
        db.execute('INSERT INTO result VALUES (1)')
        db.execute('INSERT INTO audit VALUES (1)')
    if fail:
        os._exit(19)
    db.execute('COMMIT')
    return updated


def page_state(db):
    return db.execute('''
        SELECT (SELECT count(*) FROM evidence), (SELECT count(*) FROM jobs), cursor
        FROM checkpoint
    ''').fetchone()


def analysis_state(db):
    return db.execute('''
        SELECT (SELECT count(*) FROM result), (SELECT count(*) FROM audit), done
        FROM jobs
    ''').fetchone()


def child(path, op, *args):
    return subprocess.run([sys.executable, '-B', __file__, str(path), op, *args],
                          check=False, capture_output=True, text=True, timeout=5)


def run():
    with tempfile.TemporaryDirectory(dir=ROOT) as temp:
        for mode in ('atomic', 'split'):
            path = Path(temp) / f'{mode}.sqlite'
            db = connect(path)
            assert db.execute('PRAGMA journal_mode=WAL').fetchone() == ('wal',)
            db.executescript('''
                CREATE TABLE evidence(id INTEGER PRIMARY KEY, revision INTEGER);
                CREATE TABLE jobs(id INTEGER PRIMARY KEY, evidence_id INTEGER REFERENCES evidence(id), lease INTEGER, done INTEGER);
                CREATE TABLE checkpoint(cursor INTEGER);
                INSERT INTO checkpoint VALUES (1);
                CREATE TABLE case_state(revision INTEGER);
                INSERT INTO case_state VALUES (1);
                CREATE TABLE rules(revision INTEGER, generation INTEGER);
                INSERT INTO rules VALUES (1, 1);
                CREATE TABLE result(job_id INTEGER PRIMARY KEY REFERENCES jobs(id));
                CREATE TABLE audit(id INTEGER PRIMARY KEY);
            ''')
            stopped = child(path, mode)
            assert stopped.returncode == 19, stopped.stderr
            observed = page_state(db)
            assert observed == ((0, 0, 1) if mode == 'atomic' else (1, 1, 1))
            print(f'{mode} crash: (evidence, jobs, cursor)={observed}')
            if mode == 'split':
                db.close()
                continue
            apply_page(db, atomic=True, fail=False)
            apply_page(db, atomic=True, fail=False)
            assert page_state(db) == (1, 1, 2)
            print('atomic replay twice:', page_state(db))

            post_crash = child(path, 'analysis')
            assert post_crash.returncode == 19, post_crash.stderr
            assert analysis_state(db) == (0, 0, 0)
            print('analysis crash: (result, audit, done)=', analysis_state(db))
            db.execute('UPDATE rules SET revision=2, generation=2')
            db.execute('UPDATE rules SET revision=1, generation=3')
            db.execute('UPDATE jobs SET lease=2')
            db.execute('UPDATE case_state SET revision=2')
            db.execute('UPDATE evidence SET revision=2')
            fresh = (2, 2, 2, 3)
            stale = tuple(fresh[:i] + (1,) + fresh[i + 1:] for i in range(len(fresh)))
            stale_commits = [commit_analysis(db, basis) for basis in stale]
            assert stale_commits == [0, 0, 0, 0]
            assert commit_analysis(db, fresh) == 1
            assert commit_analysis(db, fresh) == 0
            assert analysis_state(db) == (1, 1, 1)
            print(f'stale lease/evidence/human/rule-rollback commits: {stale_commits}; fresh + duplicate: {analysis_state(db)}')

            assert child(path, 'idle-writer').returncode == 0
            lock_path = path.with_suffix('.lock')
            with lock_path.open('a') as lock:
                fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
                held = child(path, 'lock')
                assert held.returncode == 73, held.stderr
            assert child(path, 'lock').returncode == 0
            print('idle SQLite permits second writer; lifetime file lock denies second process and releases on close')
            db.close()


if len(sys.argv) == 1:
    run()
else:
    path = Path(sys.argv[1])
    op = sys.argv[2]
    if op == 'lock':
        with path.with_suffix('.lock').open('a') as lock:
            try:
                fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
            except BlockingIOError:
                sys.exit(73)
    else:
        db = connect(path)
        if op == 'idle-writer':
            db.execute('BEGIN IMMEDIATE')
            db.execute('ROLLBACK')
        elif op == 'analysis':
            commit_analysis(db, (1, 1, 1, 1), fail=True)
        else:
            apply_page(db, atomic=(op == 'atomic'), fail=True)
