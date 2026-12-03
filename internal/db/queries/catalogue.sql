-- name: ListEditionsForUser :many
-- The catalogue's primary read. Every row is gated by the library_access
-- JOIN, so this cannot return an edition the caller may not see — the
-- scoping is structural rather than a WHERE clause someone can forget.
--
-- This is also why editions.library_id is denormalised: without it this
-- JOIN would have to run through book_groupings -> grouping_members ->
-- media_files -> root_folders on every list and every search.
--
-- `ordinal = 0` on the edition_works join is what keeps this ONE ROW PER
-- EDITION now that an edition can hold several works. Without it a 5-novella
-- collection would appear five times in the catalogue. The partial unique
-- index edition_works_primary guarantees the join matches at most once.
--
-- And edition_on_shelf makes it one row per BOOK in each library:
-- two copies of one book in one library are one card.
-- `finished` rather than a date or a count: browsing a shelf of 400 books asks
-- "which of these have I read", and answering it per card is the difference
-- between a shelf and a list you have to open one book at a time to use. The
-- exact history belongs on the detail page, which asks a different question.
-- finished_records is keyed (user_id, edition_id, finished_at), so this EXISTS
-- rides the primary key.
SELECT sqlc.embed(editions), sqlc.embed(works),
       COALESCE(editions.title, works.title)::text           AS display_title,
       COALESCE(editions.sort_title, works.sort_title)::text AS display_sort_title,
       (EXISTS (SELECT 1 FROM finished_records f
                 WHERE f.edition_id = editions.id
                   AND f.user_id = sqlc.arg(user_id)))::bool AS finished
FROM editions
JOIN edition_works ON edition_works.edition_id = editions.id AND edition_works.ordinal = 0
JOIN works ON works.id = edition_works.work_id
JOIN library_access ON library_access.library_id = editions.library_id
                   AND library_access.user_id = sqlc.arg(user_id)
WHERE (sqlc.narg(library_id)::uuid IS NULL OR editions.library_id = sqlc.narg(library_id)::uuid)
  -- Only books in a language this person reads; unknown shows.
  AND user_reads_language(sqlc.arg(user_id)::uuid, editions.language)
  -- One card per book in a library: its other copies are on its page.
  AND edition_on_shelf(sqlc.arg(user_id)::uuid, editions.id)
  -- Where this reader stands with it ('unread', 'in_progress', 'finished',
  -- 'gave_up'); '' is every book.
  AND (sqlc.arg(reading_state)::text = ''
       OR edition_reading_state(sqlc.arg(user_id)::uuid, editions.id) = sqlc.arg(reading_state)::text)
-- The sort is one of 'title', 'author', 'added', 'released' or 'length'. Each
-- CASE is NULL for every row unless its sort is chosen, so the title order
-- under it is the tiebreak for all of them.
--
-- added: newest first. An edition's created_at is when the book first entered
-- the library; a rescan never recreates one, and a merge keeps the survivor's.
-- released: newest first, the copy's release date, else the work's first
-- publication. length: longest first, in hours for an audiobook and pages for
-- an ebook (a library holds one medium). author: the first credited author's
-- sort name, A to Z.
--
-- editions.id LAST as a total tiebreak. Without it two editions alike in
-- title and format have no defined order, and this is OFFSET-paged — an
-- undefined order lets one card appear on two pages while another appears on
-- none. Three editions of The Monster Men are all titled "The Monster Men".
ORDER BY
    CASE WHEN sqlc.arg(sort)::text = 'added' THEN editions.created_at END DESC NULLS LAST,
    CASE WHEN sqlc.arg(sort)::text = 'released'
         THEN COALESCE(editions.release_date, works.original_publication_date) END DESC NULLS LAST,
    CASE WHEN sqlc.arg(sort)::text = 'length'
         THEN COALESCE(editions.runtime_seconds, editions.page_count) END DESC NULLS LAST,
    CASE WHEN sqlc.arg(sort)::text = 'author'
         THEN (SELECT people.sort_name FROM work_contributors
               JOIN people ON people.id = work_contributors.person_id
               WHERE work_contributors.work_id = works.id AND work_contributors.role = 'author'
               ORDER BY work_contributors.ordinal, people.sort_name
               LIMIT 1) END NULLS LAST,
    display_sort_title, editions.format, editions.id
LIMIT sqlc.arg(page_limit) OFFSET sqlc.arg(page_offset);

-- name: CountEditionsForUser :one
-- The number of cards the shelf can show. The edition_works join is
-- ListEditionsForUser's: without it an edition the scanner never finished —
-- no work, so never listed — would be counted, and the count would sit
-- above fewer cards.
SELECT count(*)::bigint AS total
FROM editions
JOIN edition_works ON edition_works.edition_id = editions.id AND edition_works.ordinal = 0
JOIN library_access ON library_access.library_id = editions.library_id
                   AND library_access.user_id = sqlc.arg(user_id)
WHERE (sqlc.narg(library_id)::uuid IS NULL OR editions.library_id = sqlc.narg(library_id)::uuid)
  -- Only books in a language this person reads; unknown shows.
  AND user_reads_language(sqlc.arg(user_id)::uuid, editions.language)
  -- One card per book in a library: its other copies are on its page.
  AND edition_on_shelf(sqlc.arg(user_id)::uuid, editions.id)
  AND (sqlc.arg(reading_state)::text = ''
       OR edition_reading_state(sqlc.arg(user_id)::uuid, editions.id) = sqlc.arg(reading_state)::text);

