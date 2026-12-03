-- name: UpsertSeriesByName :one
-- Find or create a series, keyed on the normalised name.
--
-- sort_name holds grouping.NormalizeTitle's key rather than a display string,
-- and the unique index on it is what makes this an upsert at all. Three
-- directories spelling "Alice's Adventures in Wonderland" three ways
-- resolve to one row.
--
-- DO UPDATE assigning sort_name to itself, the same trick as UpsertAsset: DO
-- NOTHING returns no row, which would make the ordinary case — we already have
-- this series — look identical to a failure and force a second SELECT.
--
-- The FIRST spelling seen keeps the display name. Overwriting `name` on every
-- conflict would make it depend on directory walk order, so the same library
-- would render a different series name from one scan to the next.
INSERT INTO series (name, sort_name)
VALUES (sqlc.arg(name), sqlc.arg(sort_name))
ON CONFLICT (sort_name) DO UPDATE SET sort_name = series.sort_name
RETURNING *;

-- name: AddWorkSeries :exec
-- Place a work in a series.
--
-- DO NOTHING on conflict because the primary key is (work_id, series_id,
-- position) and a rescan re-derives the same triple every time. A book whose
-- position CHANGES gains a second row rather than moving — that is the schema's
-- choice, and it is right for a collection occupying several slots in one
-- series. Cleaning up a position that was genuinely wrong is the metadata
-- editor's job, not the scanner's.
INSERT INTO work_series (work_id, series_id, position, position_sort)
VALUES (sqlc.arg(work_id), sqlc.arg(series_id), sqlc.arg(position),
        sqlc.narg(position_sort))
ON CONFLICT (work_id, series_id, position) DO NOTHING;

-- name: ListSeriesForWork :many
-- Which series this book belongs to, and where in them.
--
-- Ordered as the shelf orders series, by sort name then id, so a book in two
-- series renders the same way everywhere.
-- No ACL: a series is not library-scoped, and the caller has already been
-- gated on the edition that reached this work.
SELECT sqlc.embed(series), work_series.position, work_series.position_sort
FROM work_series
JOIN series ON series.id = work_series.series_id
WHERE work_series.work_id = sqlc.arg(work_id)
ORDER BY series.sort_name, series.id, work_series.position_sort NULLS LAST;

-- name: ListEditionsInSeries :many
-- The books of one series that this caller can actually see.
--
-- ACL by the same structural JOIN as the rest of the catalogue, so a series
-- spanning two libraries shows only the half the caller has access to rather
-- than 404ing or leaking a title.
--
-- NULLS LAST on position_sort: a book filed in a series with no stated
-- position is real — `H. G. Wells/Tono-Bungay/Kipps` is one — and belongs at
-- the end rather than in front of book 1.
--
-- edition_works.ordinal = 0 keeps this one row per edition, the same way
-- ListEditionsForUser does; the partial unique index guarantees it matches at
-- most once.
SELECT sqlc.embed(editions), sqlc.embed(works),
       COALESCE(editions.title, works.title)::text AS display_title,
       work_series.position,
       (EXISTS (SELECT 1 FROM finished_records f
                 WHERE f.edition_id = editions.id
                   AND f.user_id = sqlc.arg(user_id)))::bool AS finished
FROM work_series
JOIN works ON works.id = work_series.work_id
JOIN edition_works ON edition_works.work_id = works.id AND edition_works.ordinal = 0
JOIN editions ON editions.id = edition_works.edition_id
JOIN library_access ON library_access.library_id = editions.library_id
                   AND library_access.user_id = sqlc.arg(user_id)
WHERE work_series.series_id = sqlc.arg(series_id)
  -- Only books in a language this person reads; unknown shows.
  AND user_reads_language(sqlc.arg(user_id)::uuid, editions.language)
  -- One format when asked: the strip under an ebook lists ebooks.
  -- Filtered here and not by the client, so the page limit is spent on the
  -- format shown rather than halved between two.
  AND (sqlc.narg(format)::text IS NULL OR editions.format = sqlc.narg(format)::text)
ORDER BY work_series.position_sort NULLS LAST, works.sort_title
LIMIT sqlc.arg(page_limit);

-- name: RemovePlaceholderWorkSeries :execrows
-- Takes a work out of series whose NAME is a tag writer's placeholder echo
-- ("eries", "series" — see grouping.PlaceholderSpellings).
--
-- The exception to AddWorkSeries' rule that cleaning a wrong series is the
-- metadata editor's job, and a narrow one: a series called ERIES is not a
-- judgement anybody could disagree with, and scanning can file one but could
-- never take it back. Only the placeholder name is matched, so a series a
-- person added by hand is out of reach of this statement by construction.
--
-- And a work whose series the file may not restate is refused outright, whatever
-- it is called: it is locked, or a more trusted source than the
-- file answered (field_write_allowed). Removing a link is what makes the
-- caller re-place the book from its folder, and the folder's guess must never be
-- added back beside a better answer.
DELETE FROM work_series
USING series
WHERE work_series.series_id = series.id
  AND work_series.work_id = sqlc.arg(work_id)
  AND lower(btrim(series.name)) = ANY(sqlc.arg(placeholders)::text[])
  AND field_write_allowed('work', sqlc.arg(work_id)::uuid, 'series', 'filetag', '');

