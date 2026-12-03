-- The OPDS catalogue's reads (internal/api/opds.go): what an e-reader app
-- browses. Ebook editions only, since reading apps read; the same rules as the
-- shelf otherwise. Every read joins library_access for the caller, keeps to the
-- languages they read, and shows one entry per book in a library
-- (edition_on_shelf), so the feed can never list a book the shelf would hide.
--
-- Paged by OFFSET with editions.id (or the row's id) as the last tiebreak, so
-- a page boundary is stable. No totals: OPDS paging needs only a next link,
-- which the handler gets by asking for one row more than it shows.

-- name: ListOPDSBooks :many
-- The ebooks this reader can open, by title or newest first ('added').
-- person_id narrows to one author's books; query to titles and author names
-- containing it ('' is every book).
SELECT sqlc.embed(editions),
       COALESCE(editions.title, works.title)::text AS display_title,
       works.description AS work_description,
       works.original_publication_date AS work_published
FROM editions
JOIN edition_works ON edition_works.edition_id = editions.id AND edition_works.ordinal = 0
JOIN works ON works.id = edition_works.work_id
JOIN library_access ON library_access.library_id = editions.library_id
                   AND library_access.user_id = sqlc.arg(user_id)
WHERE editions.format = 'ebook'
  AND user_reads_language(sqlc.arg(user_id)::uuid, editions.language)
  AND edition_on_shelf(sqlc.arg(user_id)::uuid, editions.id)
  AND (sqlc.narg(person_id)::uuid IS NULL
       OR EXISTS (SELECT 1 FROM work_contributors wc
                  WHERE wc.work_id = works.id AND wc.role = 'author'
                    AND wc.person_id = sqlc.narg(person_id)::uuid))
  AND (sqlc.arg(query)::text = ''
       OR COALESCE(editions.title, works.title) ILIKE '%' || sqlc.arg(query)::text || '%'
       OR EXISTS (SELECT 1 FROM work_contributors wc
                  JOIN people ON people.id = wc.person_id
                  WHERE wc.work_id = works.id AND wc.role = 'author'
                    AND people.name ILIKE '%' || sqlc.arg(query)::text || '%'))
ORDER BY
    CASE WHEN sqlc.arg(sort)::text = 'added' THEN editions.created_at END DESC NULLS LAST,
    COALESCE(editions.sort_title, works.sort_title), editions.id
LIMIT sqlc.arg(page_limit) OFFSET sqlc.arg(page_offset);

-- name: ListOPDSSeriesBooks :many
-- One series' ebooks this reader can open, in series order. position_sort is
-- the number read from the position text; a position it could not read sorts
-- after the numbered ones, by title.
SELECT sqlc.embed(editions),
       COALESCE(editions.title, works.title)::text AS display_title,
       works.description AS work_description,
       works.original_publication_date AS work_published,
       work_series.position
FROM editions
JOIN edition_works ON edition_works.edition_id = editions.id AND edition_works.ordinal = 0
JOIN works ON works.id = edition_works.work_id
JOIN work_series ON work_series.work_id = works.id
                AND work_series.series_id = sqlc.arg(series_id)
JOIN library_access ON library_access.library_id = editions.library_id
                   AND library_access.user_id = sqlc.arg(user_id)
WHERE editions.format = 'ebook'
  AND user_reads_language(sqlc.arg(user_id)::uuid, editions.language)
  AND edition_on_shelf(sqlc.arg(user_id)::uuid, editions.id)
ORDER BY work_series.position_sort NULLS LAST,
         COALESCE(editions.sort_title, works.sort_title), editions.id
LIMIT sqlc.arg(page_limit) OFFSET sqlc.arg(page_offset);

-- name: ListOPDSAuthors :many
-- The authors of at least one ebook this reader can open, alphabetically.
SELECT people.id, people.name
FROM people
WHERE EXISTS (SELECT 1 FROM work_contributors wc
              JOIN edition_works ew ON ew.work_id = wc.work_id
              JOIN editions e ON e.id = ew.edition_id
              JOIN library_access la ON la.library_id = e.library_id
                                    AND la.user_id = sqlc.arg(user_id)
              WHERE wc.person_id = people.id AND wc.role = 'author'
                AND e.format = 'ebook'
                AND user_reads_language(sqlc.arg(user_id)::uuid, e.language))
ORDER BY people.sort_name, people.id
LIMIT sqlc.arg(page_limit) OFFSET sqlc.arg(page_offset);

-- name: ListOPDSSeries :many
-- The series holding at least one ebook this reader can open, alphabetically.
SELECT series.id, series.name
FROM series
WHERE EXISTS (SELECT 1 FROM work_series ws
              JOIN edition_works ew ON ew.work_id = ws.work_id AND ew.ordinal = 0
              JOIN editions e ON e.id = ew.edition_id
              JOIN library_access la ON la.library_id = e.library_id
                                    AND la.user_id = sqlc.arg(user_id)
              WHERE ws.series_id = series.id
                AND e.format = 'ebook'
                AND user_reads_language(sqlc.arg(user_id)::uuid, e.language))
ORDER BY series.sort_name, series.id
LIMIT sqlc.arg(page_limit) OFFSET sqlc.arg(page_offset);

-- name: GetOPDSAuthorName :one
-- An author's name for their feed's title, only when this reader can open one
-- of their ebooks: an author's page is not a way to learn who else is on a
-- shelf the reader cannot see.
SELECT people.name
FROM people
WHERE people.id = sqlc.arg(person_id)
  AND EXISTS (SELECT 1 FROM work_contributors wc
              JOIN edition_works ew ON ew.work_id = wc.work_id
              JOIN editions e ON e.id = ew.edition_id
              JOIN library_access la ON la.library_id = e.library_id
                                    AND la.user_id = sqlc.arg(user_id)
              WHERE wc.person_id = people.id AND wc.role = 'author'
                AND e.format = 'ebook');

-- name: GetOPDSSeriesName :one
-- A series' name for its feed's title, on the same terms as GetOPDSAuthorName.
SELECT series.name
FROM series
WHERE series.id = sqlc.arg(series_id)
  AND EXISTS (SELECT 1 FROM work_series ws
              JOIN edition_works ew ON ew.work_id = ws.work_id
              JOIN editions e ON e.id = ew.edition_id
              JOIN library_access la ON la.library_id = e.library_id
                                    AND la.user_id = sqlc.arg(user_id)
              WHERE ws.series_id = series.id AND e.format = 'ebook');

-- name: ListOPDSFiles :many
-- The files a page of entries offers for download, in one statement. Content
-- files only: a publisher's sample or a duplicate is not the book. Scoped by
-- library_access like every read here, so an id from another shelf yields
-- nothing.
SELECT book_groupings.edition_id, media_files.id, media_files.current_path,
       media_files.size_bytes, media_files.container
FROM book_groupings
JOIN editions ON editions.id = book_groupings.edition_id
JOIN library_access ON library_access.library_id = editions.library_id
                   AND library_access.user_id = sqlc.arg(user_id)
JOIN grouping_members ON grouping_members.grouping_id = book_groupings.id
JOIN media_files ON media_files.id = grouping_members.media_file_id
WHERE book_groupings.edition_id = ANY (sqlc.arg(edition_ids)::uuid[])
  AND grouping_members.role = 'content'
ORDER BY book_groupings.edition_id, grouping_members.ordinal, media_files.id;
