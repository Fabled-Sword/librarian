-- A reader's place in a forgotten book, kept and put back.
-- The rows hold values, not references, because the references are what
-- goes: a work is dropped with its last edition, and its identifiers with it.

-- name: SetAsideReading :execrows
-- Copies every reader's rows on one edition into reading_set_aside, one row per
-- reader, before the edition is deleted. In the caller's transaction, so the
-- copy and the delete happen together or not at all.
INSERT INTO reading_set_aside (user_id, work_id, title, sort_title, author_sort, format, identifiers, reading)
SELECT readers.user_id,
       works.id,
       coalesce(works.title, ''),
       coalesce(works.sort_title, ''),
       coalesce((SELECT people.sort_name
                   FROM work_contributors
                   JOIN people ON people.id = work_contributors.person_id
                  WHERE work_contributors.work_id = works.id
                    AND work_contributors.role = 'author'
                  ORDER BY work_contributors.ordinal, people.sort_name
                  LIMIT 1), ''),
       editions.format,
       ARRAY(SELECT work_identifiers.scheme || ':' || work_identifiers.value
               FROM work_identifiers WHERE work_identifiers.work_id = works.id
             UNION
             SELECT edition_identifiers.scheme || ':' || edition_identifiers.value
               FROM edition_identifiers WHERE edition_identifiers.edition_id = editions.id)::text[],
       jsonb_strip_nulls(jsonb_build_object(
           'position', (SELECT jsonb_build_object(
                                   'kind', reading_positions.position_kind,
                                   'value', reading_positions.position_value,
                                   'pct', reading_positions.progress_pct,
                                   'updated_at', reading_positions.updated_at,
                                   'device', reading_positions.updated_by_device_id,
                                   'label', reading_positions.position_label)
                          FROM reading_positions
                         WHERE reading_positions.user_id = readers.user_id
                           AND reading_positions.edition_id = editions.id),
           'bookmarks', (SELECT jsonb_agg(jsonb_build_object(
                                    'kind', bookmarks.position_kind,
                                    'value', bookmarks.position_value,
                                    'label', bookmarks.label,
                                    'excerpt', bookmarks.excerpt,
                                    'fraction', bookmarks.fraction,
                                    'created_at', bookmarks.created_at) ORDER BY bookmarks.created_at)
                           FROM bookmarks
                          WHERE bookmarks.user_id = readers.user_id
                            AND bookmarks.edition_id = editions.id),
           'highlights', (SELECT jsonb_agg(jsonb_build_object(
                                     'kind', highlights.kind,
                                     'value', highlights.value,
                                     'color', highlights.color,
                                     'shared', highlights.shared,
                                     'fraction', highlights.fraction,
                                     'section', highlights.section,
                                     'excerpt', highlights.excerpt,
                                     'note', highlights.note,
                                     'created_at', highlights.created_at,
                                     'updated_at', highlights.updated_at) ORDER BY highlights.created_at)
                            FROM highlights
                           WHERE highlights.user_id = readers.user_id
                             AND highlights.edition_id = editions.id),
           'finished', (SELECT jsonb_agg(finished_records.finished_at ORDER BY finished_records.finished_at)
                          FROM finished_records
                         WHERE finished_records.user_id = readers.user_id
                           AND finished_records.edition_id = editions.id),
           'dnf', (SELECT reading_dnf.marked_at
                     FROM reading_dnf
                    WHERE reading_dnf.user_id = readers.user_id
                      AND reading_dnf.edition_id = editions.id)))
FROM editions
LEFT JOIN edition_works ON edition_works.edition_id = editions.id AND edition_works.ordinal = 0
LEFT JOIN works ON works.id = edition_works.work_id
CROSS JOIN LATERAL (
    SELECT reading_positions.user_id FROM reading_positions WHERE reading_positions.edition_id = editions.id
    UNION SELECT bookmarks.user_id FROM bookmarks WHERE bookmarks.edition_id = editions.id
    UNION SELECT highlights.user_id FROM highlights WHERE highlights.edition_id = editions.id
    UNION SELECT finished_records.user_id FROM finished_records WHERE finished_records.edition_id = editions.id
    UNION SELECT reading_dnf.user_id FROM reading_dnf WHERE reading_dnf.edition_id = editions.id
) readers
WHERE editions.id = sqlc.arg(edition_id);

-- name: ListReadingSetAside :many
SELECT id, user_id, work_id, title, sort_title, author_sort, format, identifiers
FROM reading_set_aside
ORDER BY set_aside_at, id;

-- name: FindEditionForSetAside :one
-- The edition a set-aside reading belongs on now: the same format, one the
-- reader may open, and the same book by one of three tests — the
-- work itself when it survived, a shared identifier, or the same sort title
-- with the same first author. The work wins when it is there; otherwise the
-- newest edition, which is the copy just added.
SELECT editions.id
FROM editions
JOIN edition_works ON edition_works.edition_id = editions.id AND edition_works.ordinal = 0
JOIN works ON works.id = edition_works.work_id
JOIN library_access ON library_access.library_id = editions.library_id
                   AND library_access.user_id = sqlc.arg(user_id)
