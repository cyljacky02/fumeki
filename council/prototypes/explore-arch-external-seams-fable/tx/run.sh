#!/bin/sh
# Experiment E2: one sync page = item rows + folder membership + job rows + next checkpoint in ONE SQLite transaction.
# A per-connection TEMP trigger aborts the page at a chosen statement. No Go seam and no module cut is involved:
# the "single place to inject an abort" is the transaction itself.
set -e
cd "$(dirname "$0")"
rm -f t.db
sqlite3 t.db <<'SQL'
PRAGMA journal_mode=WAL; PRAGMA foreign_keys=ON;
CREATE TABLE mailbox_item(mailbox TEXT, immutable_id TEXT, change_key TEXT, PRIMARY KEY(mailbox, immutable_id));
CREATE TABLE folder_membership(mailbox TEXT, immutable_id TEXT, folder_id TEXT, removed_at TEXT,
  PRIMARY KEY(mailbox, immutable_id, folder_id));
CREATE TABLE job(idem_key TEXT PRIMARY KEY, kind TEXT, state TEXT DEFAULT 'queued');
CREATE TABLE checkpoint(mailbox TEXT, folder_id TEXT, next_link TEXT, pages INT DEFAULT 0, PRIMARY KEY(mailbox, folder_id));
INSERT INTO checkpoint VALUES('me','inbox','PAGE1',0);
SQL

page() { # $1 = sql prefix (fault setup, same connection), $2 = label
sqlite3 -bail t.db <<SQL 2>&1 || true
PRAGMA foreign_keys=ON;
$1
BEGIN IMMEDIATE;
INSERT INTO mailbox_item VALUES('me','AAkALg-Ab','ck1') ON CONFLICT DO UPDATE SET change_key=excluded.change_key;
INSERT INTO mailbox_item VALUES('me','AAkALg-AB','ck1') ON CONFLICT DO UPDATE SET change_key=excluded.change_key;
INSERT INTO folder_membership VALUES('me','AAkALg-Ab','inbox',NULL) ON CONFLICT DO NOTHING;
INSERT INTO folder_membership VALUES('me','AAkALg-AB','inbox',NULL) ON CONFLICT DO NOTHING;
INSERT INTO job VALUES('fetch:me:AAkALg-Ab:ck1','content_fetch','queued') ON CONFLICT DO NOTHING;
INSERT INTO job VALUES('fetch:me:AAkALg-AB:ck1','content_fetch','queued') ON CONFLICT DO NOTHING;
UPDATE checkpoint SET next_link='PAGE2', pages=pages+1 WHERE mailbox='me' AND folder_id='inbox' AND next_link='PAGE1';
COMMIT;
SQL
echo "[$2] items=$(sqlite3 t.db 'select count(*) from mailbox_item') memberships=$(sqlite3 t.db 'select count(*) from folder_membership') jobs=$(sqlite3 t.db 'select count(*) from job') checkpoint=$(sqlite3 t.db "select next_link||'/pages='||pages from checkpoint")"
}

page "CREATE TEMP TRIGGER inject BEFORE INSERT ON job BEGIN SELECT RAISE(ABORT,'injected abort before job insert'); END;" "abort injected at job insert "
page "CREATE TEMP TRIGGER inject BEFORE UPDATE ON checkpoint BEGIN SELECT RAISE(ABORT,'injected abort before checkpoint'); END;" "abort injected at checkpoint "
page "" "clean run                    "
page "" "replay of same page (PAGE1)  "
echo "case-sensitive ids kept apart: $(sqlite3 t.db "select group_concat(immutable_id) from mailbox_item")"
