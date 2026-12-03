-- ============================================================
-- Pen names joined to their author by the provider's word.
-- The decision is enrich/pennames.go; the join and its undo are
-- people.Fold and people.Unfold.
-- ============================================================

-- name: ListPenNameClaimants :many
-- Every author the catalogue has matched to Hardcover, with the records they
-- hold. A row that absorbed a duplicate holds two, and both records' pen names
-- are its to claim.
SELECT people.id, people.name, people.sort_name,
       array_agg(person_identifiers.value ORDER BY person_identifiers.value)::text[] AS hardcover_ids
FROM people
JOIN person_identifiers ON person_identifiers.person_id = people.id
                       AND person_identifiers.scheme = 'hardcover'
GROUP BY people.id
ORDER BY people.created_at, people.id;

-- name: ListPeopleNamed :many
-- The rows whose own name is this spelling, with what the pass's guards read:
-- their Hardcover records, how many books they are credited as author of, and
-- whether a person fixed their name (a rename locks it).
SELECT people.id, people.name, people.sort_name,
       COALESCE(array_agg(person_identifiers.value ORDER BY person_identifiers.value)
                FILTER (WHERE person_identifiers.value IS NOT NULL), '{}')::text[] AS hardcover_ids,
       (SELECT count(*) FROM work_contributors
        WHERE work_contributors.person_id = people.id
          AND work_contributors.role = 'author')::int AS works,
       (NOT field_write_allowed('person', people.id, 'name', 'provider', 'hardcover'))::boolean AS name_locked
FROM people
LEFT JOIN person_identifiers ON person_identifiers.person_id = people.id
                            AND person_identifiers.scheme = 'hardcover'
WHERE people.sort_name = sqlc.arg(sort_name)
GROUP BY people.id
ORDER BY people.created_at, people.id;

-- name: FoldWasUndone :one
-- Whether a person took this spelling back from this record's author. Keyed on
-- the claim rather than the kept row, so the refusal outlives a later merge of
-- the kept author.
SELECT EXISTS (
    SELECT 1 FROM person_folds
    WHERE person_folds.claimed_by = sqlc.arg(claimed_by)
      AND person_folds.retired_sort_name = sqlc.arg(sort_name)
      AND person_folds.undone_at IS NOT NULL
)::boolean AS undone;

-- name: RecordPersonFold :one
-- What a join is about to move, read before it moves: the retired row's name,
-- its credits (shared is true where the kept author already holds that credit,
-- so the merge drops it instead of moving it), its identifiers and its
-- aliases.
INSERT INTO person_folds (kept_person_id, retired_name, retired_sort_name,
                          claimed_by, claimed_name, snapshot)
SELECT sqlc.arg(kept)::uuid, retired.name, retired.sort_name,
       sqlc.arg(claimed_by)::text, sqlc.arg(claimed_name)::text,
       jsonb_build_object(
           'work_credits', COALESCE((
               SELECT jsonb_agg(jsonb_build_object(
                          'work_id', wc.work_id, 'role', wc.role, 'ordinal', wc.ordinal,
                          'shared', EXISTS (SELECT 1 FROM work_contributors held
                                            WHERE held.work_id = wc.work_id
                                              AND held.role = wc.role
                                              AND held.person_id = sqlc.arg(kept)::uuid)))
               FROM work_contributors wc WHERE wc.person_id = retired.id), '[]'::jsonb),
           'edition_credits', COALESCE((
               SELECT jsonb_agg(jsonb_build_object(
                          'edition_id', ec.edition_id, 'role', ec.role, 'ordinal', ec.ordinal,
                          'shared', EXISTS (SELECT 1 FROM edition_contributors held
                                            WHERE held.edition_id = ec.edition_id
                                              AND held.role = ec.role
                                              AND held.person_id = sqlc.arg(kept)::uuid)))
               FROM edition_contributors ec WHERE ec.person_id = retired.id), '[]'::jsonb),
           'identifiers', COALESCE((
               SELECT jsonb_agg(jsonb_build_object('scheme', pi.scheme, 'value', pi.value))
               FROM person_identifiers pi WHERE pi.person_id = retired.id), '[]'::jsonb),
           'aliases', COALESCE((
               SELECT jsonb_agg(jsonb_build_object('name', pa.name, 'sort_name', pa.sort_name))
               FROM person_aliases pa WHERE pa.person_id = retired.id), '[]'::jsonb))
FROM people retired
WHERE retired.id = sqlc.arg(retired)::uuid
RETURNING id;

