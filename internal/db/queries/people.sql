-- name: UpsertPersonByName :one
-- Provisional identity: names are what providers hand us, so the scanner
-- matches on sort_name until a real identifier arrives. Merge semantics
-- (two rows turning out to be one human) belong to the metadata subsystem
-- and are deliberately not expressed as a UNIQUE constraint here — a hard
-- constraint on a name would make two genuinely different people with the
-- same name unrepresentable, and would block the day a provider hands us the
-- identifier that tells two of them apart.
--
-- FIND FIRST. A bare INSERT would give every book a fresh row for its own
-- author: nothing would look broken, since each book still renders its own
-- author, but "everything by Edgar Rice Burroughs" would be unanswerable and
-- the table would grow with the library.
--
-- Find-then-create in ONE STATEMENT rather than two, because the gap between a
-- SELECT and an INSERT is where a duplicate gets born. The
-- `created` CTE writes only when `found` came back empty, and the UNION returns
-- whichever produced a row. It cannot be an ON CONFLICT upsert without the
-- unique constraint the comment above rules out.
--
-- OLDEST WINS. Deterministic, and it matters for a library that already holds
-- duplicates: every book converges on the same row instead of on whichever the
-- planner happened to return.
-- ALIASES ARE CONSULTED, and that is what makes a merge stick. A merge retires
-- one spelling of an author and records it in person_aliases; without this
-- branch the next provider record using the retired spelling would miss the
-- find, take the create branch, and rebuild the duplicate the merge removed.
--
-- The real row wins over an alias when both match. A sort_name that is some
-- person's own name and some other person's retired one is a conflict somebody
-- has to settle, and answering with the living row is the reading that does not
-- quietly redirect an author onto a name they no longer use.
WITH found AS (
    SELECT id, name, sort_name, bio, image_asset_id, created_at, updated_at
    FROM (
        SELECT people.*, 0 AS rank
        FROM people
        WHERE people.sort_name = sqlc.arg(sort_name)
        UNION ALL
        SELECT people.*, 1 AS rank
        FROM person_aliases
        JOIN people ON people.id = person_aliases.person_id
        WHERE person_aliases.sort_name = sqlc.arg(sort_name)
    ) candidates
    ORDER BY candidates.rank, candidates.created_at, candidates.id
    LIMIT 1
), created AS (
    INSERT INTO people (name, sort_name, bio)
    SELECT sqlc.arg(name), sqlc.arg(sort_name), sqlc.narg(bio)
    WHERE NOT EXISTS (SELECT 1 FROM found)
    RETURNING id, name, sort_name, bio, image_asset_id, created_at, updated_at
)
SELECT id, name, sort_name, bio, image_asset_id, created_at, updated_at FROM found
UNION ALL
SELECT id, name, sort_name, bio, image_asset_id, created_at, updated_at FROM created;

-- name: FindPeopleBySortName :many
SELECT * FROM people WHERE sort_name = sqlc.arg(sort_name) ORDER BY created_at;

-- name: GetPerson :one
SELECT * FROM people WHERE id = sqlc.arg(person_id);

-- name: AddWorkContributor :exec
-- A person's role is recorded HERE, on the relationship to a specific book —
-- never on the person. The same person_id can carry role 'author' on this
-- row and 'narrator' on an edition_contributors row, with no second identity
-- and nothing to reconcile.
INSERT INTO work_contributors (work_id, person_id, role, ordinal)
VALUES (sqlc.arg(work_id), sqlc.arg(person_id), sqlc.arg(role), sqlc.arg(ordinal))
ON CONFLICT (work_id, person_id, role) DO UPDATE SET ordinal = EXCLUDED.ordinal;

-- name: AddEditionContributor :exec
INSERT INTO edition_contributors (edition_id, person_id, role, ordinal)
VALUES (sqlc.arg(edition_id), sqlc.arg(person_id), sqlc.arg(role), sqlc.arg(ordinal))
ON CONFLICT (edition_id, person_id, role) DO UPDATE SET ordinal = EXCLUDED.ordinal;

-- name: ListWorkContributors :many
SELECT sqlc.embed(people), work_contributors.role, work_contributors.ordinal,
       contributor_roles.label AS role_label
FROM work_contributors
JOIN people ON people.id = work_contributors.person_id
JOIN contributor_roles ON contributor_roles.code = work_contributors.role
WHERE work_contributors.work_id = sqlc.arg(work_id)
ORDER BY work_contributors.role, work_contributors.ordinal;

-- name: ListEditionContributors :many
SELECT sqlc.embed(people), edition_contributors.role, edition_contributors.ordinal,
       contributor_roles.label AS role_label
