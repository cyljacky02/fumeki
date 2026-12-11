package cases

// Schema is the M1 case-ledger migration. Histories refer to immutable evidence
// by revision and to the Decision Basis by ID across vertical boundaries.
const Schema = `
CREATE TABLE mail_cases (
    id TEXT PRIMARY KEY,
    commit_sequence INTEGER NOT NULL,
    projection_json TEXT NOT NULL
);
CREATE TABLE case_operations (
    id INTEGER PRIMARY KEY,
    case_id TEXT NOT NULL REFERENCES mail_cases(id),
    actor_id TEXT NOT NULL,
    source TEXT NOT NULL CHECK (source IN ('human', 'ai', 'rule')),
    kind TEXT NOT NULL,
    idempotency_key TEXT NOT NULL,
    request_hash TEXT NOT NULL,
    reason TEXT NOT NULL,
    decision_basis_id TEXT,
    proposal_id TEXT,
    review_operation_id INTEGER REFERENCES case_operations(id),
    evidence_refs_json TEXT NOT NULL,
    before_json TEXT NOT NULL,
    after_json TEXT NOT NULL,
    details_json TEXT NOT NULL,
    event_time TEXT NOT NULL,
    recorded_at TEXT NOT NULL,
    commit_sequence INTEGER NOT NULL UNIQUE,
    registry_revision INTEGER,
    prompt_version TEXT,
    schema_version TEXT,
    ruleset_version TEXT,
    policy_version TEXT,
    activation_generation INTEGER NOT NULL DEFAULT 0,
    UNIQUE (actor_id, idempotency_key)
);
CREATE INDEX case_operations_case ON case_operations(case_id, id);
CREATE TABLE case_command_keys (
    actor_id TEXT NOT NULL,
    idempotency_key TEXT NOT NULL,
    request_hash TEXT NOT NULL,
    operation_id INTEGER NOT NULL REFERENCES case_operations(id),
    PRIMARY KEY (actor_id, idempotency_key)
);
CREATE TABLE case_proposal_applications (
    decision_basis_id TEXT NOT NULL,
    issue_index INTEGER NOT NULL CHECK (issue_index >= 0),
    operation_id INTEGER NOT NULL REFERENCES case_operations(id),
    request_hash TEXT NOT NULL,
    PRIMARY KEY (decision_basis_id, issue_index)
);
CREATE TABLE case_events (
    id INTEGER PRIMARY KEY,
    operation_id INTEGER NOT NULL REFERENCES case_operations(id),
    case_id TEXT NOT NULL REFERENCES mail_cases(id),
    aspect TEXT NOT NULL,
    event_time TEXT NOT NULL,
    recorded_at TEXT NOT NULL,
    commit_sequence INTEGER NOT NULL,
    registry_revision INTEGER,
    prompt_version TEXT,
    schema_version TEXT,
    ruleset_version TEXT,
    policy_version TEXT,
    activation_generation INTEGER NOT NULL DEFAULT 0,
    details_json TEXT NOT NULL
);
CREATE INDEX case_events_case ON case_events(case_id, id);
CREATE TABLE case_email_link_history (
    id INTEGER PRIMARY KEY,
    operation_id INTEGER NOT NULL REFERENCES case_operations(id),
    case_id TEXT NOT NULL REFERENCES mail_cases(id),
    mail_id TEXT NOT NULL,
    role TEXT NOT NULL CHECK (role IN ('evidence', 'reply')),
    state TEXT NOT NULL CHECK (state IN ('pending', 'confirmed', 'rejected')),
    source TEXT NOT NULL CHECK (source IN ('human', 'ai', 'rule')),
    confirmed INTEGER NOT NULL CHECK (confirmed IN (0, 1)),
    provisional INTEGER NOT NULL DEFAULT 0 CHECK (provisional IN (0, 1)),
    event_time TEXT NOT NULL,
    recorded_at TEXT NOT NULL,
    commit_sequence INTEGER NOT NULL,
    details_json TEXT NOT NULL,
    UNIQUE (case_id, id)
);
CREATE INDEX case_email_link_case ON case_email_link_history(case_id, id);
CREATE TABLE case_email_links (
    case_id TEXT NOT NULL REFERENCES mail_cases(id),
    mail_id TEXT NOT NULL,
    role TEXT NOT NULL,
    history_id INTEGER NOT NULL,
    PRIMARY KEY (case_id, mail_id, role),
    FOREIGN KEY (case_id, history_id) REFERENCES case_email_link_history(case_id, id)
);
CREATE TABLE case_human_corrections (
    operation_id INTEGER PRIMARY KEY REFERENCES case_operations(id),
    case_id TEXT NOT NULL REFERENCES mail_cases(id),
    details_json TEXT NOT NULL
);
CREATE TABLE case_verified_annotations (
    operation_id INTEGER PRIMARY KEY REFERENCES case_operations(id),
    case_id TEXT NOT NULL REFERENCES mail_cases(id),
    review_operation_id INTEGER NOT NULL UNIQUE REFERENCES case_operations(id),
    details_json TEXT NOT NULL
);
CREATE TRIGGER case_operations_no_update BEFORE UPDATE ON case_operations
BEGIN SELECT RAISE(ABORT, 'case operations are immutable'); END;
CREATE TRIGGER case_operations_no_delete BEFORE DELETE ON case_operations
BEGIN SELECT RAISE(ABORT, 'case operations are immutable'); END;
CREATE TRIGGER case_events_no_update BEFORE UPDATE ON case_events
BEGIN SELECT RAISE(ABORT, 'case events are immutable'); END;
CREATE TRIGGER case_events_no_delete BEFORE DELETE ON case_events
BEGIN SELECT RAISE(ABORT, 'case events are immutable'); END;
CREATE TRIGGER case_link_history_no_update BEFORE UPDATE ON case_email_link_history
BEGIN SELECT RAISE(ABORT, 'case email link history is immutable'); END;
CREATE TRIGGER case_link_history_no_delete BEFORE DELETE ON case_email_link_history
BEGIN SELECT RAISE(ABORT, 'case email link history is immutable'); END;
CREATE TRIGGER case_corrections_no_update BEFORE UPDATE ON case_human_corrections
BEGIN SELECT RAISE(ABORT, 'case corrections are immutable'); END;
CREATE TRIGGER case_corrections_no_delete BEFORE DELETE ON case_human_corrections
BEGIN SELECT RAISE(ABORT, 'case corrections are immutable'); END;
CREATE TRIGGER case_annotations_no_update BEFORE UPDATE ON case_verified_annotations
BEGIN SELECT RAISE(ABORT, 'case annotations are immutable'); END;
CREATE TRIGGER case_annotations_no_delete BEFORE DELETE ON case_verified_annotations
BEGIN SELECT RAISE(ABORT, 'case annotations are immutable'); END;
`
