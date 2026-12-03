-- name: GetScannableRoot :one
-- The root folder a scan is about to walk, with the format of the library it
-- lands in — ingest.Target needs both, and reading them in one statement is
-- what stops the two disagreeing about what kind of library this is.
--
-- The WHERE clause is the same predicate as ListScannableRoots and must stay
-- that way: a folder that is switched off is not walked. Returning no row is
-- the refusal.
SELECT root_folders.*, libraries.format AS library_format, libraries.name AS library_name
FROM root_folders
JOIN libraries ON libraries.id = root_folders.library_id
WHERE root_folders.id = sqlc.arg(root_folder_id)
  AND root_folders.enabled;

-- name: StartScan :one
-- THE CLAIM. This insert is the lock: scans_one_running_per_root rejects a
-- second running scan of the same root, so a unique violation here means "one
-- is already running" and not an internal error.
--
-- paths is NULL for the whole root, or the folders a targeted walk takes.
INSERT INTO scans (root_folder_id, library_id, requested_by_user_id, mode, paths)
VALUES (sqlc.arg(root_folder_id), sqlc.arg(library_id), sqlc.narg(requested_by_user_id),
        sqlc.arg(mode), sqlc.narg(paths)::text[])
RETURNING *;

-- name: UpdateScanProgress :exec
-- Counts only, while the scan is still running. Deliberately does not touch
-- state or finished_at: progress must never be able to finish a scan.
UPDATE scans
SET files_seen   = sqlc.arg(files_seen),
    directories  = sqlc.arg(directories),
    confirmed    = sqlc.arg(confirmed),
    needs_review = sqlc.arg(needs_review),
    skipped      = sqlc.arg(skipped),
    proposals    = sqlc.arg(proposals),
    rederived    = sqlc.arg(rederived),
    held_by_human = sqlc.arg(held_by_human),
    -- The heartbeat, and it is written HERE rather than on its own schedule
    -- because this is the one statement that fires while a scan is genuinely
    -- making progress. A separate ticker would keep beating for a walk that had
    -- wedged, which is the failure it exists to detect.
    heartbeat_at = now()
WHERE id = sqlc.arg(scan_id) AND state = 'running';

-- name: FinishScan :one
-- The one place a scan stops. finished_at is set here and nowhere else, so the
-- scans_finished_pairs CHECK cannot be violated by a caller that forgot it.
-- The walk's counts are written by UpdateScanProgress just before, so the
-- list of counters is kept in one statement.
UPDATE scans
SET state        = sqlc.arg(state),
    vanished     = sqlc.arg(vanished),
    errors       = sqlc.arg(errors),
    error        = sqlc.arg(error),
    finished_at  = now()
WHERE id = sqlc.arg(scan_id) AND state = 'running'
RETURNING *;

-- name: GetScan :one
SELECT sqlc.embed(scans), root_folders.path AS root_path, libraries.name AS library_name
FROM scans
JOIN root_folders ON root_folders.id = scans.root_folder_id
JOIN libraries ON libraries.id = scans.library_id
WHERE scans.id = sqlc.arg(scan_id);

-- name: ListRecentScans :many
-- The settings tail, newest first, across every library.
SELECT sqlc.embed(scans), root_folders.path AS root_path, libraries.name AS library_name
FROM scans
JOIN root_folders ON root_folders.id = scans.root_folder_id
JOIN libraries ON libraries.id = scans.library_id
ORDER BY scans.started_at DESC
LIMIT sqlc.arg(row_limit);

-- name: ListLatestScanPerRoot :many
-- One row per root folder: the scan running now, or the last one that ran.
--
-- DISTINCT ON rather than a correlated subquery — this backs a list of folders
-- and the subquery form is one query per row. Postgres reads it straight off
-- scans_by_library.
SELECT DISTINCT ON (scans.root_folder_id) scans.*
FROM scans
ORDER BY scans.root_folder_id, scans.started_at DESC;

