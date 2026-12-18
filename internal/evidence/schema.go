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

// M2Schema adds the supporting text digest for Logical Email identity and
// per-revision attachment metadata. Attachment bytes are never stored.
const M2Schema = `
ALTER TABLE logical_emails ADD COLUMN text_digest TEXT NOT NULL DEFAULT '';
CREATE TABLE evidence_attachments (
  id TEXT PRIMARY KEY, revision_id TEXT NOT NULL REFERENCES evidence_revisions(id), source_attachment_id TEXT NOT NULL COLLATE BINARY,
  name TEXT NOT NULL, content_type TEXT NOT NULL, size_bytes INTEGER NOT NULL, is_inline INTEGER NOT NULL,
  UNIQUE(revision_id,source_attachment_id)
);
CREATE TRIGGER evidence_attachments_no_update BEFORE UPDATE ON evidence_attachments BEGIN SELECT RAISE(ABORT, 'immutable attachment metadata'); END;
CREATE TRIGGER evidence_attachments_no_delete BEFORE DELETE ON evidence_attachments BEGIN SELECT RAISE(ABORT, 'immutable attachment metadata'); END;
CREATE TABLE evidence_attachment_reads (
  seq INTEGER PRIMARY KEY, attachment_id TEXT NOT NULL REFERENCES evidence_attachments(id), actor TEXT NOT NULL,
  outcome TEXT NOT NULL, size_bytes INTEGER NOT NULL, recorded_at TEXT NOT NULL
);
CREATE TRIGGER evidence_attachment_reads_no_update BEFORE UPDATE ON evidence_attachment_reads BEGIN SELECT RAISE(ABORT, 'immutable attachment read'); END;
CREATE TRIGGER evidence_attachment_reads_no_delete BEFORE DELETE ON evidence_attachment_reads BEGIN SELECT RAISE(ABORT, 'immutable attachment read'); END;
`