-- name: GetEditionForUser :one
-- The explicit ::timestamptz and ::int are for sqlc, not for Postgres: without
-- them it declines to infer a type through the aggregate and generates
-- interface{}, which the handler cannot use without a type assertion that can
-- panic. Same lesson as ListCoverCandidates.
SELECT sqlc.embed(editions), sqlc.embed(works),
       COALESCE(editions.title, works.title)::text           AS display_title,
       COALESCE(editions.sort_title, works.sort_title)::text AS display_sort_title,
       (SELECT max(f.finished_at) FROM finished_records f
         WHERE f.edition_id = editions.id
           AND f.user_id = sqlc.arg(user_id))::timestamptz AS finished_at,
       (SELECT count(*) FROM finished_records f
         WHERE f.edition_id = editions.id
           AND f.user_id = sqlc.arg(user_id))::int AS times_finished
FROM editions
JOIN edition_works ON edition_works.edition_id = editions.id AND edition_works.ordinal = 0
JOIN works ON works.id = edition_works.work_id
JOIN library_access ON library_access.library_id = editions.library_id
                   AND library_access.user_id = sqlc.arg(user_id)
WHERE editions.id = sqlc.arg(edition_id);

-- name: ListWorkEditionsForUser :many
-- A work is visible if ANY of its editions is, and a user sees only the
-- editions in libraries they hold. Someone with ebook access only gets the
-- EPUB edition of a book whose audiobook they cannot reach — correct, and
-- it falls out of scoping on the edition rather than on the work.
--
-- This reaches editions through edition_works with NO ordinal filter: a
-- novella's page must list the collection that contains it, not just the
-- standalone release.
SELECT sqlc.embed(editions), edition_works.ordinal
FROM editions
JOIN edition_works ON edition_works.edition_id = editions.id
JOIN library_access ON library_access.library_id = editions.library_id
                   AND library_access.user_id = sqlc.arg(user_id)
WHERE edition_works.work_id = sqlc.arg(work_id)
ORDER BY editions.format, editions.release_date NULLS LAST;

-- name: CreateWork :one
INSERT INTO works (title, sort_title, subtitle, description, language, original_publication_date)
VALUES (sqlc.arg(title), sqlc.arg(sort_title), sqlc.narg(subtitle),
        sqlc.narg(description), sqlc.narg(language), sqlc.narg(original_publication_date))
RETURNING *;

-- name: CreateEdition :one
-- title/sort_title stay NULL for the ordinary single-work edition, which then
-- renders under its work's name. A collection sets them; that is the only
-- place the omnibus name can live without overwriting a work.
--
-- edition_marker and the part pair come from the directory NAME, parsed rather
-- than guessed at — see grouping.ParseName. They are what
-- keeps the marker out of the title: three editions of The Monster Men are all called
-- "The Monster Men", and what tells them apart is "GraphicAudio", "Dramatized
-- Adaptation" or nothing.
INSERT INTO editions (library_id, format, title, sort_title, publisher, release_date,
                      language, abridged, runtime_seconds, page_count, word_count,
                      edition_marker, part_index, part_count)
VALUES (sqlc.arg(library_id), sqlc.arg(format), sqlc.narg(title), sqlc.narg(sort_title),
        sqlc.narg(publisher), sqlc.narg(release_date), sqlc.narg(language),
        sqlc.arg(abridged), sqlc.narg(runtime_seconds), sqlc.narg(page_count),
        sqlc.narg(word_count), sqlc.narg(edition_marker),
        sqlc.narg(part_index), sqlc.narg(part_count))
RETURNING *;

-- name: AddEditionWork :exec
-- Attach a work to an edition. ordinal 0 is the primary; a second work at
-- ordinal 0 is refused by edition_works_primary rather than silently
-- producing an edition that lists twice in the catalogue.
INSERT INTO edition_works (edition_id, work_id, ordinal, start_kind, start_value)
VALUES (sqlc.arg(edition_id), sqlc.arg(work_id), sqlc.arg(ordinal),
        sqlc.narg(start_kind), sqlc.narg(start_value))
ON CONFLICT (edition_id, work_id) DO UPDATE SET
    ordinal     = EXCLUDED.ordinal,
    start_kind  = EXCLUDED.start_kind,
    start_value = EXCLUDED.start_value;

-- name: AddEditionIdentifier :one
-- ON CONFLICT DO NOTHING on the composite PK: re-import of the same
-- identifier is a no-op. A COLLISION on the (scheme, value) unique index is
-- a different thing entirely and is allowed to raise — that is a provider
-- handing us one ISBN for two editions, and it should be loud.
--
-- A caveat: a shared ASIN does NOT mean two directories are the same
-- edition. One ASIN can span two halves of a single book. Nothing here may be read as
-- authority to merge or delete.
-- CONFLICT IS RESOLVED ON (scheme, value), NOT ON THE PRIMARY KEY, and that is
-- the whole fix. edition_identifiers carries BOTH a PK of (edition_id, scheme,
-- value) and a GLOBAL unique index on (scheme, value). Handling only the PK
-- meant a collision with a DIFFERENT edition raised — and a raise ABORTS THE
-- TRANSACTION. The caller caught it, decided it was survivable, and issued the
-- next statement on a dead transaction, which failed with 25P02 and reported
-- that instead of the real cause. Whole batches of directories failed that way
-- in one scan and every one of them named the wrong error.
--
-- Postgres cannot continue past a constraint violation inside a transaction
-- without a SAVEPOINT. So the violation must not happen: this resolves the
-- conflict and RETURNS THE OWNER, and the caller compares. A collision is still
-- loud, it is just reported rather than thrown.
INSERT INTO edition_identifiers (edition_id, scheme, value)
VALUES (sqlc.arg(edition_id), sqlc.arg(scheme), sqlc.arg(value))
ON CONFLICT (scheme, value)
    -- A no-op write, present only so RETURNING yields the existing row rather
    -- than nothing. DO NOTHING returns no rows and cannot tell "already ours"
    -- from "belongs to another edition", which is the one thing we need to know.
    DO UPDATE SET scheme = edition_identifiers.scheme
