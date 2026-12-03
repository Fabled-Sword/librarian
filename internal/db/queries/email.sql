-- The outbox. Attempts and outcomes only — never a message body, and never
-- anything derived from an invite token: the message carries the token,
-- and invites store only its hash.

-- name: CreateEmailDelivery :one
-- Recorded BEFORE the send is attempted, so a crash mid-delivery leaves a
-- pending row rather than no evidence that anything was tried.
INSERT INTO email_deliveries (to_address, kind)
VALUES (sqlc.arg(to_address), sqlc.arg(kind))
RETURNING *;

-- name: CompleteEmailDelivery :exec
-- One statement for both outcomes. A CHECK pairs status with
-- completed_at, so a caller cannot mark a row sent without dating it.
UPDATE email_deliveries
SET status = sqlc.arg(status),
    attempts = sqlc.arg(attempts),
    last_error = sqlc.arg(last_error),
    completed_at = now()
WHERE id = sqlc.arg(delivery_id);

-- name: ListRecentEmailDeliveries :many
-- The admin screen's tail. Bounded rather than paginated: this is a diagnostic
-- ("did Sam get their invite"), and an operator scrolling months of send
-- history is not a workflow worth building.
SELECT * FROM email_deliveries
ORDER BY created_at DESC
LIMIT sqlc.arg(row_limit);

-- name: FailStalePendingDeliveries :exec
-- Called once at startup.
--
-- A delivery in flight when the process stopped cannot be resumed: the invite
-- token lived only in that goroutine's memory, by design. Marking these failed
-- is the honest record — the alternative is a row that says "pending" forever
-- and an operator waiting for something that will never happen.
UPDATE email_deliveries
SET status = 'failed',
    last_error = 'the service restarted before delivery finished — the invite link is still valid, send it manually',
    completed_at = now()
WHERE status = 'pending';
