-- THE EBOOK READER: what it keeps per person beyond a place.

-- name: GetMyReaderSettings :one
SELECT reader_settings FROM users WHERE id = @user_id;

-- name: SetMyReaderSettings :exec
UPDATE users SET reader_settings = @settings::jsonb, updated_at = now()
WHERE id = @user_id;

-- name: ListMyBookmarks :many
-- A reader's bookmarks in one book, in book order — and none at all once the
-- book is no longer theirs to see: a bookmark is kept, not shown.
SELECT bookmarks.* FROM bookmarks
WHERE bookmarks.user_id = @user_id AND bookmarks.edition_id = @edition_id
  AND EXISTS (SELECT 1 FROM editions
              JOIN library_access ON library_access.library_id = editions.library_id
                                 AND library_access.user_id = @user_id
              WHERE editions.id = @edition_id)
ORDER BY bookmarks.fraction NULLS LAST, bookmarks.created_at;

-- name: AddMyBookmark :one
-- Writes nothing for a book the reader cannot see: no row is no such book. A
-- place already marked is the same bookmark, its label and words renewed.
INSERT INTO bookmarks (user_id, edition_id, position_kind, position_value, label, excerpt, fraction)
SELECT @user_id, editions.id, @position_kind::text, @position_value::text,
       sqlc.narg(label)::text, sqlc.narg(excerpt)::text, sqlc.narg(fraction)::float8
FROM editions
JOIN library_access ON library_access.library_id = editions.library_id
                   AND library_access.user_id = @user_id
WHERE editions.id = @edition_id
ON CONFLICT (user_id, edition_id, position_kind, position_value) DO UPDATE
SET label = EXCLUDED.label, excerpt = EXCLUDED.excerpt, fraction = EXCLUDED.fraction
RETURNING *;

-- name: DeleteMyBookmark :execrows
-- Only the reader's own.
DELETE FROM bookmarks
WHERE id = @id AND user_id = @user_id AND edition_id = @edition_id;

-- name: ListHighlightsInBook :many
-- A reader's own highlights in a book, and those other readers shared there,
-- in book order — none at all once the book is not theirs to see.
-- A shared highlight is shown under its reader's name.
SELECT sqlc.embed(highlights),
       users.display_name AS by_name,
       (highlights.user_id = @user_id)::bool AS mine
FROM highlights
JOIN users ON users.id = highlights.user_id
WHERE highlights.edition_id = @edition_id
  AND (highlights.user_id = @user_id OR highlights.shared)
  AND EXISTS (SELECT 1 FROM editions
              JOIN library_access ON library_access.library_id = editions.library_id
                                 AND library_access.user_id = @user_id
              WHERE editions.id = @edition_id)
ORDER BY highlights.fraction NULLS LAST, highlights.created_at;

-- name: AddMyHighlight :one
-- Writes nothing for a book the reader cannot see: no row is no such book. A
-- stretch of text already highlighted is the same highlight, renewed.
INSERT INTO highlights (user_id, edition_id, kind, value, color, shared, note, excerpt, section, fraction)
SELECT @user_id, editions.id, @kind::text, @value::text, @color::text, @shared::bool,
       sqlc.narg(note)::text, sqlc.narg(excerpt)::text, sqlc.narg(section)::text,
       sqlc.narg(fraction)::float8
FROM editions
JOIN library_access ON library_access.library_id = editions.library_id
                   AND library_access.user_id = @user_id
WHERE editions.id = @edition_id
ON CONFLICT (user_id, edition_id, kind, value) DO UPDATE
SET color = EXCLUDED.color, shared = EXCLUDED.shared, note = EXCLUDED.note,
    excerpt = EXCLUDED.excerpt, section = EXCLUDED.section, fraction = EXCLUDED.fraction,
    updated_at = now()
RETURNING *;

-- name: UpdateMyHighlight :one
-- The reader's own only: its note, its colour, and whether it is shared.
UPDATE highlights
SET note = sqlc.narg(note)::text, color = @color::text, shared = @shared::bool, updated_at = now()
WHERE id = @id AND user_id = @user_id AND edition_id = @edition_id
RETURNING *;

-- name: DeleteMyHighlight :execrows
-- Only the reader's own.
DELETE FROM highlights
WHERE id = @id AND user_id = @user_id AND edition_id = @edition_id;

-- name: ForgetPlaceBeforeJump :exec
-- The reader's last automatic bookmark in a book, before a newer one is made.
DELETE FROM bookmarks
WHERE user_id = @user_id AND edition_id = @edition_id AND automatic;

-- name: MarkPlaceBeforeJump :exec
-- Where a listener was before their place jumped. A place they marked
-- themselves is kept as theirs.
INSERT INTO bookmarks (user_id, edition_id, position_kind, position_value, label, fraction, automatic)
VALUES (@user_id, @edition_id, 'seconds', @position_value::text, @label::text, sqlc.narg(fraction)::float8, true)
ON CONFLICT (user_id, edition_id, position_kind, position_value) DO NOTHING;