RETURNING edition_id;

-- name: AddWorkIdentifier :exec
INSERT INTO work_identifiers (work_id, scheme, value)
VALUES (sqlc.arg(work_id), sqlc.arg(scheme), sqlc.arg(value))
ON CONFLICT (work_id, scheme, value) DO NOTHING;

-- name: ListEditionsWithoutPrimaryWork :many
-- Consistency check for the invariant the schema cannot express: every
-- edition must have exactly one ordinal-0 row. The unique index enforces
-- "at most one"; this finds the editions with none — a scanner that created
-- an edition and failed before attaching its work, or a ghost directory with
-- metadata and no book.
SELECT sqlc.embed(editions)
FROM editions
WHERE NOT EXISTS (
    SELECT 1 FROM edition_works
    WHERE edition_works.edition_id = editions.id
      AND edition_works.ordinal = 0
);

-- name: ListEditionSummariesForUser :many
-- Names for editions a catalogue check found by id.
--
-- ACL-scoped: an edition in a library this user cannot see returns no row, and
-- the caller counts the absence instead of naming the book. The checks
-- themselves are unscoped ("is the engine broken"); only the names are private.
--
-- LEFT JOINs to the work, because one of the checks exists to find editions
-- that HAVE no work — an inner join would hide exactly the books it reports.
-- has_page is the same fact put to use: GetEditionForUser needs that ordinal-0
-- row, so a book without one has no page to link to.
SELECT editions.id, editions.library_id, libraries.name AS library_name,
       COALESCE(editions.title, works.title, '')::text AS display_title,
       (edition_works.edition_id IS NOT NULL)::boolean AS has_page
FROM editions
JOIN libraries ON libraries.id = editions.library_id
JOIN library_access ON library_access.library_id = editions.library_id
                   AND library_access.user_id = sqlc.arg(user_id)
LEFT JOIN edition_works ON edition_works.edition_id = editions.id
                       AND edition_works.ordinal = 0
LEFT JOIN works ON works.id = edition_works.work_id
WHERE editions.id = ANY(sqlc.arg(edition_ids)::uuid[]);

-- name: ListEditionIdentifiers :many
-- The ISBNs and ASINs filed against one edition, for the book page.
--
-- Many sidecars carry an ISBN or an ASIN, and none of them
-- reached a screen: they were written at ingest so the grouping engine could
-- match editions across libraries, and then never read back.
--
-- No ACL: the caller has already been gated on the edition itself, and a bare
-- identifier list keyed on an id the caller could not obtain is unreachable.
SELECT edition_identifiers.scheme, edition_identifiers.value
FROM edition_identifiers
WHERE edition_identifiers.edition_id = sqlc.arg(edition_id)
ORDER BY edition_identifiers.scheme, edition_identifiers.value;

-- name: ListAuthorsForEditions :many
-- Authors for a WHOLE PAGE of the catalogue, in one round trip.
--
-- ListEditionsForUser deliberately omits contributors, and its comment gives
-- the reason: a contributor query per row, paid on every scroll of a shelf of
-- 400 books. That reason is real and this does not reintroduce it — the ids
-- are already in hand when the page has been read, so this is one statement
-- for sixty books rather than sixty statements.
--
-- Authorship hangs off the WORK, not the edition: a book's author is the same
-- in every printing, while its narrator belongs to one recording. So this
-- reaches people through edition_works, and `ordinal = 0` keeps it to the
-- PRIMARY work for the same reason the listing does — without it a five-
-- novella collection contributes five authors to one card.
--
-- ACL-scoped through library_access rather than trusting the id list. The
-- caller built that list from a query that was itself scoped, so this join
-- should never remove a row; it is here because "should never" is not the
-- same as "cannot", and the cost of being wrong is one user reading another
-- library's authorship off a card.
SELECT edition_works.edition_id, people.name, work_contributors.ordinal
FROM edition_works
JOIN editions ON editions.id = edition_works.edition_id
JOIN library_access ON library_access.library_id = editions.library_id
                   AND library_access.user_id = sqlc.arg(user_id)
JOIN work_contributors ON work_contributors.work_id = edition_works.work_id
JOIN people ON people.id = work_contributors.person_id
WHERE edition_works.edition_id = ANY(sqlc.arg(edition_ids)::uuid[])
  AND edition_works.ordinal = 0
  AND work_contributors.role = 'author'
ORDER BY edition_works.edition_id, work_contributors.ordinal, people.name;

