package mailsync

const Schema = `
CREATE TABLE mail_scope_versions (
  seq INTEGER PRIMARY KEY, id TEXT NOT NULL UNIQUE, tenant_id TEXT NOT NULL, mailbox_id TEXT NOT NULL,
  folder_ids TEXT NOT NULL, days INTEGER NOT NULL, recorded_at TEXT NOT NULL
);
CREATE TRIGGER mail_scope_versions_no_update BEFORE UPDATE ON mail_scope_versions BEGIN SELECT RAISE(ABORT, 'immutable mail scope version'); END;
CREATE TRIGGER mail_scope_versions_no_delete BEFORE DELETE ON mail_scope_versions BEGIN SELECT RAISE(ABORT, 'immutable mail scope version'); END;
CREATE TABLE mail_intake_rounds (
  seq INTEGER PRIMARY KEY, id TEXT NOT NULL UNIQUE, scope_id TEXT NOT NULL REFERENCES mail_scope_versions(id),
  window_start TEXT NOT NULL, window_end TEXT NOT NULL
);
CREATE TRIGGER mail_intake_rounds_no_update BEFORE UPDATE ON mail_intake_rounds BEGIN SELECT RAISE(ABORT, 'immutable intake round'); END;
CREATE TRIGGER mail_intake_rounds_no_delete BEFORE DELETE ON mail_intake_rounds BEGIN SELECT RAISE(ABORT, 'immutable intake round'); END;
CREATE TABLE mail_intake_events (
  seq INTEGER PRIMARY KEY, round_id TEXT NOT NULL REFERENCES mail_intake_rounds(id), state TEXT NOT NULL,
  reason TEXT NOT NULL DEFAULT '', recorded_at TEXT NOT NULL, retry_at TEXT NOT NULL DEFAULT ''
);
CREATE INDEX mail_intake_events_round ON mail_intake_events(round_id,seq DESC);
CREATE TRIGGER mail_intake_events_no_update BEFORE UPDATE ON mail_intake_events BEGIN SELECT RAISE(ABORT, 'immutable intake event'); END;
CREATE TRIGGER mail_intake_events_no_delete BEFORE DELETE ON mail_intake_events BEGIN SELECT RAISE(ABORT, 'immutable intake event'); END;
CREATE TABLE mail_folder_progress (
  round_id TEXT NOT NULL REFERENCES mail_intake_rounds(id), folder_id TEXT NOT NULL COLLATE BINARY,
  next_link TEXT NOT NULL DEFAULT '', generation INTEGER NOT NULL DEFAULT 0,
  done INTEGER NOT NULL DEFAULT 0, pages INTEGER NOT NULL DEFAULT 0, items INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY(round_id,folder_id)
);
CREATE TABLE mailbox_items (
  id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL, mailbox_id TEXT NOT NULL, immutable_id TEXT NOT NULL COLLATE BINARY,
  fingerprint TEXT NOT NULL, change_key TEXT NOT NULL, subject TEXT NOT NULL, sender TEXT NOT NULL,
  internet_message_id TEXT NOT NULL, web_link TEXT NOT NULL, sent_at TEXT NOT NULL, received_at TEXT NOT NULL,
  candidate INTEGER NOT NULL, reason TEXT NOT NULL, first_seen_at TEXT NOT NULL, last_seen_at TEXT NOT NULL,
  UNIQUE(tenant_id,mailbox_id,immutable_id)
);
CREATE INDEX mailbox_items_recent ON mailbox_items(last_seen_at DESC, id);
CREATE TABLE mail_folder_memberships (
  item_id TEXT NOT NULL REFERENCES mailbox_items(id), folder_id TEXT NOT NULL COLLATE BINARY,
  first_seen_at TEXT NOT NULL, last_seen_at TEXT NOT NULL, last_round_id TEXT NOT NULL REFERENCES mail_intake_rounds(id),
  PRIMARY KEY(item_id,folder_id)
);
`
