-- Provider configuration and the response cache.
--
-- Separate from metadata.sql, which owns the provenance write path. This file
-- owns the other half of the same subject: who we are allowed to ask, how hard
-- we may ask them, and what we already know so we need not ask again.

-- ---------- configuration ----------

-- name: ListProviders :many
-- Drives the Settings UI. Deliberately does NOT return api_key: the operator
-- needs to know whether a key is present, not to have it echoed back into a
-- page, a log, or a screenshot. GetProvider below is the one place the secret
-- leaves the database, and only the client calls it.
SELECT code, label, enabled, base_url, requires_api_key,
       (api_key <> '') AS has_api_key,
       rate_limit_per_min, timeout_ms, ttl_days, negative_ttl_hours,
       daily_reserve, daily_remaining, daily_resets_at, held_until,
       created_at, updated_at
FROM providers
ORDER BY label;

-- name: GetProvider :one
-- The full row, api_key included. For the provider client, not the UI.
SELECT * FROM providers WHERE code = sqlc.arg(code);

-- name: UpdateProviderConfig :one
-- Everything on the Settings form except the key, which has its own setter so
-- that saving an unrelated tunable can never blank a credential.
UPDATE providers SET
    enabled            = sqlc.arg(enabled),
    base_url           = sqlc.arg(base_url),
    rate_limit_per_min = sqlc.arg(rate_limit_per_min),
    timeout_ms         = sqlc.arg(timeout_ms),
    ttl_days           = sqlc.arg(ttl_days),
    negative_ttl_hours = sqlc.arg(negative_ttl_hours),
    -- NULL keeps it: a form that predates the reserve must not zero it.
    daily_reserve      = COALESCE(sqlc.narg(daily_reserve), daily_reserve),
    updated_at         = now()
WHERE code = sqlc.arg(code)
RETURNING *;

-- name: SetProviderApiKey :exec
-- Its own statement precisely so an empty string is an explicit act — clearing
-- a key is how an operator disables a keyed provider without forgetting its
-- other settings.
UPDATE providers SET api_key = sqlc.arg(api_key), updated_at = now()
WHERE code = sqlc.arg(code);

-- ---------- the daily budget ----------
--
-- None of these touch updated_at: that says when somebody changed the
-- settings, and these are the provider's own state.

-- name: CountProviderCall :exec
-- One call that reached the provider, on today's UTC date — the day a daily
-- quota is counted by. refused counts the 429s among them.
INSERT INTO provider_calls (provider_code, day, endpoint, calls, refused)
VALUES (sqlc.arg(provider_code), (now() AT TIME ZONE 'UTC')::date, sqlc.arg(endpoint), 1,
        CASE WHEN sqlc.arg(refused)::boolean THEN 1 ELSE 0 END)
ON CONFLICT (provider_code, day, endpoint) DO UPDATE SET
    calls   = provider_calls.calls + 1,
    refused = provider_calls.refused + EXCLUDED.refused;

-- name: SetProviderDailyRemaining :exec
-- What the provider said is left of its daily quota, and when it resets.
UPDATE providers SET
    daily_remaining = sqlc.arg(remaining),
    daily_resets_at = sqlc.arg(resets_at)
WHERE code = sqlc.arg(code);

-- name: HoldProvider :exec
-- Leave the provider alone until then, across a restart. Never brought earlier
-- by a later, shorter hold; GREATEST skips the NULL of a provider never held.
UPDATE providers SET held_until = GREATEST(held_until, sqlc.arg(until)::timestamptz)
WHERE code = sqlc.arg(code);

-- name: ListProviderCallsToday :many
-- Today's calls, by provider and endpoint, most first: what spent the day.
SELECT provider_code, endpoint, calls, refused
FROM provider_calls
WHERE day = (now() AT TIME ZONE 'UTC')::date
ORDER BY provider_code, calls DESC, endpoint;

-- ---------- response cache ----------

-- name: GetProviderCache :one
-- Expired rows are invisible here rather than returned-and-checked, so a caller
-- cannot forget the check. Note the three-way outcome the caller must handle:
--   no row      -> we have never asked, or the answer aged out. Go and ask.
--   NULL payload-> we asked and there was nothing there. Do NOT ask again yet.
--   payload     -> a cached hit.
SELECT * FROM provider_cache
WHERE provider_code = sqlc.arg(provider_code)
  AND endpoint = sqlc.arg(endpoint)
  AND cache_key = sqlc.arg(cache_key)
  AND expires_at > now();

-- name: UpsertProviderCache :one
-- The expiry is computed HERE, from the provider's own row, rather than passed
-- in. Two reasons: it is one round trip instead of two, and a caller cannot
-- apply the positive TTL to a miss. Which TTL applies is a property of the
-- answer, not a decision the call site should be making.
INSERT INTO provider_cache (provider_code, endpoint, cache_key, payload, expires_at)
SELECT p.code, sqlc.arg(endpoint), sqlc.arg(cache_key), sqlc.narg(payload)::jsonb,
       now() + CASE WHEN sqlc.narg(payload)::jsonb IS NULL
                    THEN p.negative_ttl_hours * interval '1 hour'
                    ELSE p.ttl_days * interval '1 day'
               END
FROM providers p
WHERE p.code = sqlc.arg(provider_code)
ON CONFLICT (provider_code, endpoint, cache_key) DO UPDATE SET
    payload    = EXCLUDED.payload,
    fetched_at = now(),
    expires_at = EXCLUDED.expires_at
RETURNING *;

-- name: DeleteExpiredProviderCache :exec
-- The sweep. Nothing depends on it for correctness — GetProviderCache already
-- hides expired rows — so it exists only to stop the table growing without
-- bound, and can run on any cadence at all.
DELETE FROM provider_cache WHERE expires_at <= now();