-- name: RefreshEditionRuntimeIfUnlocked :execrows
-- Re-state a book's runtime from the files as they measure TODAY.
--
-- runtime_seconds was written once, by CreateEdition, and never again. So a
-- book already in the catalogue kept whatever the probe said the first time it
-- was scanned — for ever. When probeMP3 was fixed to reject a Xing frame count
-- the bytes could not hold (4e91a28), `The Monster Men` still read 54h 52m against a
-- real 27h 34m, because the branch that recognises an already-decided book
-- updates covers and chapters and nothing else. A fix that cannot reach the
-- rows it was written for is not a fix.
--
-- This is a MEASUREMENT of the files, not a claim about the book, which is why
-- refreshing it does not violate the "decided once, never re-derived"
-- invariant that branch protects — the same argument its own comments already
-- make for covers and chapters.
--
-- IS DISTINCT FROM so an unchanged book is not rewritten on every scan of
-- every library, and so `updated_at` keeps meaning something.
--
-- The lock is honoured because this project's whole answer to Audiobookshelf
-- is that a rescan never overwrites a human. Explicit ::int on both uses of
-- the parameter, and deliberately the SAME cast in both: two different casts
-- of one placeholder is exactly what made SetEditionCover unexecutable.
UPDATE editions
SET runtime_seconds = sqlc.narg(runtime_seconds)::int, updated_at = now()
WHERE editions.id = sqlc.arg(edition_id)
  AND editions.runtime_seconds IS DISTINCT FROM sqlc.narg(runtime_seconds)::int
  AND NOT EXISTS (
      SELECT 1 FROM field_provenance
      WHERE field_provenance.entity_kind = 'edition'
        AND field_provenance.entity_id = sqlc.arg(edition_id)
        AND field_provenance.field_name = 'runtime'
        AND field_provenance.locked
  );

-- name: RefreshEditionLanguageIfUnlocked :execrows
-- Re-state what language a book is in, read off the book itself.
--
-- Same shape and same reason as RefreshEditionRuntimeIfUnlocked above: without
-- it, a book already in the catalogue would keep whatever its metadata claimed
-- the first time it was seen, including where that claim is wrong.
--
-- A book's metadata can claim a language its prose is not in: another tool may
-- have matched an English book to a foreign edition and written that
-- edition's metadata over the top. The prose decides, so this is a CORRECTION
-- and not a question: a fact the system can determine never becomes a card
-- for a person to answer.
--
-- IS DISTINCT FROM so an unchanged book is not rewritten on every scan of every
-- library, and so `updated_at` keeps meaning something. Explicit ::text on both
-- uses of the parameter, and deliberately the SAME cast in both: two different
-- casts of one placeholder is what made SetEditionCover unexecutable.
--
-- The lock is honoured because a rescan never overwriting a human is this
-- project's whole answer to Audiobookshelf.
UPDATE editions
SET language = sqlc.narg(language)::text, updated_at = now()
WHERE editions.id = sqlc.arg(edition_id)
  AND editions.language IS DISTINCT FROM sqlc.narg(language)::text
  -- Locked (every correction is), or a more trusted source than the file: see
  -- field_write_allowed.
  AND field_write_allowed('edition', sqlc.arg(edition_id)::uuid, 'language', 'filetag', '');

-- name: RefreshEditionNamingIfUnlocked :execrows
-- Re-state what the directory NAME says about an edition already catalogued.
--
-- edition_marker and the part pair are derived from the folder name, so a
-- change to how names are parsed has to be able to reach the rows it was
-- written for. Without this the marker only ever appears on books catalogued
-- for the first time, and a person's answer is to erase the whole
-- catalogue — which costs every reading position they had.
--
-- The lock is honoured because a rescan never overwriting a human is this
-- project's entire answer to Audiobookshelf. `naming` covers the pair together:
-- they come from one parse of one string, and a lock on half of that is not a
-- state worth representing.
UPDATE editions
SET edition_marker = sqlc.narg(edition_marker),
    part_index     = sqlc.narg(part_index),
    part_count     = sqlc.narg(part_count),
    updated_at     = now()
WHERE editions.id = sqlc.arg(edition_id)
  AND (editions.edition_marker IS DISTINCT FROM sqlc.narg(edition_marker)
       OR editions.part_index IS DISTINCT FROM sqlc.narg(part_index)
       OR editions.part_count IS DISTINCT FROM sqlc.narg(part_count))
  AND NOT EXISTS (
      SELECT 1 FROM field_provenance
      WHERE field_provenance.entity_kind = 'edition'
        AND field_provenance.entity_id = sqlc.arg(edition_id)
        AND field_provenance.field_name = 'naming'
        AND field_provenance.locked
  );

-- name: RefreshWorkTitleIfUnlocked :execrows
-- The title, which lives on the WORK.
--
-- editions.title is NULL for an ordinary single-work edition and the catalogue
-- reads COALESCE(editions.title, works.title) — so correcting a title that
-- carried a decoration means writing here, not on the edition.
--
-- This is the first thing in the app that rewrites a stored title on a scan,
-- and the lock is what makes that acceptable rather than alarming: a title a
-- human has edited or locked is never touched. IS DISTINCT FROM so an unchanged
-- library writes nothing and updated_at keeps meaning something.
UPDATE works
SET title = sqlc.arg(title), sort_title = sqlc.arg(sort_title), updated_at = now()
WHERE works.id = sqlc.arg(work_id)
  AND (works.title IS DISTINCT FROM sqlc.arg(title)
       OR works.sort_title IS DISTINCT FROM sqlc.arg(sort_title))
  -- Locked (every correction is), or a more trusted source than the file: see
  -- field_write_allowed.
  AND field_write_allowed('work', sqlc.arg(work_id)::uuid, 'title', 'filetag', '');

-- name: ClearPlaceholderWorkSubtitleIfUnlocked :execrows
-- Clears a subtitle that is a tag writer's placeholder echo ("ubtitle" — see
-- grouping.PlaceholderSpellings), which CreateWork wrote once and nothing has
-- revisited. Matches only the placeholder, so a real subtitle is never touched,
-- and a locked field is never touched at all.
UPDATE works SET subtitle = NULL, updated_at = now()
WHERE works.id = sqlc.arg(work_id)
  AND lower(btrim(works.subtitle)) = ANY(sqlc.arg(placeholders)::text[])
  -- Locked (every correction is), or a more trusted source than the file: see
  -- field_write_allowed.
  AND field_write_allowed('work', sqlc.arg(work_id)::uuid, 'subtitle', 'filetag', '');

