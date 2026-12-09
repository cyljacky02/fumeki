.bail on
.headers on
.mode column
CREATE TABLE scenario(world TEXT PRIMARY KEY, local_scan TEXT NOT NULL, process TEXT NOT NULL, ready INT NOT NULL, admitted INT NOT NULL, sent INT, arrived INT);
-- Admitted means the case workflow has evidenced that every qualifying copy
-- would be captured by this source. This assumption is only a counterfactual.
INSERT INTO scenario VALUES
  ('01_closed_path_no_reply', 'Inbox+Sent', 'complete', 1, 1, NULL, NULL),
  ('02_colleague_private',    'Inbox+Sent', 'complete', 1, 0, 12,   NULL),
  ('03_routed_to_unselected', 'Inbox+Sent', 'complete', 1, 0, 12,   NULL),
  ('04_unprocessed_copy',     'Inbox+Sent', 'complete', 0, 1, 12,   12),
  ('05_delayed_delivery',     'Inbox+Sent', 'complete', 1, 1, 12,   15);
WITH check_at(as_of,due) AS (VALUES(14,13),(16,13))
SELECT as_of, world, local_scan, process AS scan_result,
       CASE WHEN process='complete' THEN 'breach' END AS folder_only,
       CASE
         WHEN ready=1 AND sent<=due AND arrived<=as_of THEN 'satisfied'
         WHEN ready=0 OR admitted=0 OR (sent<=due AND arrived>as_of) THEN 'unknown'
         ELSE 'breach'
       END AS counterexample_oracle
FROM scenario CROSS JOIN check_at
ORDER BY as_of, world;

-- Same observable rows at cutoff 14 for worlds 1 and 5. The oracle above can
-- see the delay because the full scenario is known. The application cannot.
SELECT count(*) AS distinct_observable_inputs
FROM (SELECT DISTINCT local_scan, process, ready, admitted,
             CASE WHEN arrived<=14 THEN sent END AS observed_sent
      FROM scenario WHERE world IN ('01_closed_path_no_reply','05_delayed_delivery'));

CREATE TABLE coverage_revision(folder TEXT, begin INT, end INT, recorded INT, state TEXT, PRIMARY KEY(folder, begin, end, recorded));
INSERT INTO coverage_revision VALUES
  ('Inbox', 9, 11, 11, 'observed'),
  ('Inbox',11, 13, 13, 'gap'),
  ('Inbox',13, 15, 15, 'observed'),
  ('Sent',  9, 13, 13, 'outside'),
  ('Sent', 13, 15, 15, 'observed');
-- Rebaseline plus successful current-ID reconciliation. No revision asserts
-- completeness for changes in the old gap or broadens the old Sent scope.
WITH cutoff(known_at) AS (VALUES(13),(15))
SELECT known_at,folder,begin,end,state
FROM coverage_revision CROSS JOIN cutoff
WHERE end<=13 AND recorded<=known_at
ORDER BY known_at,folder,begin;

-- Same merged case and linked evidence IDs. The assignments of original
-- evidence to independent issues distinguish which obligation was met.
WITH allocations(world, survivor, incoming, reply, incoming_issue, reply_issue) AS (
  VALUES ('aligned','M','i47','r47','A','A'), ('different','M','i47','r47','A','B')
)
SELECT (SELECT count(*) FROM (SELECT DISTINCT survivor,incoming,reply FROM allocations)) AS unqualified_histories,
       (SELECT count(DISTINCT incoming_issue=reply_issue) FROM allocations) AS satisfaction_outcomes;
