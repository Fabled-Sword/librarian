-- Per-user state. Every query here is keyed on user_id, and none of it is
-- shareable — a second user's position is unreachable through this file,
-- including for an admin.

-- name: UpsertReadingPosition :one
-- Last-writer-wins across web, phone and offline replay. The guard is on
-- updated_at rather than a version counter because the phone replaying a
-- queued offline position must not clobber a newer one set on the web.
--
-- CALLER NOTE: when the stored position is already NEWER, the DO UPDATE
-- WHERE fails, no row is returned, and this yields pgx.ErrNoRows. That is
-- the SUCCESS path for a stale offline replay, not an error — the caller
-- must treat ErrNoRows here as "a newer position won" and carry on.
INSERT INTO reading_positions (user_id, edition_id, position_kind, position_value,
                               progress_pct, updated_at, updated_by_device_id, position_label)
VALUES (sqlc.arg(user_id), sqlc.arg(edition_id), sqlc.arg(position_kind),
        sqlc.arg(position_value), sqlc.arg(progress_pct), sqlc.arg(updated_at),
        sqlc.narg(updated_by_device_id), sqlc.narg(position_label))
ON CONFLICT (user_id, edition_id) DO UPDATE SET
    position_kind = EXCLUDED.position_kind,
    position_value = EXCLUDED.position_value,
    position_label = EXCLUDED.position_label,
    progress_pct = EXCLUDED.progress_pct,
    updated_at = EXCLUDED.updated_at,
    updated_by_device_id = EXCLUDED.updated_by_device_id
WHERE reading_positions.updated_at < EXCLUDED.updated_at
RETURNING *;

-- name: GetReadingPosition :one
SELECT * FROM reading_positions
WHERE user_id = sqlc.arg(user_id) AND edition_id = sqlc.arg(edition_id);

-- name: ListContinueListening :many
-- The "keep going" shelf: started, not finished, most recent first. ACL
-- applies here too — a position survives a library being revoked, so the
-- join is what stops a revoked book reappearing on the home screen.
-- library_id narrows it to the library on screen, so the shelf's
-- audiobooks/books choice also decides what Continue offers; NULL
-- is every library.
SELECT sqlc.embed(reading_positions), sqlc.embed(editions), sqlc.embed(works)
FROM reading_positions
JOIN editions ON editions.id = reading_positions.edition_id
JOIN edition_works ON edition_works.edition_id = editions.id AND edition_works.ordinal = 0
JOIN works ON works.id = edition_works.work_id
JOIN library_access ON library_access.library_id = editions.library_id
                   AND library_access.user_id = sqlc.arg(user_id)
WHERE reading_positions.user_id = sqlc.arg(user_id)
  AND (sqlc.narg(library_id)::uuid IS NULL OR editions.library_id = sqlc.narg(library_id)::uuid)
  AND reading_positions.progress_pct > 0
  AND reading_positions.progress_pct < 100
  AND NOT EXISTS (
      SELECT 1 FROM finished_records
      WHERE finished_records.user_id = reading_positions.user_id
        AND finished_records.edition_id = reading_positions.edition_id
        AND finished_records.finished_at > reading_positions.updated_at
  )
ORDER BY reading_positions.updated_at DESC
LIMIT sqlc.arg(page_limit);

-- name: MarkFinished :one
-- A history rather than a flag: re-reads are real and each finishing is
-- worth keeping.
--
-- INSERT ... SELECT ... WHERE EXISTS rather than VALUES, and the EXISTS is the
-- ACL. The VALUES form took an edition id on trust, so any signed-in
-- user could write a finished record against a book in a library they cannot
-- see — harmless-looking, but it is a row in someone else's library keyed to
-- their edition, and it would surface on the shelf the moment access was
-- granted. With :one a refusal returns no row, which the handler answers the
-- same way as a missing book.
INSERT INTO finished_records (user_id, edition_id)
SELECT sqlc.arg(user_id), sqlc.arg(edition_id)
WHERE EXISTS (
    SELECT 1 FROM editions
    JOIN library_access ON library_access.library_id = editions.library_id
                       AND library_access.user_id = sqlc.arg(user_id)
    WHERE editions.id = sqlc.arg(edition_id)
)
RETURNING *;

-- name: UnmarkFinished :execrows
-- Undo the most recent finishing, and only that one.
--
-- The LATEST rather than all of them, because this is the undo for a button
-- pressed by mistake, not a way to erase a reading history. Someone who
-- finished a book in 2019 and again last week, and mis-clicks today, gets last
-- week removed and 2019 left alone.
--
-- No ACL clause: these are the caller's own rows, and losing access to a
-- library must not strand a record they can no longer delete.
DELETE FROM finished_records
WHERE finished_records.user_id = sqlc.arg(user_id)
  AND finished_records.edition_id = sqlc.arg(edition_id)
  AND finished_records.finished_at = (
      SELECT max(f.finished_at) FROM finished_records f
      WHERE f.user_id = sqlc.arg(user_id)
        AND f.edition_id = sqlc.arg(edition_id)
  );
