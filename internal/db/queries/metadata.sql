-- The provenance write path. Everything in this file exists to serve one
-- invariant: a locked or human-set field is never written by a rescan, a
-- provider refresh, or another tool rewriting the files.
--
-- A writer composes these inside ONE transaction, in this order:
-- FieldWriteAllowed (or a statement guarded by field_write_allowed) -> the
-- typed setter -> UpsertFieldProvenance, or UpsertFieldCandidate for a value
-- the check refused. A typed column written outside that sequence silently
-- launders a provider value into looking hand-set, which is the bug this
-- whole design exists to prevent. Adopting a library from its sidecars
-- (internal/adopt) writes values and their recorded origins back together,
-- so it restores the provenance rather than asking it.

-- name: GetFieldProvenance :one
SELECT * FROM field_provenance
WHERE entity_kind = sqlc.arg(entity_kind)
  AND entity_id = sqlc.arg(entity_id)
  AND field_name = sqlc.arg(field_name);

-- name: ListEntityProvenance :many
-- Drives the metadata editor: every field's origin and lock state in one
-- read, so the UI can render the padlocks without a query per field.
SELECT * FROM field_provenance
WHERE entity_kind = sqlc.arg(entity_kind)
  AND entity_id = sqlc.arg(entity_id)
ORDER BY field_name;

-- name: UpsertFieldProvenance :one
-- Written in the same transaction as its typed column, always.
INSERT INTO field_provenance (entity_kind, entity_id, field_name, source_kind,
                              source_ref, locked, set_by_user_id)
VALUES (sqlc.arg(entity_kind), sqlc.arg(entity_id), sqlc.arg(field_name),
        sqlc.arg(source_kind), sqlc.narg(source_ref), sqlc.arg(locked),
        sqlc.narg(set_by_user_id))
ON CONFLICT (entity_kind, entity_id, field_name) DO UPDATE SET
    source_kind = EXCLUDED.source_kind,
    source_ref = EXCLUDED.source_ref,
    locked = EXCLUDED.locked,
    set_at = now(),
    set_by_user_id = EXCLUDED.set_by_user_id
RETURNING *;

-- name: SetFieldLock :one
-- The padlock toggle. Deliberately separate from UpsertFieldProvenance so
-- locking an existing value does not restate — or accidentally rewrite — its
-- origin.
UPDATE field_provenance
SET locked = sqlc.arg(locked), set_at = now(), set_by_user_id = sqlc.narg(set_by_user_id)
WHERE entity_kind = sqlc.arg(entity_kind)
  AND entity_id = sqlc.arg(entity_id)
  AND field_name = sqlc.arg(field_name)
RETURNING *;

-- name: UpsertFieldCandidate :one
-- What a source WANTED to write. One row per (field, source): a nightly
-- refresh updates its own candidate rather than piling up history.
INSERT INTO field_candidates (entity_kind, entity_id, field_name, source_kind,
                              source_ref, value)
VALUES (sqlc.arg(entity_kind), sqlc.arg(entity_id), sqlc.arg(field_name),
        sqlc.arg(source_kind), sqlc.arg(source_ref), sqlc.narg(value))
ON CONFLICT (entity_kind, entity_id, field_name, source_ref) DO UPDATE SET
    value = EXCLUDED.value,
    source_kind = EXCLUDED.source_kind,
    seen_at = now()
RETURNING *;

-- name: ListFieldCandidates :many
-- The "Audnexus says: ... [accept]" strip beside a locked value.
SELECT * FROM field_candidates
WHERE entity_kind = sqlc.arg(entity_kind)
  AND entity_id = sqlc.arg(entity_id)
ORDER BY field_name, source_ref;

-- name: ResolveFieldCandidates :exec
-- Called when a human accepts or overrides a field: the suggestions for that
-- field are spent and should stop being offered.
DELETE FROM field_candidates
WHERE entity_kind = sqlc.arg(entity_kind)
  AND entity_id = sqlc.arg(entity_id)
  AND field_name = sqlc.arg(field_name);

-- name: FieldWriteAllowed :one
-- Whether a source may write a field now, for a writer that is not a single
-- guarded statement — the provider pass replaces a list in several. Same
-- question every guarded scan statement asks; see field_write_allowed.
SELECT field_write_allowed(sqlc.arg(entity_kind)::text, sqlc.arg(entity_id)::uuid,
                           sqlc.arg(field_name)::text, sqlc.arg(source_kind)::text,
                           sqlc.arg(source_ref)::text)::boolean AS allowed;

-- name: ListAllFieldPriorities :many
-- The Settings table, which shows disabled and unconfigured rows too — an
-- operator reordering priorities needs to see the ones that are not currently
-- firing, and why.
SELECT field_priorities.*, providers.label AS provider_label
FROM field_priorities
LEFT JOIN providers
       ON field_priorities.source_kind = 'provider'
      AND providers.code = field_priorities.source_ref
ORDER BY field_priorities.field_name, field_priorities.rank;