-- name: FailStaleRunningScans :execrows
-- The startup sweep. A row left 'running' by a killed process is
-- indistinguishable from a live scan, and via scans_one_running_per_root it
-- blocks that root forever.
--
-- Failed rather than resumed: the walk kept no position, so there is nothing to
-- resume to. The operator scans again, and AlreadyKnown makes the second pass
-- cheap for everything already catalogued.
UPDATE scans
SET state = 'failed',
    error = 'The service stopped while this scan was running.',
    finished_at = now()
WHERE state = 'running';

-- name: CancelScan :one
-- Only a running scan can be cancelled; cancelling a finished one is a no-op
-- that returns no row, which the handler reports rather than pretending.
UPDATE scans
SET state = 'cancelled',
    error = 'Cancelled.',
    finished_at = now()
WHERE id = sqlc.arg(scan_id) AND state = 'running'
RETURNING *;

-- name: FailStalledScans :many
-- The reaper. A scan whose heartbeat has gone quiet is not running any more —
-- its process died, or the write that should have ended it failed.
--
-- Distinct from FailStaleRunningScans, which runs once at STARTUP and assumes
-- everything running belongs to the process that just died. This one runs while
-- the service is up, so it cannot assume that and uses the heartbeat instead.
--
-- Without it a row can only be cleared by restarting the app: a database blip
-- while the service stays up leaves the row claiming to run, and through
-- scans_one_running_per_root plus the concurrency cap that blocks scanning
-- entirely until somebody notices.
--
-- Returns the ids it failed, so a walk of one still alive in this process can
-- be stopped: the failed row frees the folder, and a fresh Scan would
-- otherwise walk it beside the old one.
UPDATE scans
SET state = 'failed',
    error = 'The scan stopped reporting and was assumed dead.',
    finished_at = now()
WHERE state = 'running' AND heartbeat_at < sqlc.arg(cutoff)
RETURNING id;

-- name: RootsDueForScan :many
-- THE SCHEDULER'S PREDICATE, and it is a predicate rather than a queue on
-- purpose: nothing is inserted ahead of time, so the answer
-- cannot go stale and a tick that dies leaves nothing to reap.
--
-- Due means: an enabled library root with NO succeeded scan since the cutoff.
-- Phrased as NOT EXISTS rather than as a join against the last scan time,
-- because that states the question directly and makes "never scanned at all"
-- fall out for free rather than needing a NULL case — and because sqlc cannot
-- parse a LATERAL alias, which is how the first version was written.
--
-- Deliberately `succeeded` only. A root whose scans keep failing stays due and
-- is retried, rather than being marked handled by an attempt that achieved
-- nothing.
SELECT root_folders.*
FROM root_folders
WHERE root_folders.enabled
  AND NOT EXISTS (
      SELECT 1 FROM scans
      WHERE scans.root_folder_id = root_folders.id
        AND is_whole_walk(scans.state, scans.paths)
        AND scans.started_at >= sqlc.arg(cutoff)
  )
ORDER BY root_folders.path;

-- name: RequestRescan :exec
-- Ask for a root to be walked, as a watermark rather than a queued job.
--
-- Idempotent by construction: asking twice writes the same kind of answer, and
-- there is no second row to deduplicate. A caller with work that makes the
-- walk necessary calls it in the SAME transaction as that work, so a request
-- can never outlive a rollback of the thing it was asking about.
--
-- The MODE travels with the watermark, and an incremental request never
-- downgrades a full rescan that is still waiting to run: an operator who asked
-- for every byte to be re-read, and then asked for a quick look while it waited,
-- gets the full walk they are owed. A request whose watermark has already been
-- satisfied is a fresh one, so its own mode stands.
UPDATE root_folders
SET rescan_requested_at = now(),
    rescan_mode = CASE
        WHEN sqlc.arg(mode)::text = 'full' THEN 'full'
        WHEN root_folders.rescan_mode = 'full' AND NOT EXISTS (
            SELECT 1 FROM scans
            WHERE scans.root_folder_id = root_folders.id
              AND is_whole_walk(scans.state, scans.paths)
              AND scans.started_at >= root_folders.rescan_requested_at
        ) THEN 'full'
        ELSE 'incremental' END
