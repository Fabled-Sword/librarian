-- SETTINGS -> LOG: the books earlier versions moved, newest first, each row
-- linked to its book. Nothing is added to it any more.
--
-- KEYSET ON (at, kind, key), newest first. The list only grows at the top, so
-- an offset would hand the next page rows it already showed whenever a book
-- was filed while a person was scrolling. A row's at is when the move
-- happened, which never changes.

-- name: ListLog :many
SELECT u.kind, u.at, u.key, u.name, u.place_from, u.place_to, u.occasion,
       u.renamed, u.gathered, u.author,
       w.id AS work_id,
       coalesce(w.title, '')::text AS work_title,
       -- THE BOOK THE ROW LINKS TO: the copy itself when the row names one,
       -- otherwise the newest copy of the work on the shelf, a copy that IS
       -- the book before an omnibus that holds it.
       coalesce((SELECT e.id FROM editions e WHERE e.id = u.edition_id), (
           SELECT ew.edition_id FROM edition_works ew
             JOIN editions e ON e.id = ew.edition_id
            WHERE ew.work_id = w.id
            ORDER BY ew.ordinal, e.created_at DESC, e.id
            LIMIT 1
       ))::uuid AS edition_id
  FROM (
        SELECT 'filing'::text AS kind, f.filed_at AS at, f.id::text AS key,
               f.title AS name, f.from_dir AS place_from, f.to_dir AS place_to,
               f.occasion, f.renamed, f.gathered, f.author, f.work_id, f.edition_id
          FROM filing_moves f
       ) u
  LEFT JOIN works w ON w.id = u.work_id
 WHERE u.kind = ANY(sqlc.arg(kinds)::text[])
   AND (sqlc.narg(before_at)::timestamptz IS NULL
        OR (u.at, u.kind, u.key) < (sqlc.narg(before_at)::timestamptz,
                                    sqlc.narg(before_kind)::text,
                                    sqlc.narg(before_key)::text))
 ORDER BY u.at DESC, u.kind DESC, u.key DESC
 LIMIT sqlc.arg(page_size)::int;

-- name: CountLog :one
-- Each chip's number.
SELECT (SELECT count(*) FROM filing_moves)::bigint AS filing;
