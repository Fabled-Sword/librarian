-- Users, sessions and invites: who you are, how you stay logged in, and how a
-- new person gets an account.
--
-- Two rules govern this file and neither is optional:
--
--   1. A token NEVER leaves the database and NEVER enters it in the clear. The
--      caller hashes; these queries only ever see the hash. That is why no
--      query here selects `token_hash` back out.
--   2. An expired or spent credential is INVISIBLE, not returned-with-a-flag.
--      A caller cannot forget a check it was never offered. Same discipline
--      GetProviderCache uses for cache expiry.

-- ---------- users ----------

-- name: CountUsers :one
-- The setup window's gate. Registration is open only while this is 0 AND the
-- process has been up less than the configured window — both, so
-- the window can never reopen once anybody has registered.
SELECT count(*)::bigint AS total FROM users;

-- name: CreateUser :one
-- password_hash is bcrypt of a human-chosen password — the one place in this
-- file where a slow KDF is right.
INSERT INTO users (username, display_name, password_hash, is_admin)
VALUES (sqlc.arg(username), sqlc.arg(display_name), sqlc.arg(password_hash), sqlc.arg(is_admin))
RETURNING *;

-- name: GetUserByUsername :one
-- The login lookup. The caller MUST still run a constant-time compare against a
-- dummy hash when this returns no row — otherwise "user does not exist" answers
-- measurably faster than "wrong password" and the endpoint becomes a username
-- oracle.
SELECT * FROM users WHERE username = sqlc.arg(username);

-- name: ListUsers :many
-- The admin user list. Selected explicitly rather than `*`: password_hash has
-- no business crossing this boundary even though it is only a hash.
SELECT id, username, display_name, is_admin,
       languages, created_at, updated_at
FROM users ORDER BY username;

-- name: SetUserLanguages :one
-- The languages a person reads, first one primary. The caller folds and
-- validates the set (api.cleanLanguages); the column's CHECK is the backstop.
UPDATE users SET languages = sqlc.arg(languages)::text[], updated_at = now()
WHERE id = sqlc.arg(user_id)
RETURNING *;

-- ---------- sessions ----------

-- name: CreateSession :one
INSERT INTO sessions (token_hash, user_id, expires_at, user_agent, ip)
VALUES (sqlc.arg(token_hash), sqlc.arg(user_id), sqlc.arg(expires_at),
        sqlc.arg(user_agent), sqlc.arg(ip))
RETURNING *;

-- name: GetSessionUser :one
-- Every authenticated request runs this. Returns the USER, because that is what
-- the middleware puts in the request context — a session row on its own tells
-- the handler nothing it can authorise with.
--
-- `expires_at > now()` is in the WHERE clause, not left to the caller: an
-- expired session is not a session, and a version of this that returned the row
-- plus an `expired` boolean is one forgotten `if` away from authenticating
-- somebody indefinitely.
--
-- created_at comes back because renewal derives the new expiry from the
-- session's ORIGINAL SPAN (expires_at - created_at) rather than from the
-- current TTL setting. Two reasons. The session does not record whether
-- "remember me" was ticked, so the setting alone cannot say which of the two
-- lifetimes to renew with — and a session granted 90 days would silently be cut
-- to 7 on its next request. And it keeps the settings table off the
-- per-request path entirely.
SELECT sqlc.embed(users), sessions.created_at, sessions.expires_at,
       sessions.last_seen_at
FROM sessions
JOIN users ON users.id = sessions.user_id
WHERE sessions.token_hash = sqlc.arg(token_hash)
  AND sessions.expires_at > now();

-- name: TouchSession :exec
-- Idle tracking, and the sliding-window renewal if one is configured. Separate
-- from GetSessionUser so a read of the session is not silently also a write —
-- that matters for a read-replica later, and it lets the caller skip the write
-- when nothing has changed for a while.
UPDATE sessions SET last_seen_at = now(), expires_at = sqlc.arg(expires_at),
                    last_ip = sqlc.arg(last_ip)
WHERE token_hash = sqlc.arg(token_hash);

-- name: DeleteSession :exec
-- Logout.
DELETE FROM sessions WHERE token_hash = sqlc.arg(token_hash);