-- TABLE-QUALIFIED: the correlated subquery above puts scans.id in scope too,
-- and sqlc resolves the select list in one scope ("column reference id is
-- ambiguous").
WHERE root_folders.id = sqlc.arg(root_folder_id);

-- name: RootsWantingRescan :many
-- The OTHER HALF of the scheduler's predicate, and it is deliberately not
-- folded into RootsDueForScan.
--
-- Two questions, two queries: "overdue by the interval" is a schedule and is
-- skipped entirely when the operator sets the interval to zero, while "somebody
-- asked for this" must be honoured whatever the interval says. One query with a
-- nullable cutoff would have answered both and would have made disabling the
-- timer silently drop explicit requests.
--
-- Satisfied by a scan that STARTED at or after the request: a walk already
-- under way when the request landed may have passed the moved files before
-- they arrived, so it does not count.
SELECT root_folders.*
FROM root_folders
WHERE root_folders.enabled
  AND root_folders.rescan_requested_at IS NOT NULL
  AND NOT EXISTS (
      SELECT 1 FROM scans
      WHERE scans.root_folder_id = root_folders.id
        AND is_whole_walk(scans.state, scans.paths)
        AND scans.started_at >= root_folders.rescan_requested_at
  )
ORDER BY root_folders.path;

-- name: RequestScanOfFolder :exec
-- Ask for one folder of a root to be walked: what an import asks for,
-- since it knows exactly where it put the book. Asking again moves the request
-- forward, so a folder written to while its walk was under way is walked once
-- more.
INSERT INTO scan_targets (root_folder_id, path)
VALUES (sqlc.arg(root_folder_id), sqlc.arg(path))
ON CONFLICT (root_folder_id, path) DO UPDATE SET requested_at = now();

-- name: ListScanTargets :many
-- The folders waiting to be walked, per root, under the same predicate as
-- RootsWantingRescan: a paused or non-library root walks nothing.
SELECT scan_targets.root_folder_id,
       array_agg(scan_targets.path ORDER BY scan_targets.path)::text[] AS paths
FROM scan_targets
JOIN root_folders ON root_folders.id = scan_targets.root_folder_id
WHERE root_folders.enabled
GROUP BY scan_targets.root_folder_id;

-- name: ClearScanTargets :exec
-- Done with the folders a succeeded walk covered: all of them for a whole
-- walk (paths NULL), the ones it took for a targeted one. Only requests made
-- before the walk started: one made during it may have landed after the walk
-- passed that folder.
DELETE FROM scan_targets
WHERE root_folder_id = sqlc.arg(root_folder_id)
  AND requested_at <= sqlc.arg(scan_started_at)
  AND (sqlc.narg(paths)::text[] IS NULL OR path = ANY (sqlc.narg(paths)::text[]));

-- name: ListMediaFilesForRoot :many
-- Every file already known under one root, read ONCE at the start of a scan and
-- held in memory for the walk to consult.
--
-- One query rather than a lookup per file: a library is thousands of
-- files, and thousands of round trips spent avoiding work is its own version of the
-- problem this exists to solve.
--
-- THE STREAM HASH IS JOINED IN, and it has to be. It lives in
-- file_fingerprints rather than on the row, and it is the fingerprint that
-- decides identity between two candidates — reusing only the content hash
-- would mean an incremental scan produced files with no stream hash, so
-- provenIdentical could never prove a merge and every duplicate pair would
-- land in the review queue instead of being settled. The saving would have
-- bought a worse library.
--
-- LEFT JOIN: an ebook has no audio stream to demux, and a file scanned before
-- the fingerprint existed has none either. Both are legitimately null.
SELECT media_files.*, fingerprints.value AS stream_hash
FROM media_files
LEFT JOIN file_fingerprints AS fingerprints
       ON fingerprints.media_file_id = media_files.id
      AND fingerprints.kind = 'audio_stream_sha256'
WHERE media_files.root_folder_id = sqlc.arg(root_folder_id);
