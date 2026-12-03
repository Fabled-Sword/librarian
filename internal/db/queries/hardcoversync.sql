-- A reader's status to their Hardcover. The outbox, the reader's
-- switches, and did-not-finish.

-- Queue a status for a reader's book. Nothing is queued for a reader with no
-- linked account, their switch off, or this book kept off Hardcover — so a
-- reader who never linked produces no rows at all. A newer status replaces an
-- unsent one.
-- name: QueueHardcoverStatus :exec
INSERT INTO hardcover_outbox (user_id, edition_id, status_id)
SELECT @user_id::uuid, @edition_id::uuid, @status_id::integer
WHERE EXISTS (SELECT 1 FROM hardcover_accounts a WHERE a.user_id = @user_id::uuid AND a.sync_status)
  AND NOT EXISTS (SELECT 1 FROM hardcover_sync_skips k
                  WHERE k.user_id = @user_id::uuid AND k.edition_id = @edition_id::uuid)
ON CONFLICT (user_id, edition_id) WHERE state = 'pending'
DO UPDATE SET status_id = EXCLUDED.status_id, queued_at = now(), next_at = now(),
              attempts = 0, result = '';

-- Queue "currently reading" for a book the reader has just begun: only the
-- first time anything is queued for it, and never over a finish or a
-- did-not-finish. A re-listen of a finished book is not news to Hardcover.
-- name: QueueHardcoverStarted :exec
INSERT INTO hardcover_outbox (user_id, edition_id, status_id)
SELECT @user_id::uuid, @edition_id::uuid, 2
WHERE EXISTS (SELECT 1 FROM hardcover_accounts a WHERE a.user_id = @user_id::uuid AND a.sync_status)
  AND NOT EXISTS (SELECT 1 FROM hardcover_sync_skips k
                  WHERE k.user_id = @user_id::uuid AND k.edition_id = @edition_id::uuid)
  AND NOT EXISTS (SELECT 1 FROM hardcover_outbox o
                  WHERE o.user_id = @user_id::uuid AND o.edition_id = @edition_id::uuid)
  AND NOT EXISTS (SELECT 1 FROM finished_records f
                  WHERE f.user_id = @user_id::uuid AND f.edition_id = @edition_id::uuid)
  AND NOT EXISTS (SELECT 1 FROM reading_dnf d
                  WHERE d.user_id = @user_id::uuid AND d.edition_id = @edition_id::uuid)
ON CONFLICT (user_id, edition_id) WHERE state = 'pending' DO NOTHING;

-- The sends that are due, with everything a send needs: the reader's token and
-- switches, the book's Hardcover link, and whether the copy holds only one
-- part of the book. Oldest first.
-- name: ListDueHardcoverSends :many
SELECT o.id, o.user_id, o.edition_id, o.status_id, o.attempts,
       (NOT edition_holds_whole_book(o.edition_id))::boolean AS one_part,
       a.access_token, a.hc_user_id, a.state AS account_state, a.sync_status,
       (a.user_id IS NOT NULL)::boolean AS has_account,
       (k.user_id IS NOT NULL)::boolean AS skipped,
       coalesce(l.state, '')::text AS link_state,
       l.book_id, l.edition_hc_id
FROM hardcover_outbox o
LEFT JOIN hardcover_accounts a ON a.user_id = o.user_id
LEFT JOIN hardcover_sync_skips k ON k.user_id = o.user_id AND k.edition_id = o.edition_id
LEFT JOIN hardcover_links l ON l.edition_id = o.edition_id
WHERE o.state = 'pending' AND o.next_at <= now()
ORDER BY o.next_at, o.id
LIMIT @max_rows;

-- A send that ended: sent, unchanged, skipped or failed.
-- name: FinishHardcoverSend :exec
UPDATE hardcover_outbox
SET state = @state, result = @result, hc_user_book_id = @hc_user_book_id,
    attempts = attempts + 1, done_at = now()
WHERE id = @id AND state = 'pending';

-- A send that must wait: for a link, a re-link, or Hardcover to answer.
-- counts says whether this was a failed try (it counts toward giving up) or
-- only waiting on something else.
-- name: DeferHardcoverSend :exec
UPDATE hardcover_outbox
SET next_at = now() + make_interval(secs => @wait_seconds::double precision),
    result = @result,
    attempts = attempts + CASE WHEN @counts::boolean THEN 1 ELSE 0 END
WHERE id = @id AND state = 'pending';

-- name: MarkHardcoverAccountRelink :exec
UPDATE hardcover_accounts
SET state = 'relink', problem = @problem, checked_at = now()
WHERE user_id = @user_id;

