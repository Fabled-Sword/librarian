-- name: RaiseDataFlag :one
-- A person says a record is wrong. Raise-once, update-in-place, safe to call
-- twice — the partial unique index on the open rows is what makes that true,
-- so a second press edits the note rather than filing a duplicate.
INSERT INTO data_flags (library_id, entity_kind, entity_id, field_name, note, raised_by_user_id)
VALUES (sqlc.arg(library_id), sqlc.arg(entity_kind), sqlc.arg(entity_id),
        sqlc.arg(field_name), sqlc.arg(note), sqlc.narg(raised_by_user_id))
ON CONFLICT (entity_kind, entity_id, field_name) WHERE cleared_at IS NULL
DO UPDATE SET note = EXCLUDED.note,
              raised_by_user_id = EXCLUDED.raised_by_user_id,
              raised_at = now()
RETURNING *;

-- name: ClearDataFlag :one
-- The flag comes down. `AND cleared_at IS NULL` makes it idempotent: a second
-- clear returns no row rather than rewriting who cleared it and when, so two
-- people working the queue cannot overwrite each other's record.
UPDATE data_flags
SET cleared_at = now(), cleared_by_user_id = sqlc.narg(cleared_by_user_id)
WHERE entity_kind = sqlc.arg(entity_kind)
  AND entity_id = sqlc.arg(entity_id)
  AND field_name = sqlc.arg(field_name)
  AND cleared_at IS NULL
RETURNING *;

-- name: CarryOpenFlagsToEdition :exec
-- A copy folding into the book it duplicates hands that book the flags raised
-- on it: the complaint was about the book that remains. Run before the copy's
-- edition is deleted, which clears whatever is still on it. A field the kept
-- book already has an open flag on keeps its own, since only one flag per field
-- is open at a time.
UPDATE data_flags
SET entity_id = sqlc.arg(to_edition),
    library_id = (SELECT editions.library_id FROM editions WHERE editions.id = sqlc.arg(to_edition))
WHERE data_flags.entity_kind = 'edition'
  AND data_flags.entity_id = sqlc.arg(from_edition)
  AND data_flags.cleared_at IS NULL
  AND NOT EXISTS (
      SELECT 1 FROM data_flags kept
       WHERE kept.entity_kind = 'edition'
         AND kept.entity_id = sqlc.arg(to_edition)
         AND kept.field_name = data_flags.field_name
         AND kept.cleared_at IS NULL);

-- name: ListOpenDataFlags :many
-- The queue, scoped to libraries the caller can MANAGE — a flag is a statement
-- about a library's data, and reading a library is not enough to see what its
-- managers have marked as wrong.
--
-- The book's title rides along so the queue renders without a round-trip per
-- row, through edition_works at ordinal 0 like every other queue here. It is
-- LEFT joined: the whole point of a flag is that a record may be junk, and a
-- book with no work linked at all is exactly the kind of thing somebody flags.
SELECT sqlc.embed(data_flags),
       u.username AS raised_by,
       COALESCE(e.title, w.title, '')::text AS book_title
FROM data_flags
JOIN library_access la ON la.library_id = data_flags.library_id
                      AND la.user_id = sqlc.arg(user_id)
                      AND la.can_manage
LEFT JOIN users u ON u.id = data_flags.raised_by_user_id
LEFT JOIN editions e ON data_flags.entity_kind = 'edition' AND e.id = data_flags.entity_id
LEFT JOIN edition_works ew ON ew.edition_id = e.id AND ew.ordinal = 0
LEFT JOIN works w ON w.id = ew.work_id
WHERE data_flags.cleared_at IS NULL
ORDER BY data_flags.raised_at DESC
LIMIT sqlc.arg(page_limit) OFFSET sqlc.arg(page_offset);

-- name: CountOpenDataFlags :one
SELECT count(*)::bigint AS total
FROM data_flags
JOIN library_access la ON la.library_id = data_flags.library_id
                      AND la.user_id = sqlc.arg(user_id)
                      AND la.can_manage
WHERE data_flags.cleared_at IS NULL;

-- name: DataFlagsForEntity :many
-- Every open flag on one record, for the book page.
SELECT * FROM data_flags
WHERE entity_kind = sqlc.arg(entity_kind)
  AND entity_id = sqlc.arg(entity_id)
  AND cleared_at IS NULL
ORDER BY field_name;