-- name: RefreshWorkFieldsFromFilesIfUnlocked :execrows
-- Re-state what a book's own files say about its WORK: the subtitle, the blurb,
-- the language and the original publication date.
--
-- Same reason as RefreshEditionLanguageIfUnlocked above, one level up: CreateWork
-- is the only statement that has ever written these four, and it runs once, at
-- creation. The title got a refresh; these did not. So a corrected OPF changes
-- nothing, and a work that lost its blurb can never get it back, though the
-- EPUB saying it is still sitting on disk.
--
-- NEVER BLANKS, and that is the difference from the edition statement rather
-- than an oversight. An EDITION is one printing and the scan reading its files
-- is the authority on it, so a missing value there is an answer. A WORK is
-- SHARED: an audiobook directory that states no description is not evidence
-- that the book has none, only that this edition's files are quiet. A NULL
-- argument therefore means "no opinion" and leaves the column alone.
--
-- ONE EDITION, ONE VOICE. A non-null value OVERWRITES only where the work has a
-- single primary edition — then its files are the only authority and correcting
-- a sidecar must reach the row. Where a work has two editions, two sets of
-- files can disagree, and letting each rescan overwrite the other would make
-- the blurb FLAP between scans of the two libraries, which is worse than a
-- stale value. So with two
-- voices this only fills holes: write-once and then stable, never alternating.
--
-- The lock is honoured throughout, because a rescan never overwriting a human is
-- this project's whole answer to Audiobookshelf.
WITH voices AS (
    SELECT count(*) = 1 AS sole
    FROM edition_works
    WHERE edition_works.work_id = sqlc.arg(work_id) AND edition_works.ordinal = 0
),
-- What each column SHOULD be, decided once, so the UPDATE below can compare
-- against it and write nothing at all when nothing would change — which is what
-- keeps updated_at meaningful on a library that is rescanned hourly.
plan AS (
    SELECT
        CASE WHEN sqlc.narg(subtitle)::text IS NOT NULL
              AND field_write_allowed('work', works.id, 'subtitle', 'filetag', '')
              AND (works.subtitle IS NULL OR voices.sole)
             THEN sqlc.narg(subtitle)::text ELSE works.subtitle END AS subtitle,
        CASE WHEN sqlc.narg(description)::text IS NOT NULL
              AND field_write_allowed('work', works.id, 'description', 'filetag', '')
              AND (works.description IS NULL OR voices.sole)
             THEN sqlc.narg(description)::text ELSE works.description END AS description,
        CASE WHEN sqlc.narg(language)::text IS NOT NULL
              AND field_write_allowed('work', works.id, 'language', 'filetag', '')
              AND (works.language IS NULL OR voices.sole)
             THEN sqlc.narg(language)::text ELSE works.language END AS language,
        CASE WHEN sqlc.narg(original_publication_date)::date IS NOT NULL
              AND field_write_allowed('work', works.id, 'original_publication_date', 'filetag', '')
              AND (works.original_publication_date IS NULL OR voices.sole)
             THEN sqlc.narg(original_publication_date)::date
             ELSE works.original_publication_date END AS original_publication_date
    FROM works, voices
    WHERE works.id = sqlc.arg(work_id)
)
UPDATE works SET
    subtitle                  = plan.subtitle,
    description               = plan.description,
    language                  = plan.language,
    original_publication_date = plan.original_publication_date,
    updated_at                = now()
FROM plan
WHERE works.id = sqlc.arg(work_id)
  AND (works.subtitle    IS DISTINCT FROM plan.subtitle
    OR works.description IS DISTINCT FROM plan.description
    OR works.language    IS DISTINCT FROM plan.language
    OR works.original_publication_date IS DISTINCT FROM plan.original_publication_date);

-- name: ListSeriesShelfForUser :many
-- The Series shelf: one row per series with a book this caller can
-- see in the library, newest arrival first.
--
-- "Newest arrival" is the latest created_at among the series' editions on the
-- shelf — when a book first entered the library (the same clock New arrivals
-- reads), not reading activity, which drives Up next.
--
-- The ACL, the library filter and the language filter are the ones
-- ListEditionsForUser applies, inside the LATERAL that counts the books, so a
-- series whose only visible book is in a language the reader does not read
-- is not on the shelf at all. `lead` is the series' lead author for this
-- reader (series_lead): the series opens on that author's page.
--
-- BOOKS ARE WORKS, NOT COPIES, as the series page counts them: a book held as
-- an audiobook and an ebook, or as an audiobook in parts, is one book, and an
-- omnibus is each work it holds. A book is finished when any copy of it is
-- (and started when any copy is begun), so a series listened through is
-- finished without its ebooks being read.
--
-- A SERIES OF ONE IS NOT A SERIES. The sidecars and
-- providers file plenty of books alone in a series of their own — a tie-in
-- imprint, an edition's line — and the filing stays; the shelf just does not
-- draw a card for it. Counted over the WHOLE catalogue, not what is held, so
-- a real series where only book 1 is here still has a card, and counted in
-- works, so an omnibus filed at two positions is still one book.
--
-- OFFSET-paged on a total order (latest, name, id), as the shelf is: a
-- library changes between pages only when a book arrives, and then the shelf
-- is the thing that should move.
--
-- The Library's Series tab reads the same shelf with sort 'name' (A to Z by
-- the series' sort name; any other sort is newest arrival) and a
-- reading_state: 'unstarted' (no book here
-- begun), 'reading' (one begun, not all finished) or 'finished' (every book
-- here finished); '' is every series. A copy's state is
-- edition_reading_state's, and a book's is its copies' (above).
SELECT series.id AS series_id, series.name,
       COALESCE(lead.id, '00000000-0000-0000-0000-000000000000'::uuid)::uuid AS person_id,
       COALESCE(lead.name, '')::text AS author_name,
       held.books::int AS books,
       held.latest::timestamptz AS latest_at
