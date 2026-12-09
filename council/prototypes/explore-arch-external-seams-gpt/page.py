import os
import sqlite3
import subprocess
import sys
from pathlib import Path

DB = Path(__file__).parent / "page.sqlite"


def connect():
    connection = sqlite3.connect(DB, isolation_level=None)
    connection.execute("PRAGMA foreign_keys=ON")
    return connection


def evidence_write(connection, digest):
    connection.execute("INSERT OR IGNORE INTO evidence VALUES (?)", (digest,))


def jobs_write(connection, digest):
    connection.execute("INSERT OR IGNORE INTO job VALUES (?)", (digest,))


def cursor_write(connection, cursor, generation):
    return connection.execute(
        "UPDATE checkpoint SET cursor = ? WHERE generation = ?", (cursor, generation)
    ).rowcount == 1


def commit_page(connection, digest, cursor, crash=False, generation=0):
    connection.execute("BEGIN IMMEDIATE")
    evidence_write(connection, digest)
    jobs_write(connection, digest)
    if not cursor_write(connection, cursor, generation):
        connection.execute("ROLLBACK")
        return False
    if crash:
        os._exit(37)
    connection.execute("COMMIT")
    return True


def read_page():
    with connect() as connection:
        return connection.execute("SELECT (SELECT count(*) FROM evidence), (SELECT count(*) FROM job), cursor FROM checkpoint").fetchone()


if len(sys.argv) > 1:
    commit_page(connect(), "revision1", "next", crash=True)
else:
    for filename in [DB, DB.with_name(DB.name + "-shm"), DB.with_name(DB.name + "-wal")]:
        filename.unlink(missing_ok=True)
    with connect() as connection:
        connection.executescript("""
            PRAGMA journal_mode=WAL;
            CREATE TABLE evidence(digest TEXT PRIMARY KEY);
            CREATE TABLE job(digest TEXT PRIMARY KEY REFERENCES evidence(digest));
            CREATE TABLE checkpoint(cursor TEXT NOT NULL, generation INTEGER NOT NULL);
            INSERT INTO checkpoint VALUES ('start', 0);
        """)
    child = subprocess.run([sys.executable, __file__, "crash"])
    assert child.returncode == 37
    assert read_page() == (0, 0, "start")
    print("after process death, reopened DB:", read_page())
    with connect() as connection:
        commit_page(connection, "revision1", "next")
        commit_page(connection, "revision1", "next")
    assert read_page() == (1, 1, "next")
    print("after commit + replay, reopened DB:", read_page())
    with connect() as connection:
        connection.execute("UPDATE checkpoint SET cursor='rebaseline', generation=generation+1")
        assert not commit_page(connection, "stale revision", "stale cursor")
    assert read_page() == (1, 1, "rebaseline")
    print("after stale writer attempt, reopened DB:", read_page())