-- name: ListUserSessions :many
-- Account's "where you are signed in". current says which row is the
-- one asking, compared here so the hash never travels back out. Expired
-- sessions are not sessions.
SELECT id, created_at, last_seen_at, expires_at, user_agent, ip, last_ip,
       (token_hash = sqlc.arg(current_hash))::boolean AS current
FROM sessions
WHERE user_id = sqlc.arg(user_id) AND expires_at > now()
ORDER BY (token_hash = sqlc.arg(current_hash)) DESC, last_seen_at DESC;

-- name: DeleteUserSessionByID :execrows
-- End one of your own sessions. Scoped by user_id, so somebody else's id ends
-- nothing and the caller answers 404.
DELETE FROM sessions WHERE id = sqlc.arg(id) AND user_id = sqlc.arg(user_id);

-- name: DeleteOtherUserSessions :execrows
-- "Sign out everywhere else", and what a password change does: every session
-- of the user's but the one asking.
DELETE FROM sessions
WHERE user_id = sqlc.arg(user_id) AND token_hash <> sqlc.arg(keep_hash);

-- name: SetUserPassword :exec
UPDATE users SET password_hash = sqlc.arg(password_hash), updated_at = now()
WHERE id = sqlc.arg(user_id);

-- name: DeleteExpiredSessions :exec
-- The sweep. Nothing depends on it for correctness — GetSessionUser already
-- hides expired rows — so it exists only to stop the table growing without
-- bound, and may run on any cadence.
DELETE FROM sessions WHERE expires_at <= now();

-- ---------- invites ----------

-- name: CreateInvite :one
INSERT INTO invites (token_hash, created_by_user_id, email, note, expires_at)
VALUES (sqlc.arg(token_hash), sqlc.narg(created_by_user_id), sqlc.arg(email),
        sqlc.arg(note), sqlc.arg(expires_at))
RETURNING *;

-- name: AddInviteLibrary :exec
-- One library a new invite grants. Selecting from libraries drops an id that
-- names no library (one deleted while the form was open) rather than failing
-- the whole invite, and ON CONFLICT makes a library listed twice one grant.
INSERT INTO invite_libraries (invite_id, library_id, can_manage)
SELECT sqlc.arg(invite_id), libraries.id, sqlc.arg(can_manage)
FROM libraries
WHERE libraries.id = sqlc.arg(library_id)
ON CONFLICT (invite_id, library_id) DO NOTHING;

-- name: ListPendingInviteLibraries :many
-- What each pending invite grants, for the admin's list: the same pending
-- test as ListPendingInvites, so the two cannot disagree about which invites
-- are still waiting.
SELECT invite_libraries.invite_id, libraries.id AS library_id, libraries.name,
       invite_libraries.can_manage
FROM invite_libraries
JOIN invites ON invites.id = invite_libraries.invite_id
JOIN libraries ON libraries.id = invite_libraries.library_id
WHERE invites.used_at IS NULL AND invites.expires_at > now()
ORDER BY libraries.name;

-- name: ListPendingInvites :many
-- The admin's pending list. Columns named explicitly because `*` would return
-- token_hash — and while a hash is not the token, an admin screen has no reason
-- to hold it, and a JSON handler that spreads the row would publish it.
--
-- The token itself is shown EXACTLY ONCE, at creation, and never retrievable
-- again. If it is lost, revoke and re-issue.
SELECT invites.id, invites.created_by_user_id, invites.email, invites.note,
       invites.created_at, invites.expires_at,
       users.display_name AS created_by_name
FROM invites
LEFT JOIN users ON users.id = invites.created_by_user_id
WHERE invites.used_at IS NULL AND invites.expires_at > now()
ORDER BY invites.created_at DESC;

-- name: ClaimInvite :one
-- Spending an invite, atomically.
--
-- ONE statement, and that is the whole point. The WHERE clause carries the
-- validity check, so two people racing the same token cannot both succeed:
-- Postgres serialises the UPDATE, the first sets used_at, and the second matches
-- zero rows and gets no row back.
--
-- The caller runs this inside the same transaction that creates the user, and
-- rolls back when it returns nothing. That ordering is forced — used_by_user_id
-- needs an id that does not exist until the user is inserted — and the
-- transaction is what stops a failed claim leaving an account behind.
UPDATE invites
SET used_at = now(), used_by_user_id = sqlc.arg(used_by_user_id)
WHERE token_hash = sqlc.arg(token_hash)
  AND used_at IS NULL
  AND expires_at > now()
