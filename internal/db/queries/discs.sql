-- JOINING A BOOK THAT WAS CATALOGUED ONE DISC AT A TIME.
--
-- Before the scan knew disc folders, a release of CD1/…/CD5 folders became
-- five books, and readers listened to them as five books. Joining them keeps
-- what those readers did: a place in CD4 becomes the same moment in the whole
-- book, CD1 to CD3's running time further in. Everything is in SECONDS — a disc
-- set is audio — and a value that is not a plain number is left behind rather
-- than cast and failed on.

-- name: CarryDiscPositions :exec
-- A reader's place on one disc, as a place in the whole book. When they have a
-- place on more than one disc, the one they set last wins, as it does between
-- devices.
INSERT INTO reading_positions (user_id, edition_id, position_kind, position_value,
                               progress_pct, updated_at, updated_by_device_id)
SELECT rp.user_id, sqlc.arg(to_edition)::uuid, 'seconds',
       (rp.position_value::float8 + sqlc.arg(offset_seconds)::float8)::text,
       least(100, (rp.position_value::float8 + sqlc.arg(offset_seconds)::float8) * 100
                  / sqlc.arg(total_seconds)::float8),
       rp.updated_at, rp.updated_by_device_id
  FROM reading_positions rp
 WHERE rp.edition_id = sqlc.arg(from_edition)::uuid
   AND rp.position_kind = 'seconds'
   AND rp.position_value ~ '^[0-9]+(\.[0-9]+)?$'
ON CONFLICT (user_id, edition_id) DO UPDATE
   SET position_value       = excluded.position_value,
       progress_pct         = excluded.progress_pct,
       updated_at           = excluded.updated_at,
       updated_by_device_id = excluded.updated_by_device_id
 WHERE excluded.updated_at > reading_positions.updated_at;

-- name: RescaleDiscPositions :exec
-- The first disc's places keep their seconds; only how far through the book
-- they are changes, now that the book is every disc long.
UPDATE reading_positions
   SET progress_pct = least(100, position_value::float8 * 100 / sqlc.arg(total_seconds)::float8)
 WHERE edition_id = sqlc.arg(edition_id)::uuid
   AND position_kind = 'seconds'
   AND position_value ~ '^[0-9]+(\.[0-9]+)?$';

-- name: CarryDiscBookmarks :exec
UPDATE bookmarks
   SET edition_id     = sqlc.arg(to_edition)::uuid,
       position_value = (position_value::float8 + sqlc.arg(offset_seconds)::float8)::text
 WHERE edition_id = sqlc.arg(from_edition)::uuid
   AND position_kind = 'seconds'
   AND position_value ~ '^[0-9]+(\.[0-9]+)?$';

-- name: CarryDiscDNF :exec
-- Giving up on a disc is giving up on the book.
INSERT INTO reading_dnf (user_id, edition_id, marked_at)
SELECT user_id, sqlc.arg(to_edition)::uuid, marked_at
  FROM reading_dnf WHERE edition_id = sqlc.arg(from_edition)::uuid
ON CONFLICT DO NOTHING;

-- name: CarryDiscFinished :exec
-- Only from the LAST disc: finishing CD2 is not finishing the book, and
-- finishing the last one is.
INSERT INTO finished_records (user_id, edition_id, finished_at)
SELECT user_id, sqlc.arg(to_edition)::uuid, finished_at
  FROM finished_records WHERE edition_id = sqlc.arg(from_edition)::uuid
ON CONFLICT DO NOTHING;

-- name: DeleteBareDiscWork :exec
-- The work a joined disc, or a copy moved to a work of its own, leaves behind:
-- removed once no edition holds it, whatever record it carried. A book is on
-- the shelf only because its files are; the record stays stored, to be matched
-- again.
DELETE FROM works w
 WHERE w.id = sqlc.arg(work_id)::uuid
   AND NOT EXISTS (SELECT 1 FROM edition_works ew WHERE ew.work_id = w.id);
