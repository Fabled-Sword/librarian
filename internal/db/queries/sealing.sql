-- The pass at start that seals credentials stored before sealing existed
-- (internal/secret). Each list reads the rows still holding a value in the
-- clear; each write replaces a value only while it is still the one read, so
-- a change made meanwhile is never overwritten. None of them touches
-- updated_at, updated_by or checked_at: sealing a value is not somebody
-- changing it.

-- name: ListUnsealedHardcoverTokens :many
SELECT user_id, access_token, refresh_token
FROM hardcover_accounts
WHERE access_token NOT LIKE 'v1.%'
   OR (refresh_token <> '' AND refresh_token NOT LIKE 'v1.%');

-- name: SealHardcoverTokens :execrows
UPDATE hardcover_accounts
SET access_token = @access_token, refresh_token = @refresh_token
WHERE user_id = @user_id
  AND access_token = @was_access_token
  AND refresh_token = @was_refresh_token;

-- name: ListUnsealedProviderKeys :many
SELECT code, api_key
FROM providers
WHERE api_key <> '' AND api_key NOT LIKE 'v1.%';

-- name: SealProviderKey :execrows
UPDATE providers
SET api_key = @api_key
WHERE code = @code AND api_key = @was_api_key;

-- name: ListUnsealedSettings :many
SELECT key, value
FROM settings
WHERE key = ANY(@keys::text[]) AND value <> '' AND value NOT LIKE 'v1.%';

-- name: SealSetting :execrows
UPDATE settings
SET value = @value
WHERE key = @key AND value = @was_value;
