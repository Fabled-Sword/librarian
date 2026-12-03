-- name: SigningKey :one
-- The key called name, made from the candidate the first time it is asked for.
--
-- One statement, so two requests asking at once cannot each keep a different
-- key: the second's insert meets the first's row and is answered with it. The
-- no-op update is what makes RETURNING give back the row that was already
-- there.
INSERT INTO signing_keys (name, secret) VALUES (sqlc.arg(name), sqlc.arg(candidate))
ON CONFLICT (name) DO UPDATE SET name = EXCLUDED.name
RETURNING secret;
