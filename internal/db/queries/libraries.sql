-- name: ListVisibleLibraries :many
-- The only way the app should ever enumerate libraries. The JOIN against
-- library_access is the ACL: a library with no row for this user does not
-- appear, and can_manage rides along so the caller does not need a second
-- query to decide whether to render management affordances.
--
-- is_default is DefaultLibraryForFormat's answer asked per row, so the page can
-- say which library new books of each format land in.
SELECT sqlc.embed(libraries), library_access.can_manage,
       (libraries.id = (SELECT d.id FROM libraries d
                        WHERE d.format = libraries.format
                        ORDER BY d.created_at, d.id LIMIT 1))::boolean AS is_default
FROM libraries
JOIN library_access ON library_access.library_id = libraries.id
WHERE library_access.user_id = sqlc.arg(user_id)
ORDER BY libraries.name;

-- name: GetVisibleLibrary :one
-- Detail fetch, ACL-scoped the same way. Returns no row rather than a
-- forbidden error when the user cannot see it — the handler turns that into
-- a 404, so an unauthorised probe cannot distinguish "does not exist" from
-- "exists but is not yours".
SELECT sqlc.embed(libraries), library_access.can_manage
FROM libraries
JOIN library_access ON library_access.library_id = libraries.id
WHERE libraries.id = sqlc.arg(library_id)
  AND library_access.user_id = sqlc.arg(user_id);

-- name: UserCanManageLibrary :one
-- The single authorisation check every mutating library-scoped handler
-- calls. Returns false both when the user cannot manage the library and
-- when they cannot see it at all, which are the same answer to this
-- question.
SELECT EXISTS (
    SELECT 1 FROM library_access
    WHERE user_id = sqlc.arg(user_id)
      AND library_id = sqlc.arg(library_id)
      AND can_manage
) AS can_manage;

-- name: CreateLibrary :one
-- Admin-only: creating a library is a global act, not a library-scoped one.
INSERT INTO libraries (name, format)
VALUES (sqlc.arg(name), sqlc.arg(format))
RETURNING *;

-- name: UpdateLibrary :one
UPDATE libraries
SET name = sqlc.arg(name), updated_at = now()
WHERE id = sqlc.arg(library_id)
RETURNING *;

-- name: DefaultLibraryForFormat :one
-- Where a book of this format lands when nothing says otherwise: the FIRST
-- library created for the format. Derived rather than
-- stored, so there is no flag to keep in step and no state where a format has
-- two defaults or none while a library of it exists. id breaks a created_at
-- tie so the answer never flips between two reads.
SELECT * FROM libraries
WHERE format = sqlc.arg(format)
ORDER BY created_at, id
LIMIT 1;

-- name: DeleteLibrary :exec
DELETE FROM libraries WHERE id = sqlc.arg(library_id);

-- name: GrantLibraryAccess :one
-- Idempotent: re-granting flips can_manage rather than failing, which is
-- what the admin UI's toggle needs.
INSERT INTO library_access (user_id, library_id, can_manage, granted_by_user_id)
VALUES (sqlc.arg(user_id), sqlc.arg(library_id), sqlc.arg(can_manage), sqlc.narg(granted_by_user_id))
ON CONFLICT (user_id, library_id) DO UPDATE SET
    can_manage = EXCLUDED.can_manage,
    granted_at = now(),
    granted_by_user_id = EXCLUDED.granted_by_user_id
RETURNING *;

-- name: RevokeLibraryAccess :exec
DELETE FROM library_access
WHERE user_id = sqlc.arg(user_id) AND library_id = sqlc.arg(library_id);

-- name: ListLibraryAccess :many
-- Who can see this library, for the management screen.
SELECT sqlc.embed(users), library_access.can_manage, library_access.granted_at
FROM library_access
JOIN users ON users.id = library_access.user_id
WHERE library_access.library_id = sqlc.arg(library_id)
ORDER BY users.display_name;

-- name: ListLibrariesForUser :many
-- Every library, with what this one person may do in it: the admin's view of
-- a person under Settings → People. A library they hold no row for comes back
-- with granted false, so the admin can grant it from the same list.
SELECT sqlc.embed(libraries),
       (library_access.user_id IS NOT NULL)::boolean AS granted,
       COALESCE(library_access.can_manage, false)::boolean AS can_manage
FROM libraries
LEFT JOIN library_access ON library_access.library_id = libraries.id
                        AND library_access.user_id = sqlc.arg(user_id)
ORDER BY libraries.name, libraries.id;

-- ---------- root folders ----------
-- A root folder is a library folder, walked and catalogued in place.

-- name: CreateRootFolder :one
-- Every root belongs to a library. The CHECK root_folders_library_required
-- enforces that, so a NULL is rejected by the database rather than by the
-- caller remembering.
INSERT INTO root_folders (library_id, path)
VALUES (sqlc.narg(library_id), sqlc.arg(path))
RETURNING *;

-- name: GetRootFolder :one
SELECT * FROM root_folders WHERE id = sqlc.arg(root_folder_id);

-- name: ListAllRootFolders :many
-- The Settings table: every root folder, with its library's name and format.
SELECT root_folders.*, libraries.name AS library_name, libraries.format AS library_format
FROM root_folders
LEFT JOIN libraries ON libraries.id = root_folders.library_id
ORDER BY root_folders.path;

-- name: ListScannableRoots :many
-- THE query the scanner walks: every root folder that is switched on.
SELECT * FROM root_folders
WHERE enabled
ORDER BY path;

-- name: SetRootFolderEnabled :one
-- Pause a root without deleting it. Deleting loses the record of where files
-- came from, which the provenance UI needs long after a source stops being
-- scanned.
UPDATE root_folders SET enabled = sqlc.arg(enabled)
WHERE id = sqlc.arg(root_folder_id)
RETURNING *;

-- name: DeleteRootFolder :exec
DELETE FROM root_folders WHERE id = sqlc.arg(root_folder_id);