-- name: SetHardcoverSyncStatus :execrows
UPDATE hardcover_accounts SET sync_status = @sync_status WHERE user_id = @user_id;

-- Turning the switch off drops what had not gone yet: off means nothing more
-- is sent, not "later".
-- name: SkipPendingHardcoverSends :exec
UPDATE hardcover_outbox
SET state = 'skipped', result = @result, done_at = now()
WHERE user_id = @user_id AND state = 'pending'
  AND (sqlc.narg(edition_id)::uuid IS NULL OR edition_id = sqlc.narg(edition_id)::uuid);

-- For a book the reader can see: the EXISTS is the ACL, as in
-- MarkFinished.
-- name: AddHardcoverSyncSkip :execrows
INSERT INTO hardcover_sync_skips (user_id, edition_id)
SELECT @user_id, @edition_id
WHERE EXISTS (
    SELECT 1 FROM editions e
    JOIN library_access la ON la.library_id = e.library_id AND la.user_id = @user_id
    WHERE e.id = @edition_id
)
ON CONFLICT DO NOTHING;

-- name: RemoveHardcoverSyncSkip :exec
DELETE FROM hardcover_sync_skips WHERE user_id = @user_id AND edition_id = @edition_id;

-- The detail read's reading extras for one book: did-not-finish, and — when
-- the reader has linked Hardcover — whether this book is kept off it, the
-- last thing that happened to its status there, and the progress last sent
-- or why it was not.
-- name: GetBookHardcoverSync :one
SELECT EXISTS (SELECT 1 FROM reading_dnf d
               WHERE d.user_id = @user_id AND d.edition_id = @edition_id)::boolean AS dnf,
       EXISTS (SELECT 1 FROM hardcover_accounts a WHERE a.user_id = @user_id)::boolean AS linked,
       coalesce((SELECT a.sync_status FROM hardcover_accounts a WHERE a.user_id = @user_id), false)::boolean AS sync_status,
       EXISTS (SELECT 1 FROM hardcover_sync_skips k
               WHERE k.user_id = @user_id AND k.edition_id = @edition_id)::boolean AS skipped,
       coalesce((SELECT o.state FROM hardcover_outbox o
                 WHERE o.user_id = @user_id AND o.edition_id = @edition_id
                 ORDER BY o.queued_at DESC, o.id DESC LIMIT 1), '')::text AS last_state,
       coalesce((SELECT o.result FROM hardcover_outbox o
                 WHERE o.user_id = @user_id AND o.edition_id = @edition_id
                 ORDER BY o.queued_at DESC, o.id DESC LIMIT 1), '')::text AS last_result,
       (SELECT p.sent_seconds FROM hardcover_progress p
        WHERE p.user_id = @user_id AND p.edition_id = @edition_id) AS progress_seconds,
       (SELECT p.sent_pages FROM hardcover_progress p
        WHERE p.user_id = @user_id AND p.edition_id = @edition_id) AS progress_pages,
       coalesce((SELECT p.result FROM hardcover_progress p
                 WHERE p.user_id = @user_id AND p.edition_id = @edition_id), '')::text AS progress_result,
       -- Where the reader's own Hardcover has this book, when they
       -- read their shelves back: 0 when it is not on them, or not read.
       coalesce((SELECT h.status_id FROM hardcover_shelf h
                 JOIN hardcover_links l ON l.book_id = h.hc_book_id
                 WHERE h.user_id = @user_id AND l.edition_id = @edition_id
                 LIMIT 1), 0)::integer AS hc_status,
       EXISTS (SELECT 1 FROM finished_records f
               WHERE f.user_id = @user_id AND f.edition_id = @edition_id)::boolean AS finished_here,
       EXISTS (SELECT 1 FROM reading_positions rp
               WHERE rp.user_id = @user_id AND rp.edition_id = @edition_id)::boolean AS started_here;

-- Did-not-finish, for a book the reader can see (the EXISTS is the ACL,
-- the access rules). Rows removed by UnmarkDNF are the caller's own, so no ACL there:
-- losing a library must not strand a mark they cannot take back.
-- name: MarkDNF :execrows
INSERT INTO reading_dnf (user_id, edition_id)
SELECT @user_id, @edition_id
WHERE EXISTS (
    SELECT 1 FROM editions e
    JOIN library_access la ON la.library_id = e.library_id AND la.user_id = @user_id
    WHERE e.id = @edition_id
)
ON CONFLICT DO NOTHING;