-- name: DeleteUnusedPlaceholderSeries :exec
-- The placeholder series row itself, once nothing is filed in it — otherwise
-- the series list keeps offering ERIES with no books.
DELETE FROM series
WHERE lower(btrim(series.name)) = ANY(sqlc.arg(placeholders)::text[])
  AND NOT EXISTS (SELECT 1 FROM work_series WHERE work_series.series_id = series.id);

-- name: ListWorksWantingSeries :many
-- Works whose series a provider could still improve, with what a provider needs
-- to find them.
--
-- The provider lookup's worklist (internal/enrich). Under the trust ranking
-- a provider's answer REPLACES a series the folder or sidecar gave, so
-- this is no longer "works with no series". It is every work except:
--   - one whose series is locked, which every correction is — including a
--     person who took a book OUT of every series, which leaves no work_series
--     row but does leave provenance saying so. A person who UNLOCKS the field
--     has handed it back, and it returns to the list;
--   - one already answered by the most trusted provider for series, which has
--     nothing left to improve. A work a lesser provider answered stays on the
--     list, so Hardcover can still replace OpenLibrary's answer.
--
-- work_id narrows it to one work, which is how the writer re-asks the question
-- inside its own transaction: a person may have set the series in the minutes a
-- provider took to answer.
--
-- ISBNs from every edition of the work: the audiobook's and the EPUB's are the
-- same book to a provider.
SELECT works.id AS work_id, works.title,
       COALESCE((
           SELECT array_agg(people.name ORDER BY work_contributors.ordinal)
           FROM work_contributors
           JOIN people ON people.id = work_contributors.person_id
           WHERE work_contributors.work_id = works.id AND work_contributors.role = 'author'
       ), '{}')::text[] AS authors,
       COALESCE((
           SELECT array_agg(DISTINCT edition_identifiers.value)
           FROM edition_works
           JOIN edition_identifiers ON edition_identifiers.edition_id = edition_works.edition_id
           WHERE edition_works.work_id = works.id
             AND edition_identifiers.scheme IN ('isbn13', 'isbn10')
       ), '{}')::text[] AS isbns
FROM works
WHERE NOT EXISTS (
      SELECT 1 FROM field_provenance
      WHERE field_provenance.entity_kind = 'work'
        AND field_provenance.entity_id = works.id
        AND field_provenance.field_name = 'series'
        AND (field_provenance.locked
             OR source_rank('series', field_provenance.source_kind, field_provenance.source_ref)
                <= (SELECT min(field_priorities.rank) FROM field_priorities
                    WHERE field_priorities.field_name = 'series'
                      AND field_priorities.source_kind = 'provider'))
  )
  -- A book on the shelf. A catalogue work nobody owns took its series from the
  -- bibliography it came in, and asking again about thousands of them
  -- would spend the provider's rate limit on books no one can open.
  AND EXISTS (SELECT 1 FROM edition_works WHERE edition_works.work_id = works.id)
  AND (sqlc.narg(work_id)::uuid IS NULL OR works.id = sqlc.narg(work_id)::uuid)
ORDER BY works.title, works.id;

-- name: SearchSeriesForUser :many
-- Series whose name contains the query, for the edit dialog's autofill and
-- the navbar's search: typing "Pellucidar" offers the series already on the
-- shelf rather than letting a second one be created beside it.
--
-- Only series holding at least one book the caller can see, by the same
-- library_access JOIN as the rest of the shelf: a series name is a title, and
-- a reader must not learn the titles of a library they have no access to.
--
-- Each with its lead author (series_lead), the name the navbar's search
-- shows beside it.
--
-- Names that START with the query first, then by name, so "Tarzan" ranks above
-- "The Son of Tarzan" for someone typing "Tarzan".
SELECT hit.id, hit.name, hit.books,
       COALESCE(lead.id, '00000000-0000-0000-0000-000000000000'::uuid)::uuid AS person_id,
       COALESCE(lead.name, '')::text AS author_name
