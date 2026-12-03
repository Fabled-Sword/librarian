-- The daily tidy: history that only ever grew, trimmed to
-- the configured retention. Every query deletes at most `batch` rows, so one
-- statement never holds a big table's locks for long; internal/tidy repeats
-- it until a statement takes fewer than a batch.
--
-- WHAT IS NEVER TRIMMED, whatever its age, is anything a later decision reads:
-- a person's word (a dismissal, a settled review) and the newest scan of each
-- folder.

-- name: TidyScans :execrows
-- Finished scans before the cutoff. KEPT: each folder's newest scan, and its
-- newest whole walk that succeeded — the rows "missed by the latest scan" and
-- the daily schedule read.
DELETE FROM scans
WHERE id IN (
    SELECT s.id FROM scans s
     WHERE s.finished_at IS NOT NULL
       AND s.finished_at < sqlc.arg(cutoff)::timestamptz
       AND s.id NOT IN (
           SELECT DISTINCT ON (root_folder_id) id FROM scans
            ORDER BY root_folder_id, started_at DESC)
       AND s.id NOT IN (
           SELECT DISTINCT ON (root_folder_id) id FROM scans
            WHERE is_whole_walk(state, paths)
            ORDER BY root_folder_id, started_at DESC)
     LIMIT sqlc.arg(batch)::int);

-- name: TidyWithdrawnAlerts :execrows
-- Metadata alerts the engine withdrew itself because the disagreement went
-- away. KEPT: every alert a person resolved — a dismissal has to stick, or the
-- same disagreement is back next week.
DELETE FROM metadata_alerts
WHERE id IN (
    SELECT id FROM metadata_alerts
     WHERE resolution = 'withdrawn'
       AND resolved_at IS NOT NULL AND resolved_at < sqlc.arg(cutoff)::timestamptz
     LIMIT sqlc.arg(batch)::int);

-- name: TidyAutoReconciliations :execrows
-- Grouping reviews the engine settled on its own. KEPT: every one a person
-- answered, for the alerts' reason.
DELETE FROM grouping_reconciliations
WHERE id IN (
    SELECT id FROM grouping_reconciliations
     WHERE resolved_by = 'auto'
       AND resolved_at IS NOT NULL AND resolved_at < sqlc.arg(cutoff)::timestamptz
     LIMIT sqlc.arg(batch)::int);

-- name: TidyFilingMoves :execrows
DELETE FROM filing_moves
WHERE id IN (
    SELECT id FROM filing_moves
     WHERE filed_at < sqlc.arg(cutoff)::timestamptz
     LIMIT sqlc.arg(batch)::int);

-- name: TidySentHardcover :execrows
-- Sends to Hardcover that finished before the cutoff. KEPT: anything pending.
DELETE FROM hardcover_outbox
WHERE id IN (
    SELECT id FROM hardcover_outbox
     WHERE state <> 'pending'
       AND done_at IS NOT NULL AND done_at < sqlc.arg(cutoff)::timestamptz
     LIMIT sqlc.arg(batch)::int);

-- name: TidyStrayWorks :one
-- Books nothing points at any more, made before the cutoff: no copy, no
-- catalogue record or identifier, no rating, set-aside, or filing move, and
-- no field a person locked. Such a book is
-- only a title, and the author page lists it as a book of theirs. Its
-- polymorphic rows (field provenance, candidates, alerts) go with it, since
-- they have no foreign key to cascade. Returns how many books went.
WITH gone AS (
    DELETE FROM works
    WHERE id IN (
        SELECT w.id FROM works w
         WHERE w.created_at < sqlc.arg(cutoff)::timestamptz
           AND NOT EXISTS (SELECT 1 FROM edition_works x WHERE x.work_id = w.id)
           AND NOT EXISTS (SELECT 1 FROM catalogue_facts x WHERE x.work_id = w.id)
           AND NOT EXISTS (SELECT 1 FROM work_identifiers x WHERE x.work_id = w.id)
           AND NOT EXISTS (SELECT 1 FROM filing_moves x WHERE x.work_id = w.id)
           AND NOT EXISTS (SELECT 1 FROM work_ratings x WHERE x.work_id = w.id)
           AND NOT EXISTS (SELECT 1 FROM reading_set_aside x WHERE x.work_id = w.id)
           AND NOT EXISTS (SELECT 1 FROM field_provenance x
                            WHERE x.entity_kind = 'work' AND x.entity_id = w.id AND x.locked)
         LIMIT sqlc.arg(batch)::int)
    RETURNING id
), provenance AS (
    DELETE FROM field_provenance
    WHERE entity_kind = 'work' AND entity_id IN (SELECT id FROM gone)
), candidates AS (
    DELETE FROM field_candidates
    WHERE entity_kind = 'work' AND entity_id IN (SELECT id FROM gone)
), alerts AS (
    DELETE FROM metadata_alerts
    WHERE entity_kind = 'work' AND entity_id IN (SELECT id FROM gone)
)
SELECT count(*)::bigint AS removed FROM gone;

-- name: TidyProviderCalls :execrows
-- Days of the provider call ledger before the cutoff. Only today's is read for
-- the budget; the rest is the Providers card's history.
DELETE FROM provider_calls
WHERE (provider_code, day, endpoint) IN (
    SELECT provider_code, day, endpoint FROM provider_calls
     WHERE day < sqlc.arg(cutoff)::date
     LIMIT sqlc.arg(batch)::int);

-- name: TidyUnusedAssets :many
-- Pictures nothing shows or offers any more, stored before the cutoff: no
-- edition's cover, no author's portrait, no provider's cover for a book, and
-- not one of a book's cover choices. A picture is stored a moment before the
-- row that names it, which is what the cutoff allows for. Returns each removed
-- picture's hash, so its file can go from the data folder too.
WITH gone AS (
    DELETE FROM assets
    WHERE id IN (
        SELECT a.id FROM assets a
         WHERE a.created_at < sqlc.arg(cutoff)::timestamptz
           AND NOT EXISTS (SELECT 1 FROM editions x WHERE x.cover_asset_id = a.id)
           AND NOT EXISTS (SELECT 1 FROM people x WHERE x.image_asset_id = a.id)
           AND NOT EXISTS (SELECT 1 FROM catalogue_facts x WHERE x.cover_asset_id = a.id)
           AND NOT EXISTS (SELECT 1 FROM provider_covers x WHERE x.asset_id = a.id)
           AND NOT EXISTS (SELECT 1 FROM field_candidates x
                            WHERE x.field_name = 'cover' AND x.value = a.id::text)
         LIMIT sqlc.arg(batch)::int)
    RETURNING content_hash
)
SELECT content_hash FROM gone;
