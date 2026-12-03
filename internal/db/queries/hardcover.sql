-- name: ListEditionsToLinkHardcover :many
-- The editions whose Hardcover link is missing or due another look,
-- with what the resolver asks by: the catalogue's Hardcover book for the
-- edition's first work, and the edition's own ASIN and ISBNs.
--
-- Due again: never looked at; not linked and a week old (the catalogue or
-- Hardcover may know it now); or linked to a book the catalogue no longer
-- names. A person's pick is never due.
--
-- A LINK THE EDITION'S OWN ASIN OR ISBN MADE is due weekly rather than every
-- run when its book is not the catalogue's: that is the answer the
-- pass settled on deliberately — the identifier's book, the same title and
-- author as the catalogue's — so asking again each run would only spend two
-- Hardcover calls to reach it again.
--
-- The work's title and authors come with it, for that settling.
SELECT editions.id AS edition_id,
       editions.format,
       COALESCE((SELECT works.title FROM edition_works ew JOIN works ON works.id = ew.work_id
                  WHERE ew.edition_id = editions.id AND ew.ordinal = 0), '')::text AS work_title,
       COALESCE((SELECT work_author_names(ew.work_id) FROM edition_works ew
                  WHERE ew.edition_id = editions.id AND ew.ordinal = 0), '{}')::text[] AS work_authors,
       COALESCE((SELECT wi.value FROM edition_works ew
                   JOIN work_identifiers wi ON wi.work_id = ew.work_id AND wi.scheme = 'hardcover'
                  WHERE ew.edition_id = editions.id AND ew.ordinal = 0
                  ORDER BY wi.value LIMIT 1), '')::text AS work_book,
       COALESCE((SELECT ei.value FROM edition_identifiers ei
                  WHERE ei.edition_id = editions.id AND ei.scheme IN ('audible_asin', 'asin')
                  ORDER BY ei.scheme = 'audible_asin' DESC, ei.value LIMIT 1), '')::text AS asin,
       COALESCE((SELECT ei.value FROM edition_identifiers ei
                  WHERE ei.edition_id = editions.id AND ei.scheme = 'isbn13'
                  ORDER BY ei.value LIMIT 1), '')::text AS isbn13,
       COALESCE((SELECT ei.value FROM edition_identifiers ei
                  WHERE ei.edition_id = editions.id AND ei.scheme = 'isbn10'
                  ORDER BY ei.value LIMIT 1), '')::text AS isbn10
FROM editions
LEFT JOIN hardcover_links hl ON hl.edition_id = editions.id
WHERE hl.edition_id IS NULL
   OR (hl.chosen_by IS NULL AND hl.state <> 'linked' AND hl.checked_at < now() - interval '7 days')
   OR (hl.chosen_by IS NULL AND hl.state = 'linked' AND hl.how <> 'person'
       AND (hl.how NOT IN ('asin', 'isbn') OR hl.checked_at < now() - interval '7 days')
       AND EXISTS (SELECT 1 FROM edition_works ew
                     JOIN work_identifiers wi ON wi.work_id = ew.work_id AND wi.scheme = 'hardcover'
                    WHERE ew.edition_id = editions.id AND ew.ordinal = 0)
       AND NOT EXISTS (SELECT 1 FROM edition_works ew
                         JOIN work_identifiers wi ON wi.work_id = ew.work_id AND wi.scheme = 'hardcover'
                        WHERE ew.edition_id = editions.id AND ew.ordinal = 0
                          AND wi.value = hl.book_id::text))
ORDER BY hl.checked_at NULLS FIRST, editions.id
LIMIT sqlc.arg(page_limit);

-- name: UpsertHardcoverLink :exec
-- The resolver's answer for one edition. Never over a person's pick.
INSERT INTO hardcover_links (edition_id, state, book_id, edition_hc_id, how, reason, checked_at)
VALUES (sqlc.arg(edition_id), sqlc.arg(state), sqlc.narg(book_id), sqlc.narg(edition_hc_id),
        sqlc.arg(how), sqlc.arg(reason), now())
ON CONFLICT (edition_id) DO UPDATE
   SET state = EXCLUDED.state, book_id = EXCLUDED.book_id,
       edition_hc_id = EXCLUDED.edition_hc_id, how = EXCLUDED.how,
       reason = EXCLUDED.reason, checked_at = now()
 WHERE hardcover_links.chosen_by IS NULL;

-- name: GetHardcoverLink :one
SELECT * FROM hardcover_links WHERE edition_id = sqlc.arg(edition_id);

-- name: CountHardcoverLinks :many
-- Coverage, by state, over every edition on the shelf: an edition never looked
-- at counts as 'unchecked'.
SELECT COALESCE(hl.state, 'unchecked')::text AS state,
       (hl.edition_hc_id IS NOT NULL)::boolean AS has_edition,
       count(*)::bigint AS n
FROM editions
LEFT JOIN hardcover_links hl ON hl.edition_id = editions.id
GROUP BY 1, 2
ORDER BY 1, 2;

-- name: PickHardcoverBook :execrows
-- A person naming a book's Hardcover book: stored as theirs, so the
-- resolver never re-derives over it. can_manage, like a cover — the link is
-- one row every reader of the library then syncs against.
INSERT INTO hardcover_links (edition_id, state, book_id, edition_hc_id, how, reason, chosen_by, checked_at)
SELECT editions.id, 'linked', sqlc.arg(book_id), sqlc.narg(edition_hc_id), 'person', '',
       sqlc.arg(user_id), now()
