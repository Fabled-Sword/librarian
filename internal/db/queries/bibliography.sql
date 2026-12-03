-- The bibliography pass (internal/enrich/catalogue.go): which authors to ask
-- about, what the shelf already holds of theirs, and where their books are
-- stored.

-- name: ListAuthorsDue :many
-- Authors whose bibliography has not been settled within the provider's
-- ttl_days, or who still lack a portrait.
--
-- AN AUTHOR IS ASKED ABOUT ONCE THEY HAVE A BOOK ON THE SHELF: credited as
-- author of a work with an edition. The bibliography is what the shelf's
-- books are matched against, so an author with nothing on the shelf has
-- nothing to match. A co-author the pass itself created, credited only on
-- books with no files, is not asked about, so one author's bibliography
-- cannot pull in another's and cascade across Hardcover.
--
-- DUE FOR EITHER OF TWO REASONS. Selecting on bibliography staleness alone
-- would leave `needs_portrait` unread once every author had been checked:
-- a new per-row requirement behind an existing staleness gate is dead code
-- until the gate learns about it. Staleness answers "has this gone off",
-- never "is this missing".
SELECT people.id AS person_id, people.name, people.sort_name,
       COALESCE((
           SELECT person_identifiers.value FROM person_identifiers
           WHERE person_identifiers.person_id = people.id
             AND person_identifiers.scheme = sqlc.arg(provider_code)::text
           LIMIT 1
       ), '')::text AS provider_id,
       -- Whether this author still needs a picture.
       (people.image_asset_id IS NULL)::boolean AS needs_portrait,
       -- WHICH reason made them due, so the pass can fetch a portrait without
       -- re-reading a bibliography. Burroughs is 1,108 books and a
       -- portrait is one JPEG; paying the former for the latter is not a trade
       -- worth making.
       (people.bibliography_checked_at IS NULL
        OR people.bibliography_checked_at < now() - make_interval(days => (
               SELECT providers.ttl_days FROM providers
               WHERE providers.code = sqlc.arg(provider_code)::text)))::boolean
           AS bibliography_due
FROM people
WHERE EXISTS (SELECT 1 FROM work_contributors wc
              JOIN edition_works ew ON ew.work_id = wc.work_id
              WHERE wc.person_id = people.id AND wc.role = 'author')
  AND (people.bibliography_checked_at IS NULL
       OR people.bibliography_checked_at < now() - make_interval(days => (
              SELECT providers.ttl_days FROM providers
              WHERE providers.code = sqlc.arg(provider_code)::text))
       -- Missing a portrait, and not asked about recently. Both halves
       -- matter: without the first every author is due forever, and without
       -- the second every author Hardcover has no picture of is re-asked on
       -- every single pass, since image_asset_id stays NULL either way.
       OR (people.image_asset_id IS NULL
           AND (people.portrait_checked_at IS NULL
                OR people.portrait_checked_at < now() - make_interval(days => (
                       SELECT providers.ttl_days FROM providers
                       WHERE providers.code = sqlc.arg(provider_code)::text)))))
ORDER BY people.name, people.id;

-- name: MarkPortraitChecked :exec
-- We ASKED. Says nothing about whether a picture arrived — image_asset_id
-- answers that, and the two together are what distinguish "there is none"
-- from "we have not looked".
UPDATE people SET portrait_checked_at = now(), updated_at = now()
WHERE id = sqlc.arg(person_id);

-- name: ListOwnedWorksByAuthor :many
-- The books on the shelf credited to one author, with what can identify them to
-- a provider: every edition's ISBN and ASIN, and the provider id already
-- linked, if any.
SELECT works.id AS work_id, works.title,
       COALESCE((
           SELECT array_agg(DISTINCT edition_identifiers.value)
           FROM edition_works
           JOIN edition_identifiers ON edition_identifiers.edition_id = edition_works.edition_id
           WHERE edition_works.work_id = works.id
             AND edition_identifiers.scheme IN ('isbn13', 'isbn10', 'asin', 'audible_asin')
       ), '{}')::text[] AS identifiers,
       COALESCE((
           SELECT work_identifiers.value FROM work_identifiers
           WHERE work_identifiers.work_id = works.id
             AND work_identifiers.scheme = sqlc.arg(provider_code)::text
           LIMIT 1
       ), '')::text AS provider_id
