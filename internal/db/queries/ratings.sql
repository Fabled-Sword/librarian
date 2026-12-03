-- A READER'S RATING OF A BOOK, half stars on the work, and its way to
-- their Hardcover. A rating is the reader's own and works without Hardcover;
-- the hc_ columns only say whether it is to go there, and what went.
--
-- Ratings are read and written as double precision and stored as numeric(2,1):
-- the column's CHECK keeps them to half steps. 0 in a read is "no rating",
-- since the scale starts at a half.

-- The reader's rating of a book, what became of sending it, and the rating
-- their own Hardcover holds for it when they read their shelves back.
-- name: GetMyWorkRating :one
SELECT coalesce((SELECT r.rating FROM work_ratings r
                 WHERE r.user_id = @user_id AND r.work_id = @work_id), 0)::double precision AS rating,
       coalesce((SELECT r.review FROM work_ratings r
                 WHERE r.user_id = @user_id AND r.work_id = @work_id), '')::text AS review,
       coalesce((SELECT r.review_spoilers FROM work_ratings r
                 WHERE r.user_id = @user_id AND r.work_id = @work_id), false)::boolean AS review_spoilers,
       coalesce((SELECT r.hc_result FROM work_ratings r
                 WHERE r.user_id = @user_id AND r.work_id = @work_id), '')::text AS hc_result,
       EXISTS (SELECT 1 FROM work_ratings r
               WHERE r.user_id = @user_id AND r.work_id = @work_id
                 AND r.hc_due_at IS NOT NULL)::boolean AS hc_pending,
       EXISTS (SELECT 1 FROM work_ratings r
               WHERE r.user_id = @user_id AND r.work_id = @work_id
                 AND r.hc_due_at IS NULL AND r.hc_sent_at IS NOT NULL)::boolean AS hc_sent,
       coalesce((SELECT h.rating FROM hardcover_shelf h
                 JOIN hardcover_links l ON l.book_id = h.hc_book_id
                 JOIN edition_works ew ON ew.edition_id = l.edition_id
                 WHERE h.user_id = @user_id AND ew.work_id = @work_id AND h.rating IS NOT NULL
                 LIMIT 1), 0)::double precision AS hc_rating;

-- The reader rates a book or reviews it, or takes either back (NULL, ''). It
-- is due to go to their Hardcover when they send their reading there and keep
-- this copy on — and what is taken back goes only when ours went before, so
-- taking back what never left does not clear what they wrote on Hardcover.
-- name: SetWorkRating :exec
INSERT INTO work_ratings (user_id, work_id, rating, review, review_spoilers, edition_id, rated_at, hc_due_at)
SELECT @user_id::uuid, @work_id::uuid, sqlc.narg(rating)::double precision, @review::text,
       @review_spoilers::boolean, @edition_id::uuid, now(),
       CASE WHEN EXISTS (SELECT 1 FROM hardcover_accounts a WHERE a.user_id = @user_id::uuid AND a.sync_status)
             AND NOT EXISTS (SELECT 1 FROM hardcover_sync_skips k
                             WHERE k.user_id = @user_id::uuid AND k.edition_id = @edition_id::uuid)
             AND (sqlc.narg(rating)::double precision IS NOT NULL OR @review::text <> '')
            THEN now() END
ON CONFLICT (user_id, work_id) DO UPDATE
SET rating = EXCLUDED.rating, review = EXCLUDED.review, review_spoilers = EXCLUDED.review_spoilers,
    edition_id = EXCLUDED.edition_id, rated_at = EXCLUDED.rated_at,
    hc_due_at = CASE
        WHEN EXCLUDED.rating IS NOT NULL OR EXCLUDED.review <> '' THEN EXCLUDED.hc_due_at
        WHEN (work_ratings.hc_sent_rating IS NOT NULL OR work_ratings.hc_sent_review IS NOT NULL)
             AND EXISTS (SELECT 1 FROM hardcover_accounts a WHERE a.user_id = EXCLUDED.user_id AND a.sync_status)
            THEN now()
    END,
    hc_attempts = 0, hc_result = '';

-- The ratings due to go, with everything a send needs. The Hardcover book is
-- the rated copy's link, else any linked copy of the same book.
-- name: ListDueHardcoverRatings :many
SELECT r.user_id, r.work_id, r.rated_at, r.hc_attempts,
       coalesce(r.rating, 0)::double precision AS rating,
       coalesce(r.hc_sent_rating, 0)::double precision AS sent_rating,
       r.review, r.review_spoilers,
       coalesce(r.hc_sent_review, '')::text AS sent_review,
       a.access_token, a.hc_user_id, a.state AS account_state, a.sync_status,
       coalesce(a.scope, '')::text AS scope,
       (a.user_id IS NOT NULL)::boolean AS has_account,
       EXISTS (SELECT 1 FROM hardcover_sync_skips k
               WHERE k.user_id = r.user_id AND k.edition_id = r.edition_id)::boolean AS skipped,
       coalesce(l.book_id, 0)::integer AS book_id,
       coalesce(l.edition_hc_id, 0)::integer AS edition_hc_id
FROM work_ratings r
LEFT JOIN hardcover_accounts a ON a.user_id = r.user_id
LEFT JOIN LATERAL (
    SELECT hl.book_id, hl.edition_hc_id
    FROM hardcover_links hl
    JOIN edition_works ew ON ew.edition_id = hl.edition_id
    WHERE ew.work_id = r.work_id AND hl.state = 'linked' AND hl.book_id IS NOT NULL
    ORDER BY (hl.edition_id = r.edition_id) DESC NULLS LAST
    LIMIT 1
) l ON true
WHERE r.hc_due_at IS NOT NULL AND r.hc_due_at <= now()
ORDER BY r.hc_due_at
LIMIT @max_rows;

-- Sent, or found already there: what Hardcover now holds from us, and what
-- was left and why (a review their sign-in may not send). Only for the rating
-- that was sent — one made since stays due.
-- name: RecordHardcoverRatingSent :exec
UPDATE work_ratings
SET hc_due_at = NULL, hc_attempts = 0, hc_result = @result, hc_sent_at = now(),
    hc_sent_rating = sqlc.narg(sent_rating)::double precision,
    hc_sent_review = sqlc.narg(sent_review)::text
WHERE user_id = @user_id AND work_id = @work_id AND rated_at = @rated_at;

-- Not sent, and not to be until the reader rates again: the reason is kept
-- for the book page.
-- name: DropHardcoverRating :exec
UPDATE work_ratings
SET hc_due_at = NULL, hc_attempts = 0, hc_result = @result
WHERE user_id = @user_id AND work_id = @work_id AND rated_at = @rated_at;

-- A rating that must wait: counts says whether this was a failed try.
-- name: DeferHardcoverRating :exec
UPDATE work_ratings
SET hc_due_at = now() + make_interval(secs => @wait_seconds::double precision),
    hc_result = @result,
    hc_attempts = hc_attempts + CASE WHEN @counts::boolean THEN 1 ELSE 0 END
WHERE user_id = @user_id AND work_id = @work_id;
