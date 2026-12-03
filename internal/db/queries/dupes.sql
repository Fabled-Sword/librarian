-- name: ListShelfCopies :many
-- Every edition of one library that holds files, with what the duplicate rule
-- needs to judge it (internal/dupes). One row per edition.
--
-- The authors are the primary work's credited authors, in order; the Hardcover
-- answer is the edition's own (hardcover_links), which is what can say that a
-- copy is a different edition. A copy with no files is no copy to keep or drop.
SELECT editions.id AS edition_id,
       editions.format,
       editions.library_id,
       editions.created_at,
       COALESCE(editions.edition_marker, '')::text AS marker,
       COALESCE(editions.part_count, 0)::integer AS part_count,
       edition_hand_edited(editions.id) AS hand_edited,
       COALESCE(editions.title, works.title, '')::text AS title,
       COALESCE((SELECT array_agg(people.name ORDER BY wc.ordinal)
                   FROM work_contributors wc
                   JOIN people ON people.id = wc.person_id
                  WHERE wc.work_id = works.id AND wc.role = 'author'), '{}')::text[] AS authors,
       COALESCE(hl.book_id, 0)::integer AS hardcover_book,
       COALESCE(hl.edition_hc_id, 0)::integer AS hardcover_edition,
       COALESCE(hl.how, '')::text AS how,
       -- Every container the edition's files are in: an ebook copy holding a
       -- format the other does not is another format, never a second copy.
       COALESCE((SELECT array_agg(DISTINCT lower(mf.container))
                   FROM book_groupings bg
                   JOIN grouping_members gm ON gm.grouping_id = bg.id
                   JOIN media_files mf ON mf.id = gm.media_file_id
                  WHERE bg.edition_id = editions.id AND COALESCE(mf.container, '') <> ''), '{}')::text[] AS containers
FROM editions
JOIN edition_works ew ON ew.edition_id = editions.id AND ew.ordinal = 0
JOIN works ON works.id = ew.work_id
LEFT JOIN hardcover_links hl ON hl.edition_id = editions.id AND hl.state = 'linked'
WHERE editions.library_id = sqlc.arg(library_id)
  AND EXISTS (SELECT 1 FROM book_groupings bg
                JOIN grouping_members gm ON gm.grouping_id = bg.id
               WHERE bg.edition_id = editions.id)
ORDER BY editions.created_at, editions.id;

-- name: ListEditionsHeldTwice :many
-- Audiobooks of one library whose content takes a position more than once: the
-- whole book held twice inside one edition. Only audiobooks, because an
-- ebook in another format is kept beside the first and never superseded, and
-- only a candidate list: whether the copies are whole and the same recording
-- is judged on the members.
--
-- OR A COPY MARKED 'duplicate' IN ANOTHER FOLDER: a `same` merge
-- numbers the second copy after the first, so no position repeats, and the
-- book sat refused by every upgrade and extra-format search as "spread across
-- more than one folder". A duplicate beside the book in its own folder is a
-- second name for one payload, and not this pass's.
SELECT bg.edition_id, bg.id AS grouping_id,
       COALESCE(editions.title, '')::text AS title
FROM book_groupings bg
JOIN editions ON editions.id = bg.edition_id
JOIN grouping_members gm ON gm.grouping_id = bg.id AND gm.role IN ('content', 'duplicate')
JOIN media_files mf ON mf.id = gm.media_file_id
WHERE editions.library_id = sqlc.arg(library_id)
  AND editions.format = 'audiobook'
GROUP BY bg.edition_id, bg.id, editions.title
HAVING count(*) FILTER (WHERE gm.role = 'content') > count(DISTINCT gm.ordinal) FILTER (WHERE gm.role = 'content')
    OR (bool_or(gm.role = 'duplicate')
        AND count(DISTINCT regexp_replace(mf.current_path, '/[^/]+$', '')) > 1)
ORDER BY bg.edition_id;

-- name: ListHeldTwiceMembers :many
-- The content of one book held twice, with what tells the copies apart: the
-- folder each file is in, when it was first seen, and the fingerprint of its
-- audio with the tags left out — two copies that differ only in their tags are
-- one recording. paths and held_elsewhere as ListEditionFilesForDelete has
-- them, so a file is removed the way a deleted edition's are.
SELECT media_files.id AS media_file_id,
       gm.ordinal,
       gm.role,
       media_files.current_path,
       media_files.first_seen,
       COALESCE(fp.value, '')::text AS audio_stream,
       file_paths(media_files.id, media_files.current_path)::text[] AS paths,
       EXISTS (SELECT 1
                 FROM grouping_members other
                WHERE other.media_file_id = media_files.id
                  AND other.grouping_id <> gm.grouping_id)::boolean AS held_elsewhere
FROM grouping_members gm
JOIN media_files ON media_files.id = gm.media_file_id
LEFT JOIN file_fingerprints fp ON fp.media_file_id = media_files.id
                              AND fp.kind = 'audio_stream_sha256'
WHERE gm.grouping_id = sqlc.arg(grouping_id)
  AND gm.role IN ('content', 'duplicate')
ORDER BY gm.ordinal, media_files.current_path;

-- name: MakeGroupingMembersContent :execrows
-- The copy of a book held twice that stays is the book's content, whatever a
-- merge called it: the copy kept may be the one marked 'duplicate'.
UPDATE grouping_members SET role = 'content'
WHERE grouping_id = sqlc.arg(grouping_id)
  AND media_file_id = ANY(sqlc.arg(media_file_ids)::uuid[]);

-- name: MarkGroupingMembersDuplicate :execrows
-- The later copy of a book held twice stays in the book as 'duplicate', which
-- playback skips, so the book plays once and its files stay where they are.
UPDATE grouping_members SET role = 'duplicate'
WHERE grouping_id = sqlc.arg(grouping_id)
  AND media_file_id = ANY(sqlc.arg(media_file_ids)::uuid[])
  AND role <> 'duplicate';