-- name: UnmarkDNF :execrows
DELETE FROM reading_dnf WHERE user_id = @user_id AND edition_id = @edition_id;

-- name: HasReadingPosition :one
SELECT EXISTS (SELECT 1 FROM reading_positions
               WHERE user_id = @user_id AND edition_id = @edition_id)::boolean;

-- A reader's position has moved. The first move after a send is due a
-- few minutes out, and later moves leave that alone, so listening sends every
-- few minutes rather than every save. A stop is due now. Nothing is kept for
-- a reader who has not linked, has sending off, or keeps the book off.
-- name: MarkHardcoverProgress :exec
INSERT INTO hardcover_progress (user_id, edition_id, due_at)
SELECT @user_id::uuid, @edition_id::uuid,
       CASE WHEN @stopped::boolean THEN now()
            ELSE now() + make_interval(secs => @debounce_seconds::double precision) END
WHERE EXISTS (SELECT 1 FROM hardcover_accounts a WHERE a.user_id = @user_id::uuid AND a.sync_status)
  AND NOT EXISTS (SELECT 1 FROM hardcover_sync_skips k
                  WHERE k.user_id = @user_id::uuid AND k.edition_id = @edition_id::uuid)
ON CONFLICT (user_id, edition_id) DO UPDATE
SET due_at = CASE
        WHEN @stopped::boolean THEN now()
        ELSE coalesce(hardcover_progress.due_at,
                      now() + make_interval(secs => @debounce_seconds::double precision))
    END,
    attempts = CASE WHEN hardcover_progress.due_at IS NULL THEN 0 ELSE hardcover_progress.attempts END;

-- The progress sends that are due, with everything a send needs: the reader's
-- position now, the book's format and length, the reader's token and
-- switches, the book's Hardcover link, and whether the reader has finished or
-- given up on it here, and whether the copy holds only one part of the book.
-- name: ListDueHardcoverProgress :many
SELECT p.user_id, p.edition_id, p.attempts, p.sent_seconds, p.sent_pages, p.hc_read_id,
       (NOT edition_holds_whole_book(p.edition_id))::boolean AS one_part,
       e.format, e.runtime_seconds,
       coalesce(rp.position_kind, '')::text AS position_kind,
       coalesce(rp.position_value, '')::text AS position_value,
       coalesce(rp.progress_pct, 0)::double precision AS progress_pct,
       (rp.user_id IS NOT NULL)::boolean AS has_position,
       a.access_token, a.hc_user_id, a.state AS account_state, a.sync_status,
       (a.user_id IS NOT NULL)::boolean AS has_account,
       (k.user_id IS NOT NULL)::boolean AS skipped,
       EXISTS (SELECT 1 FROM finished_records f
               WHERE f.user_id = p.user_id AND f.edition_id = p.edition_id)::boolean AS finished,
       EXISTS (SELECT 1 FROM reading_dnf d
               WHERE d.user_id = p.user_id AND d.edition_id = p.edition_id)::boolean AS dnf,
       coalesce(l.state, '')::text AS link_state,
       l.book_id, l.edition_hc_id
FROM hardcover_progress p
JOIN editions e ON e.id = p.edition_id
LEFT JOIN reading_positions rp ON rp.user_id = p.user_id AND rp.edition_id = p.edition_id
LEFT JOIN hardcover_accounts a ON a.user_id = p.user_id
LEFT JOIN hardcover_sync_skips k ON k.user_id = p.user_id AND k.edition_id = p.edition_id
LEFT JOIN hardcover_links l ON l.edition_id = p.edition_id
WHERE p.due_at IS NOT NULL AND p.due_at <= now()
ORDER BY p.due_at
LIMIT @max_rows;

-- Progress sent: what went, and to which read. Nothing more is due until the
-- position moves again.
-- name: RecordHardcoverProgressSent :exec
UPDATE hardcover_progress
SET due_at = NULL, attempts = 0, sent_seconds = @sent_seconds, sent_pages = @sent_pages,
    sent_at = now(), hc_read_id = @hc_read_id, result = ''
WHERE user_id = @user_id AND edition_id = @edition_id;

-- Progress not sent, and not to be until the position moves: the reason is
-- kept for the book page.
-- name: DropHardcoverProgress :exec
UPDATE hardcover_progress
SET due_at = NULL, attempts = 0, result = @result
WHERE user_id = @user_id AND edition_id = @edition_id;