FROM editions
WHERE editions.id = sqlc.arg(edition_id)
  AND EXISTS (SELECT 1 FROM library_access
               WHERE library_access.library_id = editions.library_id
                 AND library_access.user_id = sqlc.arg(user_id)
                 AND library_access.can_manage)
ON CONFLICT (edition_id) DO UPDATE
   SET state = 'linked', book_id = EXCLUDED.book_id, edition_hc_id = EXCLUDED.edition_hc_id,
       how = 'person', reason = '', chosen_by = EXCLUDED.chosen_by, checked_at = now();

-- name: ClearHardcoverLink :execrows
-- Forget a book's link so the resolver works it out afresh — the undo of a
-- person's pick. can_manage, as the pick.
DELETE FROM hardcover_links
USING editions
WHERE hardcover_links.edition_id = editions.id
  AND editions.id = sqlc.arg(edition_id)
  AND EXISTS (SELECT 1 FROM library_access
               WHERE library_access.library_id = editions.library_id
                 AND library_access.user_id = sqlc.arg(user_id)
                 AND library_access.can_manage);

-- A reader's own Hardcover account. Everything but the tokens: this is
-- what the API may show them.
-- name: GetMyHardcoverAccount :one
SELECT method, hc_user_id, hc_username, state, problem, linked_at, checked_at, sync_status, scope,
       pull_shelves, pulled_at, pull_result, pulled_books,
       (pull_due_at IS NOT NULL)::boolean AS pull_asked
FROM hardcover_accounts
WHERE user_id = $1;

-- The one read of a reader's token, for talking to Hardcover as them. Never
-- for a response body.
-- name: GetHardcoverAccountToken :one
SELECT access_token
FROM hardcover_accounts
WHERE user_id = $1;

-- Linking again replaces the old link whole: a new token, a new identity, a
-- clean state.
-- name: UpsertHardcoverAccount :exec
INSERT INTO hardcover_accounts (user_id, method, access_token, refresh_token, expires_at,
                                hc_user_id, hc_username, scope, state, problem, linked_at, checked_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 'ok', '', now(), now())
ON CONFLICT (user_id) DO UPDATE
SET method = EXCLUDED.method,
    scope = EXCLUDED.scope,
    access_token = EXCLUDED.access_token,
    refresh_token = EXCLUDED.refresh_token,
    expires_at = EXCLUDED.expires_at,
    hc_user_id = EXCLUDED.hc_user_id,
    hc_username = EXCLUDED.hc_username,
    state = 'ok',
    problem = '',
    linked_at = now(),
    checked_at = now();

-- The outcome of checking a stored token again. A refusal is 'relink' with
-- Hardcover's reason; an answer is 'ok' and may carry a changed username.
-- name: SetHardcoverAccountState :exec
UPDATE hardcover_accounts
SET state = @state,
    problem = @problem,
    hc_username = CASE WHEN @hc_username::text = '' THEN hc_username ELSE @hc_username::text END,
    checked_at = now()
WHERE user_id = @user_id;

-- name: DeleteHardcoverAccount :execrows
DELETE FROM hardcover_accounts
WHERE user_id = $1;

-- A reader's Hardcover sign-in under way. Starting again replaces it.
-- name: StartHardcoverDeviceGrant :exec
INSERT INTO hardcover_device_grants (user_id, device_code, user_code, verification_uri,
                                     verification_uri_complete, interval_seconds, next_poll_at, expires_at)
VALUES (@user_id, @device_code, @user_code, @verification_uri, @verification_uri_complete,
        @interval_seconds::integer, now() + make_interval(secs => @interval_seconds::integer), @expires_at)
ON CONFLICT (user_id) DO UPDATE
SET device_code = EXCLUDED.device_code, user_code = EXCLUDED.user_code,
    verification_uri = EXCLUDED.verification_uri,
    verification_uri_complete = EXCLUDED.verification_uri_complete,
    interval_seconds = EXCLUDED.interval_seconds, next_poll_at = EXCLUDED.next_poll_at,
    expires_at = EXCLUDED.expires_at, created_at = now();

-- name: GetHardcoverDeviceGrant :one
SELECT * FROM hardcover_device_grants WHERE user_id = $1;

-- The next ask is no sooner than the interval; slow_down raises the interval.
-- name: WaitHardcoverDeviceGrant :exec
UPDATE hardcover_device_grants
SET interval_seconds = @interval_seconds::integer,
    next_poll_at = now() + make_interval(secs => @interval_seconds::integer)
WHERE user_id = @user_id;

-- name: EndHardcoverDeviceGrant :exec
DELETE FROM hardcover_device_grants WHERE user_id = $1;

-- A reader's credentials whole, for refreshing a signed-in token. Never for a
-- response body.
-- name: GetHardcoverAccountAuth :one
SELECT method, access_token, refresh_token, expires_at, state
FROM hardcover_accounts
WHERE user_id = $1;

-- A refreshed token pair. Written only if the refresh token spent is still the
-- stored one, so two refreshes can never both land: a refresh token is good
-- once, and Hardcover revokes the whole chain if one is used twice.
-- name: StoreRefreshedHardcoverTokens :execrows
UPDATE hardcover_accounts
SET access_token = @access_token, refresh_token = @refresh_token, expires_at = @expires_at,
    -- A refresh that does not say its scope keeps the one the sign-in had.
    scope = CASE WHEN @scope::text = '' THEN scope ELSE @scope::text END,
    state = 'ok', problem = '', checked_at = now()
WHERE user_id = @user_id AND refresh_token = @spent_refresh_token;