RETURNING *;

-- name: GrantInviteLibraries :exec
-- Spending an invite's grants: the new user gets every library the invite
-- names, granted by the admin who made it. Run in the transaction that
-- claimed the invite and created the user, so an account never exists
-- without the libraries it was invited to, nor the libraries without it.
INSERT INTO library_access (user_id, library_id, can_manage, granted_by_user_id)
SELECT sqlc.arg(user_id), invite_libraries.library_id, invite_libraries.can_manage,
       invites.created_by_user_id
FROM invite_libraries
JOIN invites ON invites.id = invite_libraries.invite_id
WHERE invite_libraries.invite_id = sqlc.arg(invite_id)
ON CONFLICT (user_id, library_id) DO NOTHING;

-- name: RevokeInvite :exec
-- Cancel a pending invite. Deletes rather than marking, because an unspent
-- invite that was withdrawn is not history worth keeping — the row that matters
-- is the one somebody used.
--
-- Addressed by id rather than by token_hash. The admin screen is
-- never given token_hash, so a revoke keyed on the hash is a revoke the UI
-- cannot call.
--
-- `used_at IS NULL` guards the race where an invite is claimed between the list
-- being rendered and Revoke being clicked: the claim wins, the delete matches
-- nothing, and the account that was legitimately created survives.
DELETE FROM invites WHERE id = sqlc.arg(invite_id) AND used_at IS NULL;

-- name: DeleteExpiredInvites :exec
-- Sweep unspent expired invites. Deliberately does NOT touch spent ones: those
-- are the record of who admitted whom, and created_by is ON DELETE SET NULL
-- precisely so that record survives the admin leaving.
DELETE FROM invites WHERE used_at IS NULL AND expires_at <= now();

-- ---------- bootstrap ----------

-- name: LockBootstrap :exec
-- Serialises the first-user path across every replica, held until the
-- surrounding transaction ends.
--
-- Without it, two registrations arriving inside the setup window can both read
-- CountUsers() = 0 and both create an admin. `count(*)` locks nothing, and the
-- users table's UNIQUE constraint is on username — two DIFFERENT usernames both
-- becoming admin violates nothing and produces exactly the outcome the setup
-- window exists to prevent.
--
-- An advisory lock rather than a table lock because there is no row to lock:
-- the condition being guarded is the ABSENCE of rows. The key is arbitrary but
-- must never be reused for anything else in this database — see
-- auth.bootstrapLockKey, which is its only caller.
SELECT pg_advisory_xact_lock(sqlc.arg(key)::bigint);

-- name: CreateAPIToken :one
INSERT INTO api_tokens (user_id, name, token_hash, scope, expires_at)
VALUES (sqlc.arg(user_id), sqlc.arg(name), sqlc.arg(token_hash),
        sqlc.arg(scope), sqlc.narg(expires_at))
RETURNING *;

-- name: GetAPITokenUser :one
-- Resolve a bearer credential to its owner AND its scope.
--
-- The scope travels with the user deliberately: the middleware has to know
-- what this credential may do, and a second lookup to find out would be a
-- second chance to forget. Revocation and expiry are in the WHERE rather than
-- checked by the caller, for the same reason.
SELECT sqlc.embed(users), api_tokens.id AS token_id, api_tokens.scope,
       api_tokens.last_used_at
FROM api_tokens
JOIN users ON users.id = api_tokens.user_id
WHERE api_tokens.token_hash = sqlc.arg(token_hash)
  AND api_tokens.revoked_at IS NULL
  AND (api_tokens.expires_at IS NULL OR api_tokens.expires_at > now());

-- name: TouchAPIToken :exec
-- LAZY. Stamping every request would put a write on the hottest read path in
-- the app for a field nobody reads more precisely than "recently". A minute is
-- fine for "is this still in use?", which is the question it answers.
UPDATE api_tokens
SET last_used_at = now()
WHERE id = sqlc.arg(id)
  AND (last_used_at IS NULL OR last_used_at < now() - interval '1 minute');

-- name: ListAPITokensForUser :many
-- Never the hash, and never anything from which a token could be rebuilt. This
-- is the revocation list: what it must carry is enough for a person to tell one
-- credential from another and decide which to kill.
SELECT id, name, scope, created_at, last_used_at, expires_at, revoked_at
FROM api_tokens
WHERE user_id = sqlc.arg(user_id)
ORDER BY created_at DESC;