FROM edition_contributors
JOIN people ON people.id = edition_contributors.person_id
JOIN contributor_roles ON contributor_roles.code = edition_contributors.role
WHERE edition_contributors.edition_id = sqlc.arg(edition_id)
ORDER BY edition_contributors.role, edition_contributors.ordinal;

-- name: WorkAuthorshipIsLocked :one
-- Whether a human has claimed this book's authorship.
--
-- Asked ONCE, before the clear-and-rewrite below, because the two halves must
-- agree: a DELETE that refuses on a lock followed by an INSERT that does not
-- would append the scanner's guess to the answer a person gave.
-- True when the file may NOT restate it: the field is locked, or a more trusted
-- source got there first (field_write_allowed).
SELECT (NOT field_write_allowed('work', sqlc.arg(work_id)::uuid, 'authors', 'filetag', ''))::boolean AS locked;

-- name: ClearDerivedWorkAuthorsIfUnlocked :execrows
-- Empty a work's author list so a rescan can restate it.
--
-- Authorship is a SET, and AddWorkContributor upserts one row at a time — so
-- without this a re-derive can only ever add. That is the whole GraphicAudio
-- bug in one sentence: the studio was written in as an author, and every rescan
-- after the parser learned better would have left it sitting there beside the
-- person who actually wrote the book.
--
-- Role-scoped. Editors, translators and the rest are not derived from the
-- folder name and are none of this statement's business.
--
-- The lock is repeated here rather than left to the caller. The Go side asks
-- the same question to decide whether to re-insert, but the guard that protects
-- the DATA belongs in the statement that destroys it.
DELETE FROM work_contributors
WHERE work_contributors.work_id = sqlc.arg(work_id)
  AND work_contributors.role = 'author'
  -- Locked (every correction is), or a more trusted source than the file: see
  -- field_write_allowed.
  AND field_write_allowed('work', sqlc.arg(work_id)::uuid, 'authors', 'filetag', '');

-- name: EditionNarrationIsLocked :one
-- The same question for the recording. See WorkAuthorshipIsLocked.
-- True when the file may NOT restate it: the field is locked, or a more trusted
-- source got there first (field_write_allowed).
SELECT (NOT field_write_allowed('edition', sqlc.arg(edition_id)::uuid, 'narrators', 'filetag', ''))::boolean AS locked;

-- name: ClearDerivedEditionNarratorsIfUnlocked :execrows
-- Empty an edition's narrator list so a rescan can restate it.
--
-- Included alongside the author clear because it is the SAME hole, and it is
-- already costing something: narrators now fall back to the composer tag when
-- the sidecar has none, which gained books a narrator — but only the ones
-- catalogued after that landed. Every row written before it stays empty until
-- a re-derive can reach it.
DELETE FROM edition_contributors
WHERE edition_contributors.edition_id = sqlc.arg(edition_id)
  AND edition_contributors.role = 'narrator'
  -- Locked (every correction is), or a more trusted source than the file: see
  -- field_write_allowed.
  AND field_write_allowed('edition', sqlc.arg(edition_id)::uuid, 'narrators', 'filetag', '');

-- ============================================================
-- Merging two people rows that turn out to be one human.
--
-- Every step below is one half of a pair: drop what would collide, then move
-- what is left. A plain UPDATE of person_id cannot be used on its own because
-- each of these tables has a uniqueness rule that includes the person, so a
-- work crediting BOTH rows in the same role would make the UPDATE raise and
-- take the whole merge down. Drop-then-move rather than insert-then-delete:
-- the same result, in the order a person would describe it.
--
-- Not expressed as one statement per table: a data-modifying CTE and the
-- statement around it share a snapshot, so an UPDATE cannot see the DELETE
-- beside it and the outcome is undefined. Two statements, run in one
-- transaction by the caller.
-- ============================================================

-- name: DropCollidingWorkContributors :exec
DELETE FROM work_contributors loser
WHERE loser.person_id = sqlc.arg(from_person)
  AND EXISTS (
      SELECT 1 FROM work_contributors keep
      WHERE keep.person_id = sqlc.arg(into_person)
        AND keep.work_id = loser.work_id
        AND keep.role = loser.role
  );

-- name: RepointWorkContributors :exec
UPDATE work_contributors SET person_id = sqlc.arg(into_person)
WHERE person_id = sqlc.arg(from_person);

-- name: DropCollidingEditionContributors :exec
DELETE FROM edition_contributors loser
WHERE loser.person_id = sqlc.arg(from_person)
  AND EXISTS (
      SELECT 1 FROM edition_contributors keep
      WHERE keep.person_id = sqlc.arg(into_person)
        AND keep.edition_id = loser.edition_id
        AND keep.role = loser.role
  );

-- name: RepointEditionContributors :exec
UPDATE edition_contributors SET person_id = sqlc.arg(into_person)
WHERE person_id = sqlc.arg(from_person);

