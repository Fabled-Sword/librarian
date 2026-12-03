-- Adopting a tree from its sidecars: what the record in a book's
-- metadata.opf says is put back onto the record a scan built for the same files.
--
-- It fills in what the scan built: in a real migration the schedule scans the
-- new library before anyone presses anything, so the files are already
-- catalogued from their tags — and what only the sidecar knows (a person's
-- corrections and locks, pen names, identifiers, the grouping decision) is what
-- this restores. internal/adopt is the only caller.

-- name: ListAdoptionHolders :many
-- Which books the scan put these files in, by content hash: the hash is the
-- join, never the filename, so a tree that was moved or renamed still matches.
--
-- One row per (file, book holding it), and a row with no book when the scan
-- has not decided the file into one. A hash with no row at all is a file the
-- catalogue has never seen.
--
-- hand_edited and decided_by are what keep a person's work safe: a book
-- somebody has already corrected HERE is the database's answer, and the
-- database wins.
SELECT media_files.content_hash,
       media_files.id AS media_file_id,
       book_groupings.id AS grouping_id,
       book_groupings.edition_id,
       COALESCE(book_groupings.decided_by, '')::text AS decided_by,
       COALESCE(edition_hand_edited(book_groupings.edition_id), false)::boolean AS hand_edited,
       (SELECT count(*) FROM grouping_members held
        WHERE held.grouping_id = book_groupings.id)::int AS member_count
FROM media_files
LEFT JOIN grouping_members ON grouping_members.media_file_id = media_files.id
LEFT JOIN book_groupings ON book_groupings.id = grouping_members.grouping_id
WHERE media_files.content_hash = ANY(sqlc.arg(hashes)::text[])
ORDER BY media_files.content_hash, book_groupings.decided_at, book_groupings.id;

-- name: ListAdoptionDirs :many
-- Every folder holding a catalogued file under a library root: where a sidecar
-- could be. Read from the catalogue rather than by walking the share, because
-- only a folder whose files the scan has catalogued has anything to adopt onto.
SELECT DISTINCT regexp_replace(media_files.current_path, '/[^/]+$', '')::text AS dir
FROM media_files
JOIN root_folders ON root_folders.id = media_files.root_folder_id
ORDER BY dir;

-- name: AdoptGroupingDecision :exec
-- The sidecar's statement that these files are this book, put back. Only a
-- confirmed grouping is ever described, so the restored one is confirmed too —
-- and a confirmed grouping is one no later scan re-derives. decided_by stays
-- 'auto': the sidecar does not record who decided, and claiming a person did
-- would be inventing it.
UPDATE book_groupings
SET status = 'confirmed', decided_by = 'auto', decided_at = now()
WHERE id = sqlc.arg(grouping_id);

-- name: ClearWorkContributorsForAdopt :exec
-- Every credit on the work, every role: the sidecar states the whole list, and
-- a restore that only added would keep whatever the tags guessed beside it.
DELETE FROM work_contributors WHERE work_id = sqlc.arg(work_id);

-- name: ClearEditionContributorsForAdopt :exec
DELETE FROM edition_contributors WHERE edition_id = sqlc.arg(edition_id);

-- name: SetWorkFirstPublishedForAdopt :exec
UPDATE works SET original_publication_date = sqlc.narg(original_publication_date), updated_at = now()
WHERE id = sqlc.arg(work_id);

-- name: SetWorkLanguageForAdopt :exec
UPDATE works SET language = sqlc.narg(language), updated_at = now()
WHERE id = sqlc.arg(work_id);

-- name: SetEditionLanguageForAdopt :exec
UPDATE editions SET language = sqlc.narg(language), updated_at = now()
WHERE id = sqlc.arg(edition_id);

-- name: RestoreFieldProvenance :exec
-- A value's origin as the sidecar recorded it, WHEN included.
--
-- Not UpsertFieldProvenance, which stamps now(): a person's correction from a
-- year ago restored as one made today would read as new, and set_at is part of
-- how two claims about one field are told apart.
INSERT INTO field_provenance (entity_kind, entity_id, field_name, source_kind,
                              source_ref, locked, set_at)
VALUES (sqlc.arg(entity_kind), sqlc.arg(entity_id), sqlc.arg(field_name),
        sqlc.arg(source_kind), sqlc.narg(source_ref), sqlc.arg(locked),
        COALESCE(sqlc.narg(set_at)::timestamptz, now()))
ON CONFLICT (entity_kind, entity_id, field_name) DO UPDATE SET
    source_kind = EXCLUDED.source_kind,
    source_ref = EXCLUDED.source_ref,
    locked = EXCLUDED.locked,
    set_at = EXCLUDED.set_at;

-- name: EditionExists :one
-- Whether a sidecar's edition is one of THIS database's. A sidecar naming an
-- edition that exists here was written by this instance, so it is never a
-- migration's: if its files have since moved to another book, the file is
-- stale, and the database's record is the one that is right.
SELECT EXISTS (SELECT 1 FROM editions WHERE id = sqlc.arg(edition_id))::boolean;