WHERE editions.format = sqlc.arg(format)
  AND (works.id = sqlc.narg(work_id)
       OR EXISTS (SELECT 1 FROM work_identifiers
                   WHERE work_identifiers.work_id = works.id
                     AND work_identifiers.scheme || ':' || work_identifiers.value = ANY(sqlc.arg(identifiers)::text[]))
       OR EXISTS (SELECT 1 FROM edition_identifiers
                   WHERE edition_identifiers.edition_id = editions.id
                     AND edition_identifiers.scheme || ':' || edition_identifiers.value = ANY(sqlc.arg(identifiers)::text[]))
       OR (sqlc.arg(author_sort)::text <> ''
           AND works.sort_title = sqlc.arg(sort_title)::text
           AND EXISTS (SELECT 1 FROM work_contributors
                         JOIN people ON people.id = work_contributors.person_id
                        WHERE work_contributors.work_id = works.id
                          AND work_contributors.role = 'author'
                          AND people.sort_name = sqlc.arg(author_sort)::text)))
ORDER BY (works.id = sqlc.narg(work_id)) DESC NULLS LAST, editions.created_at DESC, editions.id
LIMIT 1;

-- name: RestoreSetAsidePosition :exec
-- The place, unless the reader already has a newer one in the new copy.
INSERT INTO reading_positions (user_id, edition_id, position_kind, position_value, progress_pct,
                               updated_at, updated_by_device_id, position_label)
SELECT reading_set_aside.user_id,
       sqlc.arg(edition_id)::uuid,
       reading_set_aside.reading->'position'->>'kind',
       reading_set_aside.reading->'position'->>'value',
       coalesce((reading_set_aside.reading->'position'->>'pct')::numeric, 0),
       (reading_set_aside.reading->'position'->>'updated_at')::timestamptz,
       reading_set_aside.reading->'position'->>'device',
       reading_set_aside.reading->'position'->>'label'
FROM reading_set_aside
WHERE reading_set_aside.id = sqlc.arg(id)
  AND reading_set_aside.reading->'position' IS NOT NULL
ON CONFLICT (user_id, edition_id) DO UPDATE
SET position_kind        = EXCLUDED.position_kind,
    position_value       = EXCLUDED.position_value,
    progress_pct         = EXCLUDED.progress_pct,
    updated_at           = EXCLUDED.updated_at,
    updated_by_device_id = EXCLUDED.updated_by_device_id,
    position_label       = EXCLUDED.position_label
WHERE reading_positions.updated_at < EXCLUDED.updated_at;

-- name: RestoreSetAsideBookmarks :exec
-- A place the reader has already marked in the new copy keeps its own
-- bookmark: one per place.
INSERT INTO bookmarks (user_id, edition_id, position_kind, position_value, label, excerpt, fraction, created_at)
SELECT reading_set_aside.user_id,
       sqlc.arg(edition_id)::uuid,
       elem.v->>'kind',
       elem.v->>'value',
       elem.v->>'label',
       elem.v->>'excerpt',
       (elem.v->>'fraction')::double precision,
       (elem.v->>'created_at')::timestamptz
FROM reading_set_aside
CROSS JOIN LATERAL jsonb_array_elements(coalesce(reading_set_aside.reading->'bookmarks', '[]'::jsonb)) AS elem(v)
WHERE reading_set_aside.id = sqlc.arg(id)
ON CONFLICT (user_id, edition_id, position_kind, position_value) DO NOTHING;

-- name: RestoreSetAsideHighlights :exec
-- Likewise one per stretch of text. The place may be keyed 'start' rather
-- than 'value', and either is read.
INSERT INTO highlights (user_id, edition_id, kind, value, color, shared, fraction, section,
                        excerpt, note, created_at, updated_at)
SELECT reading_set_aside.user_id,
       sqlc.arg(edition_id)::uuid,
       coalesce(elem.v->>'kind', 'cfi'),
       coalesce(elem.v->>'value', elem.v->>'start'),
       coalesce(elem.v->>'color', 'yellow'),
       coalesce((elem.v->>'shared')::boolean, false),
       (elem.v->>'fraction')::double precision,
       elem.v->>'section',
       elem.v->>'excerpt',
       elem.v->>'note',
       (elem.v->>'created_at')::timestamptz,
       (elem.v->>'updated_at')::timestamptz
FROM reading_set_aside
CROSS JOIN LATERAL jsonb_array_elements(coalesce(reading_set_aside.reading->'highlights', '[]'::jsonb)) AS elem(v)
WHERE reading_set_aside.id = sqlc.arg(id)
ON CONFLICT (user_id, edition_id, kind, value) DO NOTHING;

-- name: RestoreSetAsideFinished :exec
INSERT INTO finished_records (user_id, edition_id, finished_at)
SELECT reading_set_aside.user_id,
       sqlc.arg(edition_id)::uuid,
       elem.v::timestamptz
FROM reading_set_aside
CROSS JOIN LATERAL jsonb_array_elements_text(coalesce(reading_set_aside.reading->'finished', '[]'::jsonb)) AS elem(v)
WHERE reading_set_aside.id = sqlc.arg(id)
ON CONFLICT DO NOTHING;

-- name: RestoreSetAsideDNF :exec
INSERT INTO reading_dnf (user_id, edition_id, marked_at)
SELECT reading_set_aside.user_id,
       sqlc.arg(edition_id)::uuid,
       (reading_set_aside.reading->>'dnf')::timestamptz
FROM reading_set_aside
WHERE reading_set_aside.id = sqlc.arg(id)
  AND reading_set_aside.reading->'dnf' IS NOT NULL
ON CONFLICT DO NOTHING;

-- name: DeleteReadingSetAside :exec
DELETE FROM reading_set_aside WHERE id = sqlc.arg(id);