-- name: RevokeAPIToken :execrows
-- Scoped to the OWNER, so the id alone is not authority to revoke. :execrows so
-- the handler can tell "revoked" from "not yours", rather than reporting
-- success for something that did not happen.
UPDATE api_tokens
SET revoked_at = now()
WHERE id = sqlc.arg(id) AND user_id = sqlc.arg(user_id) AND revoked_at IS NULL;

-- ---------- failed sign-ins ----------

-- name: SignInBlockedUntil :one
-- When the address's block ends, if it is blocked now. No row means it is not:
-- an expired block is invisible here, as an expired session is.
SELECT blocked_until::timestamptz AS blocked_until
FROM sign_in_failures
WHERE address = sqlc.arg(address) AND blocked_until > now();

-- name: RecordSignInFailure :one
-- One more failed sign-in from an address. A window that has run out (and no
-- block still standing) starts again at this failure. account names the
-- username tried only when it belongs to an account; the caller passes ''
-- otherwise, and it is counted instead.
INSERT INTO sign_in_failures AS f
    (address, failures, window_started_at, last_failed_at, usernames, unknown_names)
VALUES (sqlc.arg(address), 1, now(), now(),
        CASE WHEN sqlc.arg(account)::text = '' THEN '{}'::text[] ELSE ARRAY[sqlc.arg(account)::text] END,
        CASE WHEN sqlc.arg(account)::text = '' THEN 1 ELSE 0 END)
ON CONFLICT (address) DO UPDATE SET
    failures = CASE
        WHEN f.window_started_at <= now() - make_interval(secs => sqlc.arg(window_seconds)::double precision)
         AND (f.blocked_until IS NULL OR f.blocked_until <= now())
        THEN 1 ELSE f.failures + 1 END,
    window_started_at = CASE
        WHEN f.window_started_at <= now() - make_interval(secs => sqlc.arg(window_seconds)::double precision)
         AND (f.blocked_until IS NULL OR f.blocked_until <= now())
        THEN now() ELSE f.window_started_at END,
    usernames = CASE
        WHEN sqlc.arg(account)::text = '' OR sqlc.arg(account)::text = ANY (f.usernames)
          OR cardinality(f.usernames) >= 20
        THEN f.usernames ELSE f.usernames || sqlc.arg(account)::text END,
    unknown_names = f.unknown_names + CASE WHEN sqlc.arg(account)::text = '' THEN 1 ELSE 0 END,
    last_failed_at = now()
RETURNING failures, (blocked_until IS NOT NULL AND blocked_until > now())::boolean AS blocked;

-- name: BlockSignIns :exec
-- The address reached the limit: no new sign-in from it until blocked_until.
UPDATE sign_in_failures
SET blocked_at = now(),
    blocked_until = now() + make_interval(secs => sqlc.arg(block_seconds)::double precision)
WHERE address = sqlc.arg(address);

-- name: ForgetSignInFailures :exec
-- A sign-in from the address worked, so its count starts again. A standing
-- block is left alone; a blocked address never reaches a password check.
DELETE FROM sign_in_failures
WHERE address = sqlc.arg(address) AND (blocked_until IS NULL OR blocked_until <= now());

-- name: ListSignInBlocks :many
-- The admin's list: every address blocked now, or within the last week.
SELECT address, failures, window_started_at, last_failed_at, usernames,
       unknown_names, blocked_at::timestamptz AS blocked_at,
       blocked_until::timestamptz AS blocked_until,
       (blocked_until > now())::boolean AS active
FROM sign_in_failures
WHERE blocked_until > now() - interval '7 days'
ORDER BY (blocked_until > now()) DESC, last_failed_at DESC;

-- name: UnblockSignIns :execrows
-- The admin's Unblock: the address may sign in again at once, from a count of
-- nothing.
DELETE FROM sign_in_failures WHERE address = sqlc.arg(address);

-- name: DeleteStaleSignInFailures :exec
-- The sweep: a row whose last failure and block are both a month gone.
DELETE FROM sign_in_failures
WHERE last_failed_at < now() - interval '30 days'
  AND (blocked_until IS NULL OR blocked_until < now() - interval '30 days');
