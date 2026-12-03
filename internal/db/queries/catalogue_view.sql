-- Covers by work, the shelf search, and whether an account manages any
-- library.
--
-- A book's cover is asked for by its work: the shelf's own picture first,
-- from a library the reader can see, then the one its Hardcover record names,
-- fetched on the first request and kept in the asset store.

-- name: UserManagesAnyLibrary :one
-- Whether this account may manage any library at all: what the session
-- reports, so a client can show a manager's controls.
--
-- Not is_admin, which is the wrong question: admin is for creating libraries
-- and holding provider keys, and an operator who manages every library may
-- not be one.
SELECT EXISTS (
    SELECT 1 FROM library_access
    WHERE library_access.user_id = sqlc.arg(user_id)
      AND library_access.can_manage
)::boolean AS can_manage;

-- name: GetShelfCoverForWork :one
-- A cover THE SHELF HAS for a catalogue book. A picture from the library's own
-- files beats the provider's: it is the edition actually owned, and needs no
-- fetch from anyone.
--
-- ONLY FROM A LIBRARY THIS READER CAN SEE, the scope every shelf read has —
-- the cover of a book in somebody's private library is still their book.
-- The medium, when given, is preferred rather than required: an audiobook
-- want shows the audiobook's square art if there is one, and the ebook's
-- jacket before it shows nothing.
--
-- A SINGLE BOOK'S BEFORE AN OMNIBUS'S. An edition holding several works wears
-- the collection's jacket, which is no one novel's. `alone` says whether this
-- edition holds just this work; when it does not, the caller tries the
-- catalogue's own cover for the work first and keeps this one as the last
-- resort.
SELECT editions.cover_asset_id,
       NOT EXISTS (SELECT 1 FROM edition_works others
                   WHERE others.edition_id = editions.id
                     AND others.work_id <> sqlc.arg(work_id))::boolean AS alone
FROM edition_works
JOIN editions ON editions.id = edition_works.edition_id
JOIN library_access ON library_access.library_id = editions.library_id
                   AND library_access.user_id = sqlc.arg(user_id)
WHERE edition_works.work_id = sqlc.arg(work_id)
  AND editions.cover_asset_id IS NOT NULL
ORDER BY alone DESC, (editions.format = sqlc.arg(medium)::text) DESC, editions.updated_at DESC
LIMIT 1;

