-- The series slots pass (internal/enrich/slots.go): the books of each series
-- the shelf does not hold, read out of the stored bibliography records.

-- name: ListShelfSeriesAuthors :many
-- Every series on the shelf with each author of its books: the bibliographies
-- a series' other books are found in.
SELECT DISTINCT work_contributors.person_id, series.id AS series_id, series.sort_name
FROM series
JOIN work_series ON work_series.series_id = series.id
JOIN work_contributors ON work_contributors.work_id = work_series.work_id
                      AND work_contributors.role = 'author'
ORDER BY work_contributors.person_id, series.id;

-- name: ListAuthorBookRecords :many
-- The stored Hardcover record of every book in one author's bibliography.
SELECT provider_records.external_id, provider_records.payload
FROM bibliography_books
JOIN provider_records ON provider_records.provider_code = bibliography_books.provider_code
                     AND provider_records.kind = 'book'
                     AND provider_records.external_id = bibliography_books.external_id
WHERE bibliography_books.person_id = sqlc.arg(person_id)
  AND bibliography_books.provider_code = 'hardcover'
ORDER BY provider_records.external_id;

-- name: ClearSeriesSlots :exec
-- Every slot, before the pass writes them all again in the same transaction.
DELETE FROM series_slots;

-- name: AddSeriesSlot :exec
INSERT INTO series_slots (series_id, position, position_sort, provider_code, external_id, title, cover_url)
VALUES (sqlc.arg(series_id), sqlc.arg(position), sqlc.arg(position_sort)::float8, 'hardcover',
        sqlc.arg(external_id), sqlc.arg(title), sqlc.arg(cover_url))
ON CONFLICT (series_id, position_sort) DO NOTHING;

-- name: ListSlotCoversDue :many
-- Slots whose record's cover has not been fetched: never tried, or tried and
-- missed more than a day ago. A cover already held for the record, fetched for
-- any reason, is not fetched again.
SELECT DISTINCT series_slots.external_id, series_slots.cover_url
FROM series_slots
LEFT JOIN provider_covers ON provider_covers.provider_code = series_slots.provider_code
                         AND provider_covers.external_id = series_slots.external_id
WHERE series_slots.cover_url <> ''
  AND (provider_covers.external_id IS NULL
       OR (provider_covers.asset_id IS NULL AND provider_covers.checked_at < now() - interval '1 day'))
ORDER BY series_slots.external_id
LIMIT sqlc.arg(page_limit);