-- Progress that must wait: counts says whether this was a failed try.
-- name: DeferHardcoverProgress :exec
UPDATE hardcover_progress
SET due_at = now() + make_interval(secs => @wait_seconds::double precision),
    result = @result,
    attempts = attempts + CASE WHEN @counts::boolean THEN 1 ELSE 0 END
WHERE user_id = @user_id AND edition_id = @edition_id;

-- THE READER'S LEDGER: every status queued for their Hardcover, newest
-- first, with what Hardcover said. Their own rows only — the user_id is the
-- whole boundary, and nobody else's reading is reachable from here.
--
-- KEYSET ON (queued_at, id). queued_at moves only when an unsent status is
-- replaced by a newer one, which puts it at the top where news belongs.
--
-- retryable: a failed send that nothing newer has replaced. Once the reader
-- has done something else with the book, sending the old status again would
-- move their Hardcover backwards.
-- name: ListMyHardcoverLedger :many
SELECT o.id, o.edition_id, o.status_id, o.state, o.result, o.attempts,
       o.queued_at, o.done_at,
       coalesce(w.title, '')::text AS title,
       (o.state = 'failed' AND NOT EXISTS (
           SELECT 1 FROM hardcover_outbox n
           WHERE n.user_id = o.user_id AND n.edition_id = o.edition_id
             AND (n.queued_at, n.id) > (o.queued_at, o.id)))::boolean AS retryable
FROM hardcover_outbox o
LEFT JOIN edition_works ew ON ew.edition_id = o.edition_id AND ew.ordinal = 0
LEFT JOIN works w ON w.id = ew.work_id
WHERE o.user_id = @user_id
  AND (sqlc.narg(before_at)::timestamptz IS NULL
       OR (o.queued_at, o.id) < (sqlc.narg(before_at)::timestamptz, sqlc.narg(before_id)::bigint))
ORDER BY o.queued_at DESC, o.id DESC
LIMIT @page_size;

-- The ledger's heading: sends that failed and can be tried again, and sends
-- still waiting.
-- name: CountMyHardcoverLedger :one
SELECT count(*) FILTER (WHERE o.state = 'failed' AND NOT EXISTS (
           SELECT 1 FROM hardcover_outbox n
           WHERE n.user_id = o.user_id AND n.edition_id = o.edition_id
             AND (n.queued_at, n.id) > (o.queued_at, o.id)))::bigint AS failed,
       count(*) FILTER (WHERE o.state = 'pending')::bigint AS pending
FROM hardcover_outbox o
WHERE o.user_id = @user_id;

-- Progress that did not go, or is waiting with a reason. Progress is
-- state, not history, so this is a short list of books with trouble
-- rather than a ledger of every position.
-- name: ListMyHardcoverProgressTrouble :many
SELECT p.edition_id, p.result, p.sent_seconds, p.sent_pages, p.sent_at,
       (p.due_at IS NOT NULL)::boolean AS waiting,
       coalesce(w.title, '')::text AS title
FROM hardcover_progress p
LEFT JOIN edition_works ew ON ew.edition_id = p.edition_id AND ew.ordinal = 0
LEFT JOIN works w ON w.id = ew.work_id
WHERE p.user_id = @user_id AND p.result <> ''
ORDER BY coalesce(w.title, ''), p.edition_id
LIMIT 100;

-- Send a failed status again: a new pending row, so the failure stays on the
-- ledger as what happened. Only the reader's own, only the latest for its
-- book, and not while sending is off or the book is kept off Hardcover —
-- "off" is never undone by a retry.
-- name: RetryHardcoverSend :execrows
INSERT INTO hardcover_outbox (user_id, edition_id, status_id)
SELECT o.user_id, o.edition_id, o.status_id
FROM hardcover_outbox o
WHERE o.id = @id AND o.user_id = @user_id AND o.state = 'failed'
  AND NOT EXISTS (SELECT 1 FROM hardcover_outbox n
                  WHERE n.user_id = o.user_id AND n.edition_id = o.edition_id
                    AND (n.queued_at, n.id) > (o.queued_at, o.id))
  AND EXISTS (SELECT 1 FROM hardcover_accounts a WHERE a.user_id = o.user_id AND a.sync_status)
  AND NOT EXISTS (SELECT 1 FROM hardcover_sync_skips k
                  WHERE k.user_id = o.user_id AND k.edition_id = o.edition_id)
ON CONFLICT (user_id, edition_id) WHERE state = 'pending' DO NOTHING;