-- name: ListBorrowedCoversForEditions :many
-- A cover for each of these editions that has none of its own, taken from
-- another edition of the SAME BOOK: an audiobook with no art beside its
-- ebook's jacket reads as a missing book rather than as one book in two
-- formats.
--
-- ONLY FROM A LIBRARY THIS READER CAN SEE, as GetShelfCoverForWork: a picture
-- from somebody's private library is still their book.
--
-- ONLY BETWEEN SINGLE BOOKS. An omnibus is one edition of three works; its
-- cover is not any one novel's, and a novel's is not the omnibus's. So both
-- sides must be an edition of exactly one work.
--
-- The same format is preferred when there are several (a second audiobook's
-- square art over an ebook's jacket), then the newest.
SELECT DISTINCT ON (mine.edition_id)
       mine.edition_id, other.cover_asset_id
FROM edition_works mine
JOIN editions me ON me.id = mine.edition_id
JOIN edition_works theirs ON theirs.work_id = mine.work_id
                         AND theirs.edition_id <> mine.edition_id
JOIN editions other ON other.id = theirs.edition_id
JOIN library_access ON library_access.library_id = other.library_id
                   AND library_access.user_id = sqlc.arg(user_id)
WHERE mine.edition_id = ANY(sqlc.arg(edition_ids)::uuid[])
  AND me.cover_asset_id IS NULL
  AND other.cover_asset_id IS NOT NULL
  AND NOT EXISTS (SELECT 1 FROM edition_works x
                   WHERE x.edition_id = mine.edition_id AND x.work_id <> mine.work_id)
  AND NOT EXISTS (SELECT 1 FROM edition_works y
                   WHERE y.edition_id = theirs.edition_id AND y.work_id <> theirs.work_id)
ORDER BY mine.edition_id, (other.format = me.format) DESC, other.updated_at DESC;

-- name: GetEditionCoverForUser :one
-- One book's own cover, and the work to fall back to when it has none — for
-- the review cards, which are about an edition rather than a catalogue book.
-- No row when the reader cannot see the book's library.
SELECT editions.cover_asset_id,
       (SELECT edition_works.work_id FROM edition_works
         WHERE edition_works.edition_id = editions.id
         ORDER BY edition_works.work_id LIMIT 1) AS work_id
FROM editions
JOIN library_access ON library_access.library_id = editions.library_id
                   AND library_access.user_id = sqlc.arg(user_id)
WHERE editions.id = sqlc.arg(edition_id);

-- name: GetCatalogueCover :one
-- What is known about one catalogue book's cover: the provider's URL, the
-- asset if anybody has already fetched it, and when we last tried.
--
-- Three columns because there are three states and a handler has to tell them
-- apart: a cover already here (serve it), a cover known but never fetched
-- (fetch it), and a cover whose fetch failed recently (do not hammer it).
SELECT COALESCE(catalogue_facts.cover_url, '')::text AS cover_url,
       catalogue_facts.cover_asset_id,
       catalogue_facts.cover_checked_at
FROM catalogue_facts
WHERE catalogue_facts.work_id = sqlc.arg(work_id);

-- name: SetCatalogueCoverAsset :exec
-- The bytes landed. Marks the attempt at the same time, so one statement
-- leaves the row in a state that cannot be half-right.
UPDATE catalogue_facts
SET cover_asset_id = sqlc.arg(asset_id), cover_checked_at = now()
WHERE work_id = sqlc.arg(work_id);

-- name: GetProviderCover :one
-- A provider's cover by its own id: the url once known, the asset once
-- fetched, and when it was last tried.
SELECT cover_url, asset_id, checked_at
FROM provider_covers
WHERE provider_code = sqlc.arg(provider_code) AND external_id = sqlc.arg(external_id);

-- name: RecordProviderCover :exec
-- An attempt at a provider's cover: the url it named and the asset it became,
-- either of which may be empty when the provider had no picture.
INSERT INTO provider_covers (provider_code, external_id, cover_url, asset_id, checked_at)
VALUES (sqlc.arg(provider_code), sqlc.arg(external_id), sqlc.arg(cover_url), sqlc.narg(asset_id), now())
ON CONFLICT (provider_code, external_id) DO UPDATE
SET cover_url = EXCLUDED.cover_url, asset_id = EXCLUDED.asset_id, checked_at = now();

-- name: GetWorkHardcoverID :one
-- The Hardcover book a catalogue book is, for its cover when the catalogue's
-- facts name none. '' when it has no Hardcover id.
SELECT COALESCE((SELECT wi.value FROM work_identifiers wi
                 WHERE wi.work_id = sqlc.arg(work_id) AND wi.scheme = 'hardcover'
                 ORDER BY wi.value LIMIT 1), '')::text AS hardcover_id;

-- name: MarkCatalogueCoverChecked :exec
-- We tried and got nothing. Without this a dead URL is re-fetched on every
-- page view of that author, as portraits would be one table over.
UPDATE catalogue_facts SET cover_checked_at = now()
WHERE work_id = sqlc.arg(work_id);

-- name: SearchShelfEditions :many
-- The navbar's "On your shelf": editions this reader can open whose
-- words are all found in the work's title or authors, the edition's OWN title,
-- or anyone credited on the edition. The last two are what a work search
-- cannot answer: a collection is found by its own name (The Mad King is
-- no work's title), and an audiobook by who reads it.
--
-- ONE ROW PER BOOK IN EACH LIBRARY, so each format is still its own
-- row and opens its own page, but "Barsoom" no longer spends three
-- of eight rows on A Princess of Mars. The copy is chosen among those that
-- MATCHED, by edition_on_shelf's ranking: a search for a GraphicAudio
-- narrator finds that production even where the shelf shows the plain one.
-- An omnibus and a part of a split release are rows of their own, as on the
-- shelf. Same ACL join and language rule as the shelf.
SELECT hit.edition_id, hit.format, hit.work_id, hit.title, hit.authors, hit.narrators
FROM (
    SELECT DISTINCT ON (works.id, editions.library_id,
                        CASE WHEN editions.part_index IS NOT NULL
                               OR EXISTS (SELECT 1 FROM edition_works x
                                           WHERE x.edition_id = editions.id AND x.ordinal > 0)
                             THEN editions.id END)
           editions.id AS edition_id, editions.format, works.id AS work_id,
           COALESCE(editions.title, works.title)::text AS title,
           COALESCE(editions.sort_title, works.sort_title)::text AS sort_title,
           work_author_names(works.id)::text[] AS authors,
           COALESCE((SELECT array_agg(people.name ORDER BY ec.ordinal)
                       FROM edition_contributors ec JOIN people ON people.id = ec.person_id
                      WHERE ec.edition_id = editions.id AND ec.role = 'narrator'), '{}')::text[] AS narrators
    FROM editions
    JOIN edition_works ON edition_works.edition_id = editions.id AND edition_works.ordinal = 0
    JOIN works ON works.id = edition_works.work_id
    JOIN library_access ON library_access.library_id = editions.library_id
                       AND library_access.user_id = sqlc.arg(user_id)
    WHERE cardinality(sqlc.arg(words)::text[]) > 0
      AND user_reads_language(sqlc.arg(user_id)::uuid, editions.language)
      AND NOT EXISTS (
        SELECT 1 FROM unnest(sqlc.arg(words)::text[]) AS w(word)
         WHERE lower(works.title) NOT LIKE '%' || w.word || '%'
           AND lower(COALESCE(editions.title, '')) NOT LIKE '%' || w.word || '%'
           AND NOT EXISTS (SELECT 1 FROM work_contributors wc
                             JOIN people ON people.id = wc.person_id
                            WHERE wc.work_id = works.id AND wc.role = 'author'
                              AND lower(people.name) LIKE '%' || w.word || '%')
           AND NOT EXISTS (SELECT 1 FROM edition_contributors ec
                             JOIN people ON people.id = ec.person_id
                            WHERE ec.edition_id = editions.id
                              AND lower(people.name) LIKE '%' || w.word || '%'))
    -- The DISTINCT ON key, then edition_on_shelf's ranking: begun or
    -- finished, then plain, then first to arrive.
    ORDER BY works.id, editions.library_id,
             CASE WHEN editions.part_index IS NOT NULL
                    OR EXISTS (SELECT 1 FROM edition_works x
                                WHERE x.edition_id = editions.id AND x.ordinal > 0)
                  THEN editions.id END,
             (EXISTS (SELECT 1 FROM reading_positions rp
                       WHERE rp.user_id = sqlc.arg(user_id) AND rp.edition_id = editions.id)
              OR EXISTS (SELECT 1 FROM finished_records f
                          WHERE f.user_id = sqlc.arg(user_id) AND f.edition_id = editions.id)) DESC,
             COALESCE(editions.edition_marker, '') <> '',
             editions.created_at, editions.id
) hit
ORDER BY (lower(hit.title) LIKE (sqlc.arg(words)::text[])[1] || '%') DESC,
         hit.sort_title, hit.format, hit.edition_id
LIMIT sqlc.arg(page_limit);
