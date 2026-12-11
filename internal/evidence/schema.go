package evidence

const HeaderSchema = `
CREATE TABLE evidence_observed_reply_headers (
 item_id TEXT NOT NULL REFERENCES mailbox_items(id), fingerprint TEXT NOT NULL,
 header TEXT NOT NULL, ordinal INTEGER NOT NULL, message_id TEXT NOT NULL COLLATE BINARY,
 ref TEXT NOT NULL UNIQUE,
 PRIMARY KEY(item_id,fingerprint,header,message_id)
);
CREATE INDEX evidence_observed_reply_lookup ON evidence_observed_reply_headers(message_id);
CREATE TRIGGER evidence_observed_no_update BEFORE UPDATE ON evidence_observed_reply_headers BEGIN SELECT RAISE(ABORT, 'immutable observed header'); END;
CREATE TRIGGER evidence_observed_no_delete BEFORE DELETE ON evidence_observed_reply_headers BEGIN SELECT RAISE(ABORT, 'immutable observed header'); END;
`

const SubjectSchema = `ALTER TABLE evidence_revisions ADD COLUMN subject TEXT;`

const Schema = `
CREATE TABLE logical_emails (
  id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL, mailbox_id TEXT NOT NULL,
  message_id TEXT NOT NULL, consistency_key TEXT NOT NULL, identity_state TEXT NOT NULL,
  recorded_at TEXT NOT NULL
);
CREATE UNIQUE INDEX logical_emails_identity ON logical_emails(tenant_id,mailbox_id,message_id,consistency_key) WHERE message_id<>'';
CREATE TABLE evidence_revisions (
  id TEXT PRIMARY KEY, item_id TEXT NOT NULL REFERENCES mailbox_items(id),
  logical_email_id TEXT NOT NULL REFERENCES logical_emails(id), fingerprint TEXT NOT NULL,
  body_html TEXT NOT NULL, body_text TEXT NOT NULL, content_type TEXT NOT NULL, sanitizer_version TEXT NOT NULL,
  recorded_at TEXT NOT NULL, UNIQUE(item_id,fingerprint)
);
CREATE TRIGGER evidence_revisions_no_update BEFORE UPDATE ON evidence_revisions BEGIN SELECT RAISE(ABORT, 'immutable evidence revision'); END;
CREATE TRIGGER evidence_revisions_no_delete BEFORE DELETE ON evidence_revisions BEGIN SELECT RAISE(ABORT, 'immutable evidence revision'); END;
CREATE TABLE evidence_reply_headers (
  revision_id TEXT NOT NULL REFERENCES evidence_revisions(id), header TEXT NOT NULL,
  ordinal INTEGER NOT NULL, message_id TEXT NOT NULL COLLATE BINARY,
  PRIMARY KEY(revision_id,header,ordinal)
);
CREATE INDEX evidence_reply_headers_lookup ON evidence_reply_headers(message_id,revision_id);
CREATE TRIGGER evidence_reply_headers_no_update BEFORE UPDATE ON evidence_reply_headers BEGIN SELECT RAISE(ABORT, 'immutable evidence header'); END;
CREATE TRIGGER evidence_reply_headers_no_delete BEFORE DELETE ON evidence_reply_headers BEGIN SELECT RAISE(ABORT, 'immutable evidence header'); END;
CREATE TABLE evidence_pending (
  item_id TEXT NOT NULL REFERENCES mailbox_items(id), fingerprint TEXT NOT NULL,
  reason TEXT NOT NULL, recorded_at TEXT NOT NULL, PRIMARY KEY(item_id,fingerprint)
);
`