FROM works
WHERE EXISTS (SELECT 1 FROM work_contributors
              WHERE work_contributors.work_id = works.id
                AND work_contributors.person_id = sqlc.arg(person_id)
                AND work_contributors.role = 'author')
  AND EXISTS (SELECT 1 FROM edition_works WHERE edition_works.work_id = works.id)
ORDER BY works.title, works.id;

-- name: GetWorkByProviderID :one
-- The work holding a provider's book, and whether it is on the shelf.
SELECT works.id AS work_id,
       EXISTS (SELECT 1 FROM edition_works WHERE edition_works.work_id = works.id)::boolean AS owned
FROM work_identifiers
JOIN works ON works.id = work_identifiers.work_id
WHERE work_identifiers.scheme = sqlc.arg(scheme) AND work_identifiers.value = sqlc.arg(value);

-- name: ClaimWorkIdentifier :execrows
-- Attaches an identifier to a work unless ANY work already holds it. Zero rows
-- is "taken", not an error: Hardcover lists one ISBN under two books often
-- enough, and AddWorkIdentifier's conflict target would raise on the unique
-- (scheme, value) index and abort the whole chunk.
INSERT INTO work_identifiers (work_id, scheme, value)
VALUES (sqlc.arg(work_id), sqlc.arg(scheme), sqlc.arg(value))
ON CONFLICT DO NOTHING;

-- name: ClaimPersonIdentifier :execrows
-- The same, for a person. Zero rows when another people row already holds the
-- id — two spellings of one author that the shelf never merged.
INSERT INTO person_identifiers (person_id, scheme, value)
VALUES (sqlc.arg(person_id), sqlc.arg(scheme), sqlc.arg(value))
ON CONFLICT DO NOTHING;

-- name: GetPersonByProviderID :one
SELECT person_id FROM person_identifiers
WHERE scheme = sqlc.arg(scheme) AND value = sqlc.arg(value);

-- name: UpsertProviderRecord :one
-- Stores a provider's record and says whether it CHANGED. The CTE reads the row
-- as it stood before this statement, so an unchanged record costs the pass no
-- field writes at all on a refresh.
WITH old AS (
    SELECT payload FROM provider_records
    WHERE provider_code = sqlc.arg(provider_code) AND kind = sqlc.arg(kind)
      AND external_id = sqlc.arg(external_id)
)
INSERT INTO provider_records (provider_code, kind, external_id, payload)
VALUES (sqlc.arg(provider_code), sqlc.arg(kind), sqlc.arg(external_id), sqlc.arg(payload)::jsonb)
ON CONFLICT (provider_code, kind, external_id) DO UPDATE SET
    payload = EXCLUDED.payload,
    fetched_at = now()
RETURNING ((SELECT old.payload FROM old) IS DISTINCT FROM sqlc.arg(payload)::jsonb)::boolean AS changed;

-- name: UpsertCatalogueFacts :exec
-- What a shelf book's record says beyond its details. author_credit is OR'd:
-- a book two authors wrote together is read through both bibliographies, and
-- one of them being credited as Author is enough.
--
-- stale says the record changed since it was last written onto the work, so
-- the adoption step writes it again. A new row is unwritten until it does.
INSERT INTO catalogue_facts (work_id, provider_code, readers, compilation, author_credit,
                             split, languages, applied_at,
                             has_audio, has_ebook, has_physical,
                             audio_seconds, pages, partial, rating, ratings_count,
                             cover_url)
VALUES (sqlc.arg(work_id), sqlc.arg(provider_code), sqlc.arg(readers), sqlc.arg(compilation),
        sqlc.arg(author_credit), sqlc.arg(split), sqlc.arg(languages)::text[], NULL,
        sqlc.arg(has_audio), sqlc.arg(has_ebook), sqlc.arg(has_physical),
        sqlc.narg(audio_seconds), sqlc.narg(pages), sqlc.arg(partial),
        sqlc.narg(rating), sqlc.arg(ratings_count),
        sqlc.arg(cover_url))
