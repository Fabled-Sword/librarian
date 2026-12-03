-- The sidecar's reads: everything needed to describe one book on disk,
-- so a library can be understood without Fabled Librarian running.
--
-- NO library_access JOIN: this is the engine describing a root the operator
-- configured, not a person reading. The surface that triggers a write has the
-- ACL.

-- name: GetEditionForSidecar :one
-- The book itself: the edition, and the work it manifests.
--
-- The edition's value wins where it states one, which is the same precedence the
-- catalogue renders by -- an edition that states its own title is described by
-- that title, and one that does not inherits the work's. Resolving it here keeps
-- the sidecar and the book page from disagreeing about what the book is called.
SELECT editions.id AS edition_id,
       works.id AS work_id,
       editions.library_id,
       editions.format,
       COALESCE(editions.title, works.title, '')::text AS title,
       COALESCE(works.subtitle, '')::text AS subtitle,
       COALESCE(works.description, '')::text AS description,
       COALESCE(editions.language, works.language, '')::text AS language,
       editions.abridged,
       COALESCE(editions.publisher, '')::text AS publisher,
       COALESCE(editions.edition_marker, '')::text AS edition_marker,
       editions.release_date,
       works.original_publication_date,
       COALESCE(editions.runtime_seconds, 0)::int AS runtime_seconds,
       COALESCE(editions.page_count, 0)::int AS page_count,
       COALESCE(book_groupings.id, '00000000-0000-0000-0000-000000000000'::uuid) AS grouping_id,
       COALESCE(book_groupings.status, '')::text AS grouping_status
FROM editions
LEFT JOIN edition_works ON edition_works.edition_id = editions.id AND edition_works.ordinal = 0
LEFT JOIN works ON works.id = edition_works.work_id
LEFT JOIN book_groupings ON book_groupings.edition_id = editions.id
WHERE editions.id = sqlc.arg(edition_id);

-- name: ListSidecarPeople :many
-- Everybody credited, from BOTH sides of the work/edition split, in one read.
--
-- Authorship belongs to the work and narration to the edition, so a sidecar that
-- read only one table would describe an audiobook with no narrator or a novel
-- with no author depending on which it chose. The scope column says which table
-- a row came from, because a migration reading this back has to put it back in
-- the same place.
--
-- ALSO_KNOWN_AS IS THE POINT OF THIS QUERY EXISTING AT ALL. A merge
-- leaves one name in the tree and records the other in person_aliases, so the
-- retired spelling exists nowhere on disk. Written here, a library read without
-- FL running can still see that two names are one person -- and an importer can
-- restore the aliases rather than rebuilding the duplicate the merge removed.
SELECT 'work'::text AS scope,
       work_contributors.role,
       work_contributors.ordinal,
       people.id AS person_id,
       people.name,
       people.sort_name,
       COALESCE(aka.names, ARRAY[]::text[])::text[] AS also_known_as
FROM work_contributors
JOIN people ON people.id = work_contributors.person_id
LEFT JOIN LATERAL (
    SELECT array_agg(person_aliases.name ORDER BY person_aliases.name) AS names
    FROM person_aliases WHERE person_aliases.person_id = people.id
) aka ON true
WHERE work_contributors.work_id = sqlc.arg(work_id)
UNION ALL
SELECT 'edition'::text AS scope,
       edition_contributors.role,
       edition_contributors.ordinal,
       people.id AS person_id,
       people.name,
       people.sort_name,
       COALESCE(aka.names, ARRAY[]::text[])::text[] AS also_known_as
FROM edition_contributors
JOIN people ON people.id = edition_contributors.person_id
LEFT JOIN LATERAL (
    SELECT array_agg(person_aliases.name ORDER BY person_aliases.name) AS names
    FROM person_aliases WHERE person_aliases.person_id = people.id
) aka ON true
WHERE edition_contributors.edition_id = sqlc.arg(edition_id)
-- Ordered so the rendered file is byte-identical on every pass. The idempotent
-- write compares rendered bytes, so an unordered read would rewrite 300 files
-- every time the planner changed its mind about row order.
ORDER BY scope, role, ordinal, sort_name, person_id;

-- name: ListSidecarSeries :many
-- Position as the SOURCE wrote it, and its sortable projection beside it.
-- '1-2' and the Japanese volume marks are real values, and a
-- sidecar that normalised them would lose what the source actually said.
SELECT series.id AS series_id, series.name, series.sort_name,
       work_series.position, work_series.position_sort
FROM work_series
JOIN series ON series.id = work_series.series_id
WHERE work_series.work_id = sqlc.arg(work_id)
ORDER BY series.sort_name, work_series.position_sort NULLS LAST, work_series.position;

-- name: ListSidecarIdentifiers :many
-- Provider ids from both sides, scoped the same way the people are.
--
-- These are what makes a restored record the SAME record rather than a lookalike:
-- a rebuilt instance holding the Hardcover id does not have to re-match the book
-- by its title.
SELECT 'work'::text AS scope, scheme, value
FROM work_identifiers WHERE work_id = sqlc.arg(work_id)
UNION ALL
SELECT 'edition'::text AS scope, scheme, value
FROM edition_identifiers WHERE edition_id = sqlc.arg(edition_id)
ORDER BY scope, scheme, value;

-- name: ListSidecarProvenance :many
-- Where every stated value came from, and whether a person locked it.
--
-- THE MOST IMPORTANT THING IN THE FILE, and the least obvious. Without it a
-- restore cannot tell a human's correction from a provider's guess, so it would
-- either discard the corrections or treat every guess as gospel. With it, the
-- ranking a rebuilt instance already implements does the right thing on the
-- first pass.
SELECT entity_kind, field_name, source_kind, source_ref, locked, set_at
FROM field_provenance
WHERE (entity_kind = 'work' AND entity_id = sqlc.arg(work_id))
   OR (entity_kind = 'edition' AND entity_id = sqlc.arg(edition_id))
ORDER BY entity_kind, field_name;

-- name: ListEditionsNeedingSidecar :many
-- Every edition the pass should describe, oldest catalogue entry first.
--
-- CONFIRMED GROUPINGS ONLY. A sidecar is a statement about which files are this
-- book, so an edition whose file set nobody has decided has nothing to state --
-- and writing one would put a guess on disk in the one format that is supposed
-- to be trustworthy.
SELECT editions.id AS edition_id
FROM editions
JOIN book_groupings ON book_groupings.edition_id = editions.id
WHERE book_groupings.status = 'confirmed'
ORDER BY editions.created_at, editions.id;

-- name: CountOtherBooksInFolder :one
-- How many other books hold a file directly in this folder. A folder two books
-- share is no one book's to describe: one metadata.opf there would speak for
-- both, or the second book's would replace the first's.
SELECT count(DISTINCT book_groupings.edition_id)::int
FROM grouping_members
JOIN book_groupings ON book_groupings.id = grouping_members.grouping_id
JOIN media_files ON media_files.id = grouping_members.media_file_id
WHERE regexp_replace(media_files.current_path, '/[^/]+$', '') = sqlc.arg(dir)::text
  AND book_groupings.edition_id <> sqlc.arg(edition_id);
