# MailSync owns Mailbox Items; Evidence owns Logical Emails

MailSync owns:

- the Graph gateway;
- Mailbox Item rows (tenant + mailbox + case-sensitive immutable ID) and folder membership;
- per-folder checkpoints with a generation counter, plus append-only sync rounds and scope versions;
- gaps and reconciliation;
- the `SyncCoverage(source, interval, knownAt)` query.

A page transaction holds only MailSync rows, enqueued jobs and the next checkpoint.

Evidence owns:

- Logical Email dedup;
- content, headers, attachments and sanitisation;
- provenance and as-of reads.

Idempotent jobs keyed by (item, fingerprint) update Evidence.

## Considered Options

- **Merge Evidence into MailSync.** Rejected: Evidence has six or more readers unrelated to sync (Decision, Case links, UI, SLA, Evaluation, audited body reads) and writers unrelated to sync, so the merged interface would be wide.

Sync coverage is necessary but not sufficient to decide an SLA breach. Determinability is composed where the SLA timeline is built.

Evidence: [architecture council](https://github.com/cyljacky02/fumeki/issues/19) (panel reports on branch `arch-council`, arch-external-seams/, arch-time-coverage/).