-- ---------- typed setters ----------
-- sqlc needs static SQL, so the resolver cannot build "UPDATE <table> SET
-- <column>" dynamically. Each writable field gets its setter; the lock check
-- and the provenance row around it are its caller's. Adding a writable field
-- means adding a setter here — which is a feature: it keeps the set of
-- provider-writable fields explicit and reviewable rather than implicit in a
-- reflection helper.

-- name: SetEditionPublisher :exec
UPDATE editions SET publisher = sqlc.narg(publisher), updated_at = now()
WHERE id = sqlc.arg(edition_id);

-- name: SetEditionReleaseDate :exec
UPDATE editions SET release_date = sqlc.narg(release_date), updated_at = now()
WHERE id = sqlc.arg(edition_id);

-- name: SetEditionRuntime :exec
UPDATE editions SET runtime_seconds = sqlc.narg(runtime_seconds), updated_at = now()
WHERE id = sqlc.arg(edition_id);

-- name: SetWorkDescription :exec
UPDATE works SET description = sqlc.narg(description), updated_at = now()
WHERE id = sqlc.arg(work_id);

-- name: SetWorkTitle :exec
UPDATE works SET title = sqlc.arg(title), sort_title = sqlc.arg(sort_title), updated_at = now()
WHERE id = sqlc.arg(work_id);

-- name: SetWorkSubtitle :exec
UPDATE works SET subtitle = sqlc.narg(subtitle), updated_at = now()
WHERE id = sqlc.arg(work_id);

-- name: SetEditionPart :exec
-- Which part of a book sold in parts this edition is, or NULLs for a whole
-- book: a person's answer (ingest.Correct). It is locked as `naming` beside
-- it, so RefreshEditionNamingIfUnlocked stops reading the pair off the folder.
UPDATE editions
SET part_index = sqlc.narg(part_index), part_count = sqlc.narg(part_count), updated_at = now()
WHERE id = sqlc.arg(edition_id);

-- ---------- a person's whole answer ----------
-- The metadata editor replaces a list rather than joining it, so each list
-- gets an unconditional clear. Unconditional is the difference from the scan's
-- *IfUnlocked clears: a lock stops the engine overwriting a person, never the
-- person. Always paired with the rewrite and its provenance in one transaction
-- (ingest.Correct).

-- name: ClearWorkAuthors :exec
DELETE FROM work_contributors
WHERE work_id = sqlc.arg(work_id) AND role = 'author';

-- name: ClearEditionNarrators :exec
DELETE FROM edition_contributors
WHERE edition_id = sqlc.arg(edition_id) AND role = 'narrator';

-- name: ClearWorkSeriesAll :exec
-- Every series a work sits in: a person's series answer is the whole list,
-- "none" included, so the old list goes before the new one is placed.
DELETE FROM work_series WHERE work_id = sqlc.arg(work_id);

-- name: ConfirmField :exec
-- "This value is right": lock it where it stands and keep saying where it came
-- from — SetFieldLock's job, except that a field no source ever recorded has
-- no row to lock. That one is the engine's own reading, and says so as
-- 'derived'.
INSERT INTO field_provenance (entity_kind, entity_id, field_name, source_kind, locked, set_by_user_id)
VALUES (sqlc.arg(entity_kind), sqlc.arg(entity_id), sqlc.arg(field_name), 'derived', true,
        sqlc.narg(set_by_user_id))
ON CONFLICT (entity_kind, entity_id, field_name) DO UPDATE SET
    locked = true,
    set_at = now(),
    set_by_user_id = EXCLUDED.set_by_user_id;

-- ---------- chapters ----------
-- A chapter list is replaced WHOLESALE or not at all — there is no partial
-- chapter update anywhere in this file, by design. A list that could be
-- half one source and half another is worse than either.
--
-- It is not, however, frozen by its own existence: the scanner derives a list
-- from filenames for nearly every audiobook, and a provider's real chapter
-- names replace it.
--
-- WHO MAY REPLACE IT is field_provenance's question, not this table's:
-- `field_priorities` ranks chapters audnexus 1, filetag 2, and a lock
-- beats both. Every writer here goes through field_write_allowed first, which
-- is what makes a person's list safe and a filename's list replaceable.

-- name: ListChapters :many
SELECT * FROM chapters WHERE edition_id = sqlc.arg(edition_id) ORDER BY ordinal;

-- name: CountChapters :one
SELECT count(*)::bigint AS total FROM chapters WHERE edition_id = sqlc.arg(edition_id);

-- name: DeleteChapters :exec
-- Half of a wholesale replacement; always paired with InsertChapter calls
-- inside one transaction.
DELETE FROM chapters WHERE edition_id = sqlc.arg(edition_id);

-- name: InsertChapter :one
INSERT INTO chapters (edition_id, ordinal, title, start_seconds, end_seconds)
VALUES (sqlc.arg(edition_id), sqlc.arg(ordinal), sqlc.arg(title),
        sqlc.arg(start_seconds), sqlc.narg(end_seconds))
RETURNING *;
