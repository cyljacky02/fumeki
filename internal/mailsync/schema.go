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

// SyncSchema (M2) adds per-folder Sync Checkpoints, round kinds, folder
// membership lifecycle, Sync Gaps and operator sync settings.
const SyncSchema = `
ALTER TABLE mail_intake_rounds ADD COLUMN kind TEXT NOT NULL DEFAULT 'poll';
ALTER TABLE mail_intake_rounds ADD COLUMN trigger TEXT NOT NULL DEFAULT 'manual';
ALTER TABLE mail_intake_rounds ADD COLUMN cutoff_at TEXT NOT NULL DEFAULT '';
CREATE INDEX mail_intake_rounds_kind ON mail_intake_rounds(scope_id,kind,seq DESC);
ALTER TABLE mail_folder_progress ADD COLUMN baseline INTEGER NOT NULL DEFAULT 0;
ALTER TABLE mail_folder_progress ADD COLUMN state TEXT NOT NULL DEFAULT '';
ALTER TABLE mail_folder_progress ADD COLUMN reason TEXT NOT NULL DEFAULT '';
ALTER TABLE mail_folder_progress ADD COLUMN completed_at TEXT NOT NULL DEFAULT '';
ALTER TABLE mail_folder_progress ADD COLUMN added INTEGER NOT NULL DEFAULT 0;
ALTER TABLE mail_folder_progress ADD COLUMN updated INTEGER NOT NULL DEFAULT 0;
ALTER TABLE mail_folder_progress ADD COLUMN removed INTEGER NOT NULL DEFAULT 0;
ALTER TABLE mail_folder_progress ADD COLUMN missing INTEGER NOT NULL DEFAULT 0;
ALTER TABLE mail_folder_progress ADD COLUMN unresolved INTEGER NOT NULL DEFAULT 0;
ALTER TABLE mail_folder_progress ADD COLUMN matched INTEGER NOT NULL DEFAULT 0;
CREATE TABLE mail_sync_checkpoints (
  scope_id TEXT NOT NULL REFERENCES mail_scope_versions(id), folder_id TEXT NOT NULL COLLATE BINARY,
  generation INTEGER NOT NULL DEFAULT 1, sync_mode TEXT NOT NULL, cursor TEXT NOT NULL DEFAULT '',
  baseline_established_at TEXT NOT NULL DEFAULT '', baseline_window_start TEXT NOT NULL DEFAULT '',
  last_complete_at TEXT NOT NULL DEFAULT '', last_window_end TEXT NOT NULL DEFAULT '',
  state TEXT NOT NULL DEFAULT 'baseline_pending', reason TEXT NOT NULL DEFAULT '', retry_at TEXT NOT NULL DEFAULT '',
  PRIMARY KEY(scope_id,folder_id)
);
ALTER TABLE mailbox_items ADD COLUMN business_digest TEXT NOT NULL DEFAULT '';
ALTER TABLE mailbox_items ADD COLUMN has_attachments INTEGER NOT NULL DEFAULT 0;
CREATE INDEX mailbox_items_message_id ON mailbox_items(tenant_id,mailbox_id,internet_message_id);
ALTER TABLE mail_folder_memberships ADD COLUMN removed_at TEXT NOT NULL DEFAULT '';
ALTER TABLE mail_folder_memberships ADD COLUMN window_state TEXT NOT NULL DEFAULT 'in_window';
CREATE INDEX mail_folder_memberships_folder ON mail_folder_memberships(folder_id,removed_at);
CREATE TABLE mail_source_id_history (
  seq INTEGER PRIMARY KEY, item_id TEXT NOT NULL REFERENCES mailbox_items(id), previous_id TEXT NOT NULL COLLATE BINARY,
  current_id TEXT NOT NULL COLLATE BINARY, folder_id TEXT NOT NULL, rule TEXT NOT NULL, round_id TEXT NOT NULL, recorded_at TEXT NOT NULL
);
CREATE TRIGGER mail_source_id_history_no_update BEFORE UPDATE ON mail_source_id_history BEGIN SELECT RAISE(ABORT, 'immutable source ID history'); END;
CREATE TRIGGER mail_source_id_history_no_delete BEFORE DELETE ON mail_source_id_history BEGIN SELECT RAISE(ABORT, 'immutable source ID history'); END;
CREATE TABLE mail_sync_gaps (
  seq INTEGER PRIMARY KEY, id TEXT NOT NULL UNIQUE, tenant_id TEXT NOT NULL, mailbox_id TEXT NOT NULL,
  scope_id TEXT NOT NULL, folder_id TEXT NOT NULL COLLATE BINARY, kind TEXT NOT NULL,
  interval_start TEXT NOT NULL, interval_end TEXT NOT NULL, opened_at TEXT NOT NULL,
  round_id TEXT NOT NULL DEFAULT '', detail TEXT NOT NULL DEFAULT ''
);
CREATE INDEX mail_sync_gaps_folder ON mail_sync_gaps(folder_id,kind);
CREATE TRIGGER mail_sync_gaps_no_update BEFORE UPDATE ON mail_sync_gaps BEGIN SELECT RAISE(ABORT, 'immutable sync gap'); END;
CREATE TRIGGER mail_sync_gaps_no_delete BEFORE DELETE ON mail_sync_gaps BEGIN SELECT RAISE(ABORT, 'immutable sync gap'); END;
CREATE TABLE mail_sync_gap_resolutions (
  gap_id TEXT PRIMARY KEY REFERENCES mail_sync_gaps(id), resolved_at TEXT NOT NULL,
  resolution_round_id TEXT NOT NULL, detail TEXT NOT NULL DEFAULT ''
);
CREATE TRIGGER mail_sync_gap_resolutions_no_update BEFORE UPDATE ON mail_sync_gap_resolutions BEGIN SELECT RAISE(ABORT, 'immutable gap resolution'); END;
CREATE TRIGGER mail_sync_gap_resolutions_no_delete BEFORE DELETE ON mail_sync_gap_resolutions BEGIN SELECT RAISE(ABORT, 'immutable gap resolution'); END;
CREATE TABLE mail_sync_settings (
  id INTEGER PRIMARY KEY CHECK(id=1), poll_seconds INTEGER NOT NULL, reconcile_seconds INTEGER NOT NULL,
  overlap_seconds INTEGER NOT NULL, offline_seconds INTEGER NOT NULL, updated_at TEXT NOT NULL
);
INSERT INTO mail_sync_settings VALUES (1,300,86400,600,1800,'');
CREATE TABLE mail_reconcile_seen (
  round_id TEXT NOT NULL REFERENCES mail_intake_rounds(id), folder_id TEXT NOT NULL COLLATE BINARY,
  source_id TEXT NOT NULL COLLATE BINARY, PRIMARY KEY(round_id,folder_id,source_id)
);
`