ON CONFLICT (work_id) DO UPDATE SET
    applied_at    = CASE WHEN sqlc.arg(stale)::boolean THEN NULL
                         ELSE catalogue_facts.applied_at END,
    provider_code = EXCLUDED.provider_code,
    readers       = EXCLUDED.readers,
    compilation   = EXCLUDED.compilation,
    author_credit = catalogue_facts.author_credit OR EXCLUDED.author_credit,
    split         = EXCLUDED.split,
    languages     = EXCLUDED.languages,
    has_audio     = EXCLUDED.has_audio,
    has_ebook     = EXCLUDED.has_ebook,
    has_physical  = EXCLUDED.has_physical,
    audio_seconds = EXCLUDED.audio_seconds,
    pages         = EXCLUDED.pages,
    partial       = EXCLUDED.partial,
    rating        = EXCLUDED.rating,
    ratings_count = EXCLUDED.ratings_count,
    -- The url only. cover_asset_id and cover_checked_at are the LAZY half
    -- and belong to whoever first looked at the cover, so a
    -- bibliography refresh must not reset them: re-stating the same url would
    -- otherwise discard bytes we already hold. A url that actually CHANGED
    -- clears them, because the stored asset is then a picture of nothing.
    cover_url     = EXCLUDED.cover_url,
    cover_asset_id = CASE WHEN catalogue_facts.cover_url = EXCLUDED.cover_url
                          THEN catalogue_facts.cover_asset_id END,
    cover_checked_at = CASE WHEN catalogue_facts.cover_url = EXCLUDED.cover_url
                            THEN catalogue_facts.cover_checked_at END,
    fetched_at    = now();

-- name: ClearBibliography :exec
-- An author's stored bibliography, emptied before the pass writes it again, so
-- a record the provider no longer lists under them (a stray copy, an empty
-- record, one moved to another author) stops being a candidate.
DELETE FROM bibliography_books
WHERE person_id = sqlc.arg(person_id) AND provider_code = sqlc.arg(provider_code);

-- name: StoreBibliographyBook :exec
-- One book of an author's bibliography: what a shelf book is matched against.
INSERT INTO bibliography_books (provider_code, external_id, person_id, title, readers, identifiers)
VALUES (sqlc.arg(provider_code), sqlc.arg(external_id), sqlc.arg(person_id), sqlc.arg(title),
        sqlc.arg(readers), sqlc.arg(identifiers)::text[])
ON CONFLICT (provider_code, external_id, person_id) DO UPDATE SET
    title       = EXCLUDED.title,
    readers     = EXCLUDED.readers,
    identifiers = EXCLUDED.identifiers;

-- name: GetBookRecord :one
-- A stored book record's payload, for writing it onto the shelf book that
-- takes it.
SELECT payload FROM provider_records
WHERE provider_code = sqlc.arg(provider_code) AND kind = 'book' AND external_id = sqlc.arg(external_id);

-- name: MarkBibliographyChecked :exec
UPDATE people SET bibliography_checked_at = now() WHERE id = sqlc.arg(person_id);

-- name: RenamePersonIfAllowed :execrows
-- The display name a matched provider record gives: "Hyne, C. J. Cutcliffe" reads
-- "C. J. Cutcliffe Hyne". sort_name stays the key the shelf matched on, so a rescan
-- still lands on this row. Refused where a person set the name.
UPDATE people SET name = sqlc.arg(name), updated_at = now()
WHERE id = sqlc.arg(person_id)
  AND name <> sqlc.arg(name)
  AND field_write_allowed('person', sqlc.arg(person_id)::uuid, 'name',
                          'provider', sqlc.arg(provider_code)::text);

-- name: SetWorkReleaseDate :exec
UPDATE works SET original_publication_date = sqlc.narg(release_date), updated_at = now()
WHERE id = sqlc.arg(work_id);

-- name: SetPersonImage :execrows
-- The author's portrait, stored locally and pointed at.
--
-- Guarded on the column still being NULL, which makes it a CLAIM rather than
-- an overwrite: two passes racing the same author both store the bytes
-- (idempotent on their hash in internal/assets) and only the first points the
-- person at them. It also means a portrait somebody replaced by hand is never
-- silently swapped back — the same instinct as field_write_allowed, with no
-- provenance row needed because there is only one writer.
--
-- Clearing image_asset_id is therefore how you ask for a fresh one.
UPDATE people SET image_asset_id = sqlc.arg(asset_id), updated_at = now()
WHERE people.id = sqlc.arg(person_id) AND people.image_asset_id IS NULL;
