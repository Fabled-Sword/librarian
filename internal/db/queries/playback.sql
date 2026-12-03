-- name: ListEditionTracks :many
-- The files that ARE the book, in playback order.
--
-- Content role only. A bonus interview or a publisher's sample sitting in the
-- same directory is a real file in the grouping and is not part of the
-- narrative — the same distinction the book's runtime draws — and playing
-- them in sequence would put an advert in the middle of chapter 12.
--
-- ACL-scoped through the library_access JOIN rather than a WHERE clause a
-- handler can forget, the same shape as ListEditionsForUser. This one hands
-- back the addresses of the actual audio, so the scoping being structural
-- matters more here than anywhere else.
SELECT sqlc.embed(media_files), grouping_members.ordinal
FROM editions
JOIN book_groupings ON book_groupings.edition_id = editions.id
JOIN grouping_members ON grouping_members.grouping_id = book_groupings.id
JOIN media_files ON media_files.id = grouping_members.media_file_id
JOIN library_access ON library_access.library_id = editions.library_id
                   AND library_access.user_id = sqlc.arg(user_id)
WHERE editions.id = sqlc.arg(edition_id)
  AND grouping_members.role = 'content'
ORDER BY grouping_members.ordinal;

-- name: GetMediaFileForUser :one
-- One file, reachable only through a book the caller can see.
--
-- The authorisation for streaming. Returns no row rather than a forbidden
-- error, so the handler answers 404 and an unauthorised probe cannot tell
-- "does not exist" from "exists but is not yours" — the same rule
-- GetVisibleLibrary follows.
--
-- LIMIT 1 because a file could in principle be a member of more than one
-- grouping during a reconciliation, and :one must not fail over a duplicate
-- row when every one of them says the same thing: yes, you may read this.
SELECT media_files.* FROM media_files
JOIN grouping_members ON grouping_members.media_file_id = media_files.id
JOIN book_groupings ON book_groupings.id = grouping_members.grouping_id
JOIN editions ON editions.id = book_groupings.edition_id
JOIN library_access ON library_access.library_id = editions.library_id
                   AND library_access.user_id = sqlc.arg(user_id)
WHERE media_files.id = sqlc.arg(media_file_id)
LIMIT 1;
