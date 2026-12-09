-- Throwaway: can an append-only round log + scope history answer
-- "was the selected folder set fully observed over event-time [t1,t2], as known at K"?
-- and can a "current checkpoint row only" schema answer it? (no: see last query)
CREATE TABLE scope_version(folder TEXT, boundary_start TEXT, effective_at TEXT, ended_at TEXT);
CREATE TABLE sync_round(folder TEXT, kind TEXT, started_at TEXT, completed_at TEXT, outcome TEXT);
CREATE TABLE gap(folder TEXT, from_t TEXT, to_t TEXT, opened_at TEXT, closed_at TEXT, reason TEXT);
CREATE TABLE checkpoint_only(folder TEXT PRIMARY KEY, last_completed_at TEXT); -- the "minimal M1" alternative

INSERT INTO scope_version VALUES
 ('Inbox','2026-12-01T00:00','2026-12-01T08:00',NULL),
 ('Sent' ,'2026-12-01T00:00','2026-12-01T08:00',NULL),
 ('DL-Support','2026-12-01T00:00','2026-12-08T09:00',NULL);        -- folder added later (scope change)
INSERT INTO sync_round VALUES
 ('Inbox','delta','2026-12-07T11:55','2026-12-07T11:56','ok'),
 ('Sent' ,'delta','2026-12-07T11:55','2026-12-07T11:56','ok'),
 -- laptop asleep 12:00 -> next day 08:00
 ('Inbox','delta','2026-12-08T08:00','2026-12-08T08:01','410'),     -- token expired
 ('Sent' ,'delta','2026-12-08T08:00','2026-12-08T08:01','ok'),
 ('Inbox','baseline','2026-12-08T08:02','2026-12-08T08:10','ok'),
 ('Inbox','reconcile','2026-12-08T08:15','2026-12-08T08:20','ok'),
 ('DL-Support','baseline','2026-12-08T09:00','2026-12-08T09:05','ok'),
 ('Inbox','delta','2026-12-08T09:25','2026-12-08T09:26','ok'),
 ('Sent','delta','2026-12-08T09:25','2026-12-08T09:26','ok');
INSERT INTO gap VALUES ('Inbox','2026-12-07T11:55','2026-12-08T08:02','2026-12-08T08:01','2026-12-08T08:20','410-rebaseline');
INSERT INTO checkpoint_only VALUES ('Inbox','2026-12-08T09:26'),('Sent','2026-12-08T09:26'),('DL-Support','2026-12-08T09:05');

.mode column
.headers on
-- the query: interval = case anchor 12-07 09:00 .. first-response due 12-07 13:00
WITH ask(k) AS (VALUES ('2026-12-07T13:05'),('2026-12-08T08:05'),('2026-12-08T08:30'),('2026-12-08T09:30')),
iv(t1,t2) AS (VALUES ('2026-12-07T09:00','2026-12-07T13:00')),
per AS (
 SELECT a.k, s.folder,
  CASE
   WHEN iv.t1 < s.boundary_start THEN 'outside-boundary'
   WHEN EXISTS(SELECT 1 FROM gap g WHERE g.folder=s.folder AND g.opened_at<=a.k AND (g.closed_at IS NULL OR g.closed_at>a.k) AND g.from_t<iv.t2 AND iv.t1<g.to_t) THEN 'gap'
   WHEN COALESCE((SELECT MAX(r.started_at) FROM sync_round r WHERE r.folder=s.folder AND r.outcome='ok' AND r.completed_at<=a.k),'') < iv.t2 THEN 'sync-behind'
   ELSE 'observed' END AS st
 FROM ask a, iv, scope_version s WHERE s.effective_at<=a.k AND (s.ended_at IS NULL OR s.ended_at>a.k))
SELECT k AS known_at, group_concat(folder||'='||st, '  ') AS per_folder,
  CASE WHEN SUM(st<>'observed')=0 THEN 'OBSERVED' ELSE 'NOT-DECIDABLE' END AS answer,
  COUNT(*) AS folders_in_scope
FROM per GROUP BY k ORDER BY k;

SELECT '--- checkpoint-only schema: what can it say about K=2026-12-08T08:05?' AS note;
SELECT * FROM checkpoint_only;