FROM series
JOIN LATERAL (
    SELECT count(DISTINCT work_series.work_id) AS books, max(editions.created_at) AS latest,
           count(DISTINCT work_series.work_id) FILTER (
               WHERE edition_reading_state(sqlc.arg(user_id)::uuid, editions.id) = 'finished') AS finished,
           count(DISTINCT work_series.work_id) FILTER (
               WHERE edition_reading_state(sqlc.arg(user_id)::uuid, editions.id) IN ('in_progress', 'finished')) AS started
    FROM work_series
    JOIN edition_works ON edition_works.work_id = work_series.work_id
    JOIN editions ON editions.id = edition_works.edition_id
    JOIN library_access ON library_access.library_id = editions.library_id
                       AND library_access.user_id = sqlc.arg(user_id)
    WHERE work_series.series_id = series.id
      AND (sqlc.narg(library_id)::uuid IS NULL OR editions.library_id = sqlc.narg(library_id)::uuid)
      AND user_reads_language(sqlc.arg(user_id)::uuid, editions.language)
      AND edition_on_shelf(sqlc.arg(user_id)::uuid, editions.id)
) held ON held.books > 0
LEFT JOIN people lead ON lead.id = series_lead(sqlc.arg(user_id)::uuid, series.id)
WHERE (SELECT count(DISTINCT whole.work_id) FROM work_series whole
       WHERE whole.series_id = series.id) >= 2
  AND CASE sqlc.arg(reading_state)::text
          WHEN 'unstarted' THEN held.started = 0
          WHEN 'reading' THEN held.started > 0 AND held.finished < held.books
          WHEN 'finished' THEN held.finished = held.books
          ELSE true
      END
ORDER BY CASE WHEN sqlc.arg(sort)::text = 'name' THEN series.sort_name END,
         CASE WHEN sqlc.arg(sort)::text <> 'name' THEN held.latest END DESC,
         series.name, series.id
LIMIT sqlc.arg(page_limit) OFFSET sqlc.arg(page_offset);

-- name: ListSeriesShelfBooks :many
-- The books stacked on a page of Series shelf cards, in series order, at most
-- per_series of each — one query for the page rather than one per card —
-- and, past that cut, the reader's NEXT book in each series if the cut left
-- it out.
--
-- NEXT is the first book in series order the reader has not finished: the
-- shelf is a way to start reading or listening to a series, so the card has
-- to know where that is. Finished is asked of the WORK, any edition: a
-- book finished as an ebook is not next on the audiobook shelf.
--
-- The same joins and filters as ListSeriesShelfForUser's count, so a card
-- never stacks a book its own count did not include.
--
-- EACH BOOK ONCE: a book held as an ebook and an audiobook is one place in
-- the stack, as it is one in the count. The copy that stands for it is the
-- one the reader has begun, so its progress is the reader's; failing that the
-- audiobook, as the author page opens a book. A book filed at several
-- positions of one series is one row, at its earliest.
SELECT sqlc.embed(editions),
       COALESCE(editions.title, works.title)::text AS display_title,
       ranked.series_id,
       ranked.position::text AS position,
       ranked.finished::bool AS finished,
       -- next_rn is NULL once every book is finished, and so is a comparison
       -- with it; a NULL is not a bool the row can carry.
       COALESCE(ranked.rn = ranked.next_rn, false)::bool AS is_next,
       COALESCE(rp.progress_pct, 0)::numeric AS progress_pct
FROM (
    -- The next book is found over the NUMBERED rows, so it is its own layer:
    -- a window cannot read another window's output in the same SELECT.
    SELECT two.*,
           min(two.rn) FILTER (WHERE NOT two.finished)
               OVER (PARTITION BY two.series_id) AS next_rn
    FROM (
        -- Numbered AFTER the DISTINCT ON, in its own layer: a window function
        -- runs before DISTINCT, so numbering the rows a collection repeats
        -- would leave gaps the per_series cut then counts against the card.
        SELECT one.*,
               row_number() OVER (PARTITION BY one.series_id
                                  ORDER BY one.position_sort NULLS LAST, one.sort_title, one.edition_id) AS rn
        FROM (
            SELECT DISTINCT ON (work_series.series_id, works.id)
                   work_series.series_id, editions.id AS edition_id, works.id AS work_id,
                   works.sort_title, work_series.position, work_series.position_sort,
                   EXISTS (SELECT 1 FROM finished_records f
                           JOIN edition_works fw ON fw.edition_id = f.edition_id
                           WHERE fw.work_id = works.id
                             AND f.user_id = sqlc.arg(user_id)::uuid) AS finished
            FROM work_series
            JOIN works ON works.id = work_series.work_id
            JOIN edition_works ON edition_works.work_id = works.id AND edition_works.ordinal = 0
            JOIN editions ON editions.id = edition_works.edition_id
            JOIN library_access ON library_access.library_id = editions.library_id
                               AND library_access.user_id = sqlc.arg(user_id)::uuid
            WHERE work_series.series_id = ANY(sqlc.arg(series_ids)::uuid[])
              AND (sqlc.narg(library_id)::uuid IS NULL OR editions.library_id = sqlc.narg(library_id)::uuid)
              AND user_reads_language(sqlc.arg(user_id)::uuid, editions.language)
              AND edition_on_shelf(sqlc.arg(user_id)::uuid, editions.id)
            ORDER BY work_series.series_id, works.id, work_series.position_sort NULLS LAST,
                     EXISTS (SELECT 1 FROM reading_positions begun
                             WHERE begun.user_id = sqlc.arg(user_id)::uuid
                               AND begun.edition_id = editions.id) DESC,
                     (editions.format = 'audiobook') DESC, editions.created_at, editions.id
        ) one
    ) two
) ranked
JOIN editions ON editions.id = ranked.edition_id
JOIN works ON works.id = ranked.work_id
LEFT JOIN reading_positions rp ON rp.edition_id = editions.id AND rp.user_id = sqlc.arg(user_id)::uuid
WHERE ranked.rn <= sqlc.arg(per_series)::int OR ranked.rn = ranked.next_rn
ORDER BY ranked.series_id, ranked.rn;