-- name: RepointPersonIdentifiers :exec
-- NO COLLISION IS POSSIBLE HERE, so this one has no drop half.
-- person_identifiers_scheme_value is unique across ALL people, so the survivor
-- and the retired row cannot already share a (scheme, value); the repoint always
-- applies.
--
-- AND THE SURVIVOR KEEPS BOTH IDS, which is the outcome to want rather than one
-- to tolerate. Two Hardcover author records is exactly how the shelf's duplicate
-- arose, and a merge is the statement that both name one person — so leaving
-- both ids on the survivor means the next import from EITHER record finds them
-- by id, without the name ever being consulted. Dropping one would throw away
-- the more reliable of the two ways back.
UPDATE person_identifiers SET person_id = sqlc.arg(into_person)
WHERE person_id = sqlc.arg(from_person);

-- name: AbsorbPersonDetails :exec
-- Carry across anything the survivor happens to lack. The retired row may have
-- picked up a bio or a portrait the survivor never got, and dropping it to save
-- a step loses real data.
UPDATE people survivor SET
    bio            = COALESCE(survivor.bio, retired.bio),
    image_asset_id = COALESCE(survivor.image_asset_id, retired.image_asset_id),
    updated_at     = now()
FROM people retired
WHERE survivor.id = sqlc.arg(into_person)
  AND retired.id = sqlc.arg(from_person);

-- name: MovePersonAliases :exec
-- The retired row may itself carry aliases from an earlier merge. They belong
-- to the survivor now, and ON CONFLICT DO NOTHING covers both uniqueness rules:
-- the survivor already holding that spelling, and the global one on sort_name.
INSERT INTO person_aliases (person_id, name, sort_name)
SELECT sqlc.arg(into_person), retired.name, retired.sort_name
FROM person_aliases retired WHERE retired.person_id = sqlc.arg(from_person)
ON CONFLICT DO NOTHING;

-- name: AddPersonAlias :execrows
-- ON CONFLICT DO NOTHING, and the conflict worth naming is the global one on
-- sort_name: a THIRD person may already claim this spelling. Skipping is the
-- lesser harm — raising would roll back a merge a person asked for over a
-- row they cannot see, whereas skipping costs only the automatic find, which
-- they can fix by merging that third row too.
--
-- :execrows RATHER THAN :exec, so the caller can TELL. This is the one silence
-- that matters: the alias is what stops the next provider import rebuilding the
-- duplicate, so a merge whose alias was quietly dropped looks exactly like one
-- that worked and comes apart later. Zero rows means skipped, and the caller
-- says so rather than reporting a clean merge.
INSERT INTO person_aliases (person_id, name, sort_name)
VALUES (sqlc.arg(person_id), sqlc.arg(name), sqlc.arg(sort_name))
ON CONFLICT DO NOTHING;

-- name: ListPersonAliases :many
SELECT name, sort_name FROM person_aliases
WHERE person_id = sqlc.arg(person_id) ORDER BY name;

-- name: SetPersonName :exec
-- The survivor's display name and the key it is found by, written together.
--
-- TOGETHER ON PURPOSE. sort_name is derived from name, so setting one without
-- the other is how they drift — and the shelf has a row proving it:
-- `Mark Twain` carries sort_name `twainmarktomsawyer05`, a series
-- and a volume number welded on by a bad sidecar before filenameShaped rejected
-- that shape. The row survived the guard, so the merge that keeps it has to
-- repair it.
UPDATE people SET name = sqlc.arg(name), sort_name = sqlc.arg(sort_name), updated_at = now()
WHERE id = sqlc.arg(id);

-- name: DeletePerson :exec
DELETE FROM people WHERE id = sqlc.arg(id);

-- name: CatalogueKnowsAuthor :one
-- Whether the provider lists a book by someone of this sort_name (aliases
-- included) — the evidence that a top folder is an author and not a
-- collection: a stored bibliography, or a shelf book matched to a record.
SELECT EXISTS (
    SELECT 1
      FROM people p
      LEFT JOIN person_aliases pa ON pa.person_id = p.id
     WHERE (p.sort_name = sqlc.arg(sort_name) OR pa.sort_name = sqlc.arg(sort_name))
       AND (EXISTS (SELECT 1 FROM bibliography_books bb WHERE bb.person_id = p.id)
            OR EXISTS (SELECT 1 FROM work_contributors wc
                       JOIN catalogue_facts cf ON cf.work_id = wc.work_id
                       WHERE wc.person_id = p.id AND wc.role = 'author'))
)::boolean AS known;

-- name: ListPeopleSortKeys :many
-- Every person's name and the key they are found by, for the pass that checks
-- the two still agree (people.RepairSortKey). Small: one row per author.
SELECT id, name, sort_name FROM people ORDER BY created_at;