FROM (
    SELECT series.id, series.name, count(DISTINCT work_series.work_id)::int AS books
    FROM series
    JOIN work_series ON work_series.series_id = series.id
    JOIN edition_works ON edition_works.work_id = work_series.work_id
    JOIN editions ON editions.id = edition_works.edition_id
    JOIN library_access ON library_access.library_id = editions.library_id
                       AND library_access.user_id = sqlc.arg(user_id)
    WHERE series.name ILIKE '%' || sqlc.arg(query)::text || '%'
    GROUP BY series.id, series.name
    ORDER BY (series.name ILIKE sqlc.arg(query)::text || '%') DESC, series.name
    LIMIT sqlc.arg(page_limit)
) hit
LEFT JOIN people lead ON lead.id = series_lead(sqlc.arg(user_id)::uuid, hit.id)
ORDER BY (hit.name ILIKE sqlc.arg(query)::text || '%') DESC, hit.name;

-- name: GetSeriesForUser :one
-- One series as its page heads it: its name and its lead author for this
-- reader (series_lead). NoRows for an id that names no series; whether the
-- reader may see any of it is ListSeriesVolumes' answer.
SELECT series.id, series.name,
       COALESCE(lead.id, '00000000-0000-0000-0000-000000000000'::uuid)::uuid AS person_id,
       COALESCE(lead.name, '')::text AS author_name
FROM series
LEFT JOIN people lead ON lead.id = series_lead(sqlc.arg(user_id)::uuid, series.id)
WHERE series.id = sqlc.arg(series_id);

-- name: ListSeriesVolumes :many
-- A series in reading order, for its page: one row per place in the series
-- and copy on the shelf that holds it. A work filed at two places is at both;
-- an omnibus is a copy of each work it holds, so it appears at every place
-- those works stand, and holds_works says it is more than one book. Places
-- without a number sort after those with one, by title.
--
-- Every copy is one this reader can open (library_access), in a language
-- they read, and on the shelf, as the shelf itself lists them; a place with
-- no such copy is not shown. The rows come in reading order, then format.
SELECT sqlc.embed(editions),
       work_series.work_id,
       works.title AS work_title,
       work_series.position,
       -- The position as a number, so the page can set the series' gaps
       -- between its books; numbered is false for a place with none.
       (work_series.position_sort IS NOT NULL)::bool AS numbered,
       COALESCE(work_series.position_sort, 0)::float8 AS position_sort,
       COALESCE(editions.title, works.title)::text AS display_title,
       (SELECT count(*) FROM edition_works held WHERE held.edition_id = editions.id)::int AS holds_works,
       edition_reading_state(sqlc.arg(user_id)::uuid, editions.id) AS reading_state,
       COALESCE((SELECT rp.progress_pct FROM reading_positions rp
                 WHERE rp.user_id = sqlc.arg(user_id) AND rp.edition_id = editions.id), 0)::numeric AS progress_pct
FROM work_series
JOIN works ON works.id = work_series.work_id
JOIN edition_works ON edition_works.work_id = works.id
JOIN editions ON editions.id = edition_works.edition_id
JOIN library_access ON library_access.library_id = editions.library_id
                   AND library_access.user_id = sqlc.arg(user_id)
WHERE work_series.series_id = sqlc.arg(series_id)
  AND user_reads_language(sqlc.arg(user_id)::uuid, editions.language)
  AND edition_on_shelf(sqlc.arg(user_id)::uuid, editions.id)
ORDER BY work_series.position_sort NULLS LAST, works.sort_title, work_series.work_id,
         work_series.position, editions.format, editions.id
LIMIT 2000;

-- name: ListOtherSeriesOfWorks :many
-- The other series these works are also filed in, for a series page's "also
-- part of": a world's series and its sub-series share their books. The works
-- are the ones the page shows, so a series is named here only for a book the
-- reader can see.
SELECT DISTINCT series.id, series.name, series.sort_name
FROM work_series
JOIN series ON series.id = work_series.series_id
WHERE work_series.work_id = ANY(sqlc.arg(work_ids)::uuid[])
  AND work_series.series_id <> sqlc.arg(series_id)
ORDER BY series.sort_name, series.id;

-- name: ListSeriesSlots :many
-- A series' gaps, in reading order: the places Hardcover lists with no
-- book on the shelf matched to the record at them. A book filed at another
-- position than Hardcover gives it still fills its own record's slot. The page
-- also leaves out any place the reader holds a book at.
SELECT series_slots.position,
       series_slots.position_sort::float8 AS position_sort,
       series_slots.title,
       provider_covers.asset_id AS cover_asset_id
FROM series_slots
LEFT JOIN provider_covers ON provider_covers.provider_code = series_slots.provider_code
                         AND provider_covers.external_id = series_slots.external_id
WHERE series_slots.series_id = sqlc.arg(series_id)
  AND NOT EXISTS (
      SELECT 1 FROM work_series
      JOIN work_identifiers ON work_identifiers.work_id = work_series.work_id
                           AND work_identifiers.scheme = series_slots.provider_code
                           AND work_identifiers.value = series_slots.external_id
      WHERE work_series.series_id = series_slots.series_id
  )
ORDER BY series_slots.position_sort;