-- name: ListPersonFolds :many
-- The spellings joined to this author automatically and not taken back, for
-- the author page.
SELECT id, retired_name, claimed_by, claimed_name, folded_at
FROM person_folds
WHERE kept_person_id = sqlc.arg(person_id) AND undone_at IS NULL
ORDER BY folded_at, retired_name;

-- name: TakePersonFold :one
-- A join to undo, locked for the transaction that undoes it.
SELECT * FROM person_folds
WHERE id = sqlc.arg(id) AND kept_person_id = sqlc.arg(kept) AND undone_at IS NULL
FOR UPDATE;

-- name: RecreateFoldedPerson :one
-- A new row, not UpsertPersonByName: the spelling is an alias of the kept
-- author until the statements after this one take it back, and the upsert
-- would find the kept author through it.
INSERT INTO people (name, sort_name) VALUES (sqlc.arg(name), sqlc.arg(sort_name))
RETURNING id;

-- name: DropFoldAlias :exec
DELETE FROM person_aliases
WHERE person_id = sqlc.arg(kept) AND sort_name = sqlc.arg(sort_name);

-- name: ReturnFoldedAliases :exec
UPDATE person_aliases SET person_id = sqlc.arg(restored)
FROM person_folds f, jsonb_array_elements(f.snapshot -> 'aliases') a
WHERE f.id = sqlc.arg(fold)
  AND person_aliases.person_id = f.kept_person_id
  AND person_aliases.sort_name = a ->> 'sort_name';

-- name: ReturnFoldedWorkCredits :exec
-- The credits the join moved go back. One it dropped (shared) is written
-- afresh by the statement after this one.
UPDATE work_contributors SET person_id = sqlc.arg(restored), ordinal = (c ->> 'ordinal')::int
FROM person_folds f, jsonb_array_elements(f.snapshot -> 'work_credits') c
WHERE f.id = sqlc.arg(fold)
  AND NOT (c ->> 'shared')::boolean
  AND work_contributors.person_id = f.kept_person_id
  AND work_contributors.work_id = (c ->> 'work_id')::uuid
  AND work_contributors.role = c ->> 'role';

-- name: RestoreSharedWorkCredits :exec
INSERT INTO work_contributors (work_id, person_id, role, ordinal)
SELECT (c ->> 'work_id')::uuid, sqlc.arg(restored)::uuid, c ->> 'role', (c ->> 'ordinal')::int
FROM person_folds f, jsonb_array_elements(f.snapshot -> 'work_credits') c
WHERE f.id = sqlc.arg(fold)
  AND (c ->> 'shared')::boolean
  AND EXISTS (SELECT 1 FROM works WHERE works.id = (c ->> 'work_id')::uuid)
ON CONFLICT DO NOTHING;

-- name: ReturnFoldedEditionCredits :exec
UPDATE edition_contributors SET person_id = sqlc.arg(restored), ordinal = (c ->> 'ordinal')::int
FROM person_folds f, jsonb_array_elements(f.snapshot -> 'edition_credits') c
WHERE f.id = sqlc.arg(fold)
  AND NOT (c ->> 'shared')::boolean
  AND edition_contributors.person_id = f.kept_person_id
  AND edition_contributors.edition_id = (c ->> 'edition_id')::uuid
  AND edition_contributors.role = c ->> 'role';

-- name: RestoreSharedEditionCredits :exec
INSERT INTO edition_contributors (edition_id, person_id, role, ordinal)
SELECT (c ->> 'edition_id')::uuid, sqlc.arg(restored)::uuid, c ->> 'role', (c ->> 'ordinal')::int
FROM person_folds f, jsonb_array_elements(f.snapshot -> 'edition_credits') c
WHERE f.id = sqlc.arg(fold)
  AND (c ->> 'shared')::boolean
  AND EXISTS (SELECT 1 FROM editions WHERE editions.id = (c ->> 'edition_id')::uuid)
ON CONFLICT DO NOTHING;

-- name: ReturnFoldedIdentifiers :exec
UPDATE person_identifiers SET person_id = sqlc.arg(restored)
FROM person_folds f, jsonb_array_elements(f.snapshot -> 'identifiers') i
WHERE f.id = sqlc.arg(fold)
  AND person_identifiers.person_id = f.kept_person_id
  AND person_identifiers.scheme = i ->> 'scheme'
  AND person_identifiers.value = i ->> 'value';

-- name: MarkPersonFoldUndone :exec
UPDATE person_folds SET undone_at = now(), restored_person_id = sqlc.arg(restored)
WHERE id = sqlc.arg(id);