-- Send a book's progress again now, after it was not sent.
-- name: RetryHardcoverProgress :execrows
UPDATE hardcover_progress p
SET due_at = now(), attempts = 0
WHERE p.user_id = @user_id AND p.edition_id = @edition_id
  AND p.due_at IS NULL AND p.result <> ''
  AND EXISTS (SELECT 1 FROM hardcover_accounts a WHERE a.user_id = p.user_id AND a.sync_status)
  AND NOT EXISTS (SELECT 1 FROM hardcover_sync_skips k
                  WHERE k.user_id = p.user_id AND k.edition_id = p.edition_id);

-- Sending's health for the admin: counts across every reader, and
-- nothing that says who read what.
-- name: HardcoverSyncHealth :one
SELECT
    (SELECT count(*) FROM hardcover_accounts)::bigint AS readers,
    (SELECT count(*) FROM hardcover_accounts WHERE state = 'relink')::bigint AS relink,
    (SELECT count(*) FROM hardcover_accounts WHERE NOT sync_status)::bigint AS paused,
    (SELECT count(*) FROM hardcover_outbox WHERE state = 'pending')::bigint AS pending,
    (SELECT count(*) FROM hardcover_outbox
     WHERE state IN ('sent', 'unchanged') AND done_at > now() - interval '7 days')::bigint AS sent_week,
    (SELECT count(*) FROM hardcover_outbox
     WHERE state = 'failed' AND done_at > now() - interval '7 days')::bigint AS failed_week,
    (SELECT count(*) FROM hardcover_progress WHERE sent_at > now() - interval '7 days')::bigint AS progress_week,
    (SELECT count(*) FROM hardcover_progress WHERE due_at IS NULL AND result <> '')::bigint AS progress_held;

-- ---------- reading a reader's shelves back ----------

-- The readers whose shelves are due: pulling on, linked and accepted, and
-- either never pulled, pulled more than @every_seconds ago, or asked for now.
-- name: ListDueHardcoverPulls :many
SELECT a.user_id, a.access_token, a.hc_user_id
FROM hardcover_accounts a
WHERE a.pull_shelves AND a.state = 'ok'
  AND (a.pull_due_at <= now()
       OR a.pulled_at IS NULL
       OR a.pulled_at < now() - make_interval(secs => @every_seconds::double precision))
ORDER BY a.pull_due_at NULLS LAST, a.pulled_at NULLS FIRST
LIMIT @max_rows;

-- One book on the reader's Hardcover, as this pull saw it.
-- name: UpsertHardcoverShelf :exec
INSERT INTO hardcover_shelf (user_id, hc_book_id, hc_edition_id, hc_user_book_id, status_id, title, pulled_at, rating)
VALUES (@user_id, @hc_book_id, sqlc.narg(hc_edition_id), @hc_user_book_id, @status_id, @title, @pulled_at,
        sqlc.narg(rating)::double precision)
ON CONFLICT (user_id, hc_book_id) DO UPDATE
SET hc_edition_id = EXCLUDED.hc_edition_id, hc_user_book_id = EXCLUDED.hc_user_book_id,
    status_id = EXCLUDED.status_id, title = EXCLUDED.title, pulled_at = EXCLUDED.pulled_at,
    rating = EXCLUDED.rating;

-- After a FULL pull only: what it did not see is no longer on their shelves.
-- name: DeleteHardcoverShelfBefore :exec
DELETE FROM hardcover_shelf WHERE user_id = @user_id AND pulled_at < @pulled_at;

-- name: RecordHardcoverPull :exec
UPDATE hardcover_accounts
SET pulled_at = CASE WHEN @ok::boolean THEN now() ELSE pulled_at END,
    pull_result = @result,
    pulled_books = CASE WHEN @ok::boolean THEN @books::integer ELSE pulled_books END,
    pull_due_at = NULL
WHERE user_id = @user_id;

-- "Read now", from the reader's Account page.
-- name: RequestHardcoverPull :execrows
UPDATE hardcover_accounts SET pull_due_at = now()
WHERE user_id = @user_id AND pull_shelves;

-- name: SetHardcoverPullSwitches :execrows
UPDATE hardcover_accounts
SET pull_shelves = coalesce(sqlc.narg(pull_shelves)::boolean, pull_shelves),
    -- Turned on: pulled at the next pass rather than in twelve hours.
    pull_due_at = CASE WHEN sqlc.narg(pull_shelves)::boolean AND NOT pull_shelves THEN now()
                       ELSE pull_due_at END
WHERE user_id = @user_id;

-- Turning pulling off forgets what was read: a copy of their shelves is kept
-- only while they want one.
-- name: ForgetHardcoverShelf :exec
DELETE FROM hardcover_shelf WHERE user_id = @user_id;
