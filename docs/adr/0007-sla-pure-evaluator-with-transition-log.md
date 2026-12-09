# SLA is a pure evaluator over per-case timelines, with an append-only obligation-transition log

`sla` evaluates each Mail Case on its own timeline. The Case module projects that timeline into a narrow type owned by `sla`, and merge, split and undo are events. Evaluation also takes a policy version with its calendar, sync coverage as data, and both the effective time and the knowledge time. Unioning the histories of merged cases was shown to erase and invent breaches.

The evaluator's conclusions are persisted as an append-only obligation-transition log, with obligation IDs derived from the anchoring event. Without it, fixing an evaluator bug would silently rewrite historical breaches, against R08 and T16 Q49. Reminders are a table plus a ticker inside `sla`, not a module.

Evidence: [architecture council](https://github.com/cyljacky02/fumeki/issues/19) (panel reports on branch `arch-council`, arch-time-coverage/).
