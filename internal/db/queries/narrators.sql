-- Narrators as the shelf knows them: the people credited as narrator, or in
-- a full cast, on an audiobook this reader can open, each with the recordings
-- they read. The Narrators grid and a narrator's page read these.
--
-- A narration is a property of one recording, so these read
-- edition_contributors where the author queries read work_contributors. The
-- same rule for "on the shelf": an edition in a library the reader can see,
-- through library_access, so no title leaks across the ACL.

-- name: ListShelfNarrators :many
-- The narrators of the audiobooks this reader can open, alphabetically.
-- name_query narrows by name and by the spellings a merge retired; empty
-- means unfiltered. The total rides on every row, taken before LIMIT.
SELECT people.id AS person_id, people.name, people.sort_name, people.image_asset_id,
       count(*) OVER ()::bigint AS total
FROM people
WHERE EXISTS (SELECT 1 FROM edition_contributors ec
              JOIN editions e ON e.id = ec.edition_id
              JOIN library_access la ON la.library_id = e.library_id
                                    AND la.user_id = sqlc.arg(user_id)
              WHERE ec.person_id = people.id AND ec.role IN ('narrator', 'full_cast'))
  AND (sqlc.arg(name_query)::text = ''
       OR people.name ILIKE '%' || sqlc.arg(name_query) || '%'
       OR people.sort_name ILIKE '%' || sqlc.arg(name_query) || '%'
       OR EXISTS (SELECT 1 FROM person_aliases pa
                  WHERE pa.person_id = people.id
                    AND pa.name ILIKE '%' || sqlc.arg(name_query) || '%'))
ORDER BY people.sort_name, people.id
LIMIT sqlc.arg(page_limit) OFFSET sqlc.arg(page_offset);

-- name: GetShelfNarrator :one
-- One narrator, for the head of their page: name, picture, and how many
-- books this reader can open a recording of in their voice. A person found
-- with none is still found, with zero, as an author is.
SELECT people.id AS person_id, people.name, people.sort_name, people.image_asset_id,
       (SELECT count(DISTINCT ew.work_id)
          FROM edition_contributors ec
          JOIN editions e ON e.id = ec.edition_id
          JOIN edition_works ew ON ew.edition_id = e.id
          JOIN library_access la ON la.library_id = e.library_id
                                AND la.user_id = sqlc.arg(user_id)
         WHERE ec.person_id = people.id AND ec.role IN ('narrator', 'full_cast'))::integer AS books
FROM people
WHERE people.id = sqlc.arg(person_id);

-- name: ListShelfBooksByNarrator :many
-- The books one narrator read that this reader can open, in series then
-- release order, as an author's are (ListShelfBooksByAuthor): series blocks
-- alphabetically with their volumes in position order, then standalones by
-- release date. Each card opens the recording in their voice.
--
-- NOT PAGED: bounded by one narrator's recordings on one shelf.
SELECT works.id AS work_id, works.title, works.subtitle,
       works.original_publication_date,
       COALESCE(s.series_name, '')::text AS series_name,
       COALESCE(s.series_position, '')::text AS series_position,
       s.series_id,
       f.formats::text[] AS formats,
       f.edition_id::uuid AS edition_id,
       (f.shelf_cover
        OR work_has_provider_cover(works.id))::boolean AS has_cover
FROM works
LEFT JOIN LATERAL (
    SELECT series.id AS series_id, series.name AS series_name,
           series.sort_name AS series_sort,
           work_series.position AS series_position,
           work_series.position_sort
    FROM work_series
    JOIN series ON series.id = work_series.series_id
    WHERE work_series.work_id = works.id
    ORDER BY series.sort_name, series.id,
             work_series.position_sort NULLS LAST, work_series.position
    LIMIT 1
) s ON true
-- The recordings in this narrator's voice that this reader can open; only
-- books with one are listed.
JOIN LATERAL (
    SELECT array_agg(DISTINCT editions.format) AS formats,
           bool_or(editions.cover_asset_id IS NOT NULL) AS shelf_cover,
           (array_agg(editions.id ORDER BY editions.created_at, editions.id))[1] AS edition_id
    FROM edition_works
    JOIN editions ON editions.id = edition_works.edition_id
    JOIN edition_contributors ec ON ec.edition_id = editions.id
                                AND ec.person_id = sqlc.arg(person_id)
                                AND ec.role IN ('narrator', 'full_cast')
    JOIN library_access ON library_access.library_id = editions.library_id
                       AND library_access.user_id = sqlc.arg(user_id)
    WHERE edition_works.work_id = works.id
) f ON f.edition_id IS NOT NULL
ORDER BY (s.series_sort IS NULL), s.series_sort,
         s.position_sort NULLS LAST, s.series_position,
         works.original_publication_date NULLS LAST,
         works.sort_title, works.id;
