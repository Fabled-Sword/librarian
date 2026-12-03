-- Operator-tunable settings. The table holds OVERRIDES only: every default
-- lives in internal/settings, and an absent row means "use it". So a new
-- setting needs no migration, and a changed default reaches every install.
--
-- Nothing here knows what a setting means. The registry in internal/settings
-- owns the key list, the types, the defaults and the validation; these queries
-- move opaque strings. That split is deliberate: a query that validated would
-- be a second place to update every time a setting is added.

-- name: GetSetting :one
-- Returns no row when the setting has never been overridden, which is the
-- common case and NOT a failure. Callers translate pgx.ErrNoRows into the
-- registry's default.
SELECT value FROM settings WHERE key = sqlc.arg(key);

-- name: ListSettings :many
-- Every override, for the admin screen. Joined to users so the screen can say
-- who changed it — LEFT, because the setting is kept when the admin who set
-- it is deleted.
SELECT settings.key, settings.value, settings.updated_at,
       settings.updated_by_user_id,
       users.display_name AS updated_by_name
FROM settings
LEFT JOIN users ON users.id = settings.updated_by_user_id
ORDER BY settings.key;

-- name: SetSetting :one
-- Upsert, because the caller does not know or care whether an override already
-- exists — "set this to X" is one intent, and making it two round-trips would
-- introduce a race for no benefit.
INSERT INTO settings (key, value, updated_by_user_id)
VALUES (sqlc.arg(key), sqlc.arg(value), sqlc.narg(updated_by_user_id))
ON CONFLICT (key) DO UPDATE
SET value = excluded.value,
    updated_at = now(),
    updated_by_user_id = excluded.updated_by_user_id
RETURNING *;

-- name: DeleteSetting :exec
-- Revert to the built-in default. Deleting the row IS the revert — there is no
-- "reset" value to write, because the default is not stored here.
DELETE FROM settings WHERE key = sqlc.arg(key);