-- name: ListSuggestionsForUser :many
-- Books to START: a random draw of the books on the shelf that open a
-- world this reader has not entered: stand-alone books and first books of a
-- series, not yet read.
--
-- BEGUN is any trace of reading on any edition of a work — a position, a
-- finish, a did-not-finish, a place set aside from a forgotten copy — and a
-- series is begun when any of its works is.
--
-- FIRST IN SERIES is the lowest position among EVERY work the catalogue files
-- in the series, held or not (a bibliography's works are filed too): book 2
-- of a series whose book 1 is not on the shelf is not a way in. A book in no
-- series is its own world. A book in several series must be first in each —
-- an omnibus that opens one series may sit mid-way through another.
--
-- One edition per work (the copy that stands for it on the shelf;
-- audiobook first across libraries, as the author page opens it), then
-- shuffled. The ACL, library and language filters are the shelf's own.
WITH touched AS (
    SELECT edition_works.work_id
    FROM edition_works
    WHERE edition_works.edition_id IN (
        SELECT rp.edition_id FROM reading_positions rp WHERE rp.user_id = sqlc.arg(user_id)::uuid
        UNION SELECT fr.edition_id FROM finished_records fr WHERE fr.user_id = sqlc.arg(user_id)::uuid
        UNION SELECT rd.edition_id FROM reading_dnf rd WHERE rd.user_id = sqlc.arg(user_id)::uuid
    )
    -- A place kept from a forgotten copy is a begun book too, while
    -- another edition still names its work.
    UNION
    SELECT rsa.work_id FROM reading_set_aside rsa
    WHERE rsa.user_id = sqlc.arg(user_id)::uuid AND rsa.work_id IS NOT NULL
),
begun_series AS (
    SELECT DISTINCT work_series.series_id
    FROM work_series
    WHERE work_series.work_id IN (SELECT work_id FROM touched)
),
visible AS (
    SELECT DISTINCT ON (works.id)
           editions.id AS edition_id, works.id AS work_id
    FROM editions
    JOIN edition_works ON edition_works.edition_id = editions.id AND edition_works.ordinal = 0
    JOIN works ON works.id = edition_works.work_id
    JOIN library_access ON library_access.library_id = editions.library_id
                       AND library_access.user_id = sqlc.arg(user_id)::uuid
    WHERE (sqlc.narg(library_id)::uuid IS NULL OR editions.library_id = sqlc.narg(library_id)::uuid)
      AND user_reads_language(sqlc.arg(user_id)::uuid, editions.language)
      AND edition_on_shelf(sqlc.arg(user_id)::uuid, editions.id)
      AND works.id NOT IN (SELECT work_id FROM touched)
      -- Not in a series already begun.
      AND NOT EXISTS (
          SELECT 1 FROM work_series ws
          WHERE ws.work_id = works.id
            AND ws.series_id IN (SELECT series_id FROM begun_series))
      -- First in every series it is in (vacuously true in none).
      AND NOT EXISTS (
          SELECT 1 FROM work_series mine
          JOIN work_series earlier ON earlier.series_id = mine.series_id
                                  AND earlier.work_id <> mine.work_id
          WHERE mine.work_id = works.id
            AND mine.position_sort IS NOT NULL
            AND earlier.position_sort IS NOT NULL
            AND earlier.position_sort < mine.position_sort)
      -- A book whose place in its series is unknown is not known to be first.
      AND NOT EXISTS (
          SELECT 1 FROM work_series ws
          WHERE ws.work_id = works.id AND ws.position_sort IS NULL)
    ORDER BY works.id, (editions.format = 'audiobook') DESC, editions.created_at, editions.id
)
SELECT sqlc.embed(editions),
       COALESCE(editions.title, works.title)::text AS display_title
FROM visible
JOIN editions ON editions.id = visible.edition_id
JOIN works ON works.id = visible.work_id
ORDER BY random()
LIMIT sqlc.arg(page_limit);

-- name: ListUpNextForUser :many
-- Up next: for each series this reader is reading through in this medium, the
-- place after the furthest one they have reached.
--
-- READING THROUGH is a finish or a place in any book of the series, in THIS
-- medium: a series listened to suggests the next audiobook, and the ebook
-- shelf is its own. FURTHEST is the highest position among those books; the
-- entry is the lowest position past it. The book being read now is
-- Continuing's, so a reader part-way through book 3 is offered book 4 here.
--
-- THE NEXT PLACE NEED NOT BE HELD. It is the lowest of two kinds of place
-- past the furthest: a book in the series the reader can open, or one of the
-- series' gaps (series_slots) that no book of theirs stands at and no book of
-- the series is matched to. At one position a book wins over a gap. A work the
-- reader has already read or begun in ANY medium is skipped: a book finished
-- as an ebook is not next on the audiobook shelf.
--
-- work_id is NULL for a gap. held_edition_id is the copy in this medium the
-- reader can see (in the library on screen when one is given); NULL when there
-- is none, which is the "not here" card. Ordered by the reader's latest
-- reading in the series, newest first.
WITH touched AS (
    SELECT rp.edition_id, rp.updated_at AS at
    FROM reading_positions rp WHERE rp.user_id = sqlc.arg(user_id)::uuid
    UNION ALL
    SELECT fr.edition_id, fr.finished_at AS at
    FROM finished_records fr WHERE fr.user_id = sqlc.arg(user_id)::uuid
),
-- Every work begun, read or given up on, in any medium (for the skip).
read_any AS (
    SELECT DISTINCT ew.work_id
    FROM touched JOIN edition_works ew ON ew.edition_id = touched.edition_id
    UNION
    SELECT rd.work_id FROM (
        SELECT ew.work_id FROM reading_dnf d
        JOIN edition_works ew ON ew.edition_id = d.edition_id
        WHERE d.user_id = sqlc.arg(user_id)::uuid
    ) rd
),
-- The series read in THIS medium, how far, and when last.
reached AS (
    SELECT ws.series_id,
           max(ws.position_sort) AS furthest,
           max(touched.at) AS last_at
    FROM touched
    JOIN editions ON editions.id = touched.edition_id AND editions.format = sqlc.arg(medium)::text
    JOIN edition_works ew ON ew.edition_id = editions.id
    JOIN work_series ws ON ws.work_id = ew.work_id
    WHERE ws.position_sort IS NOT NULL
    GROUP BY ws.series_id
),
places AS (
    SELECT reached.series_id, reached.last_at, ws.position_sort AS at, 0 AS kind,
           ws.work_id, ws.position, NULL::text AS gap_title, NULL::uuid AS gap_cover
    FROM reached
    JOIN work_series ws ON ws.series_id = reached.series_id
    WHERE ws.position_sort > reached.furthest
      AND ws.work_id NOT IN (SELECT work_id FROM read_any)
      AND user_owns_work(sqlc.arg(user_id)::uuid, ws.work_id)
    UNION ALL
    SELECT reached.series_id, reached.last_at, slot.position_sort AS at, 1 AS kind,
           NULL::uuid AS work_id, slot.position, slot.title AS gap_title,
           provider_covers.asset_id AS gap_cover
    FROM reached
    JOIN series_slots slot ON slot.series_id = reached.series_id
    LEFT JOIN provider_covers ON provider_covers.provider_code = slot.provider_code
                             AND provider_covers.external_id = slot.external_id
    WHERE slot.position_sort > reached.furthest
      AND NOT EXISTS (
          SELECT 1 FROM work_series matched
          JOIN work_identifiers ON work_identifiers.work_id = matched.work_id
                               AND work_identifiers.scheme = slot.provider_code
                               AND work_identifiers.value = slot.external_id
          WHERE matched.series_id = slot.series_id
      )
      AND NOT EXISTS (
          SELECT 1 FROM work_series standing
          WHERE standing.series_id = slot.series_id
            AND standing.position_sort = slot.position_sort
            AND user_owns_work(sqlc.arg(user_id)::uuid, standing.work_id)
      )
),
next AS (
    SELECT DISTINCT ON (places.series_id) places.*
    FROM places
    ORDER BY places.series_id, places.at, places.kind, places.work_id
)
SELECT next.series_id,
       series.name::text AS series_name,
       next.position::text AS position,
       next.work_id,
       COALESCE(works.title, next.gap_title)::text AS title,
       next.last_at::timestamptz AS last_read_at,
       held.id AS held_edition_id,
       -- A book's cover by its work, for a book with no copy to take one from.
       work_has_provider_cover(works.id)::boolean AS has_cover,
       next.gap_cover AS gap_cover_asset_id
FROM next
JOIN series ON series.id = next.series_id
LEFT JOIN works ON works.id = next.work_id
LEFT JOIN LATERAL (
    SELECT editions.id
    FROM editions
    JOIN edition_works ew ON ew.edition_id = editions.id AND ew.work_id = works.id
    JOIN library_access ON library_access.library_id = editions.library_id
                       AND library_access.user_id = sqlc.arg(user_id)::uuid
    WHERE editions.format = sqlc.arg(medium)::text
      AND (sqlc.narg(library_id)::uuid IS NULL OR editions.library_id = sqlc.narg(library_id)::uuid)
    -- The copy the shelves show for it, so Up next and the Series shelf open
    -- the same one.
    ORDER BY edition_on_shelf(sqlc.arg(user_id)::uuid, editions.id) DESC, editions.created_at, editions.id
    LIMIT 1
) held ON true
ORDER BY next.last_at DESC, series.name, series.id
LIMIT sqlc.arg(page_limit);

-- name: CatalogueBooksTitled :many
-- Books whose title normalises to one of these, with their authors. sort_title
-- is grouping.NormalizeTitle(title), the same key the scan buckets on (see
-- ListCrossFormatCandidates).
SELECT w.id AS work_id, w.title,
       work_author_names(w.id)::text[] AS authors
  FROM works w
 WHERE w.sort_title = ANY(sqlc.arg(titles)::text[])
 ORDER BY w.created_at
 LIMIT 50;
