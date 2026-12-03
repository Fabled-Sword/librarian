-- Authors as the shelf knows them: the people credited as author on a book
-- this reader can open, each with their books on the shelf. An author's page
-- and the Authors grid read these.
--
-- ONE RULE FOR "ON THE SHELF", in every query here: a work with an edition in
-- a library the reader can see, through library_access. A person is not
-- listed for a reader who can see none of their books, and a book in a
-- library they cannot see is not counted, so no title leaks across the ACL.

-- name: ListShelfAuthors :many
-- The authors of the books this reader can open, alphabetically.
--
-- `name_query` narrows by name, and reaches the spellings a merge retired as
-- well as the name on the row: after a merge the retired spelling is the one
-- somebody still remembers, so typing `Clemens` finds `Mark Twain`.
-- Empty means unfiltered.
--
-- The total rides on every row, a window count taken before LIMIT, so the
-- number above the grid needs no second query.
SELECT people.id AS person_id, people.name, people.sort_name,
       -- The portrait, stored locally by the bibliography pass. NULL until
       -- one is found, and the card draws initials instead.
       people.image_asset_id,
       count(*) OVER ()::bigint AS total
FROM people
WHERE EXISTS (SELECT 1 FROM work_contributors wc
              JOIN edition_works ew ON ew.work_id = wc.work_id
              JOIN editions e ON e.id = ew.edition_id
              JOIN library_access la ON la.library_id = e.library_id
                                    AND la.user_id = sqlc.arg(user_id)
              WHERE wc.person_id = people.id AND wc.role = 'author')
  AND (sqlc.arg(name_query)::text = ''
       OR people.name ILIKE '%' || sqlc.arg(name_query) || '%'
       OR people.sort_name ILIKE '%' || sqlc.arg(name_query) || '%'
       OR EXISTS (SELECT 1 FROM person_aliases pa
                  WHERE pa.person_id = people.id
                    AND pa.name ILIKE '%' || sqlc.arg(name_query) || '%'))
ORDER BY people.sort_name, people.id
LIMIT sqlc.arg(page_limit) OFFSET sqlc.arg(page_offset);

-- name: GetShelfAuthor :one
-- One author, for the header of their page: their name, their portrait, and
-- how many of their books this reader can open. A person with none of their
-- books visible is still found, with a count of zero, so a link to them from
-- a merge or an alias does not turn into "no such author".
SELECT people.id AS person_id, people.name, people.sort_name, people.image_asset_id,
       (SELECT count(DISTINCT wc.work_id)
          FROM work_contributors wc
          JOIN edition_works ew ON ew.work_id = wc.work_id
          JOIN editions e ON e.id = ew.edition_id
          JOIN library_access la ON la.library_id = e.library_id
                                AND la.user_id = sqlc.arg(user_id)
         WHERE wc.person_id = people.id AND wc.role = 'author')::integer AS books
FROM people
WHERE people.id = sqlc.arg(person_id);

-- name: ListShelfBooksByAuthor :many
-- One author's books on this reader's shelf, in series then release order:
-- series blocks alphabetically with their volumes in position order, then the
-- standalones by release date.
--
-- NOT PAGED: bounded by one author's books on one shelf, and read once per
-- page view.
--
-- A work in two series shows the alphabetically first, matching how the
-- shelf's own series sort picks one; the same LIMIT 1 also picks the lowest
-- of several positions in one series, which a collection occupying more than
-- one slot has. position is the text the source gave ('1', '1-2', '下');
-- position_sort is its sortable projection, NULL when there is none, so the
-- sort reads position_sort and the display reads position.
SELECT works.id AS work_id, works.title, works.subtitle,
       works.original_publication_date,
       COALESCE(s.series_name, '')::text AS series_name,
       COALESCE(s.series_position, '')::text AS series_position,
       s.series_id,
       f.formats::text[] AS formats,
       f.edition_id::uuid AS edition_id,
       -- Whether a cover can be drawn: the shelf has one of its own, or the
       -- book's Hardcover record names one. The page asks this instance for
       -- the picture, never the provider, so a card needs only to know there
       -- is one to ask for.
       (f.shelf_cover
        OR work_has_provider_cover(works.id))::boolean AS has_cover
FROM works
JOIN work_contributors ON work_contributors.work_id = works.id
                      AND work_contributors.person_id = sqlc.arg(person_id)
                      AND work_contributors.role = 'author'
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
-- THE COPIES THIS READER CAN OPEN, and only books with one are listed. The
-- edition a card opens is the first visible, the audiobook first, so the
-- Audiobooks section opens the audiobook of a book held in both.
JOIN LATERAL (
    SELECT array_agg(DISTINCT editions.format) AS formats,
           bool_or(editions.cover_asset_id IS NOT NULL) AS shelf_cover,
           (array_agg(editions.id ORDER BY (editions.format = 'audiobook') DESC,
                                           editions.created_at, editions.id))[1] AS edition_id
    FROM edition_works
    JOIN editions ON editions.id = edition_works.edition_id
    JOIN library_access ON library_access.library_id = editions.library_id
                       AND library_access.user_id = sqlc.arg(user_id)
    WHERE edition_works.work_id = works.id
) f ON f.edition_id IS NOT NULL
ORDER BY (s.series_sort IS NULL), s.series_sort,
         s.position_sort NULLS LAST, s.series_position,
         works.original_publication_date NULLS LAST,
         works.sort_title, works.id;