// BoundarySchema (M2 review) adds per-folder retry state inside a round and
// the per-folder event-time policy of each scope version (Q70: Inbox and
// custom folders by received time, Sent Items by sent time).
const BoundarySchema = `
ALTER TABLE mail_folder_progress ADD COLUMN retry_at TEXT NOT NULL DEFAULT '';
ALTER TABLE mail_folder_progress ADD COLUMN attempts INTEGER NOT NULL DEFAULT 0;
ALTER TABLE mailbox_items ADD COLUMN source_created_at TEXT NOT NULL DEFAULT '';
CREATE TABLE mail_scope_folder_policy (
  scope_id TEXT NOT NULL REFERENCES mail_scope_versions(id), folder_id TEXT NOT NULL COLLATE BINARY,
  event_field TEXT NOT NULL CHECK(event_field IN ('received','sent')), recorded_at TEXT NOT NULL,
  PRIMARY KEY(scope_id,folder_id)
);
CREATE TRIGGER mail_scope_folder_policy_no_update BEFORE UPDATE ON mail_scope_folder_policy BEGIN SELECT RAISE(ABORT, 'immutable folder policy'); END;
CREATE TRIGGER mail_scope_folder_policy_no_delete BEFORE DELETE ON mail_scope_folder_policy BEGIN SELECT RAISE(ABORT, 'immutable folder policy'); END;
`
