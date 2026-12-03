-- name: RaiseMetadataAlert :one
-- Raise-once, update-in-place. The partial unique index on
-- (entity_kind, entity_id, field_name, kind) WHERE resolved_at IS NULL is
-- what makes this safe to call from a nightly job: the first run raises,
-- every later run refreshes the same row instead of adding a 300th copy.
--
-- A RESOLVED alert does not block a new one, which is deliberate — if the
-- condition recurs after someone dealt with it, that is news again.
INSERT INTO metadata_alerts (library_id, entity_kind, entity_id, field_name,
                             kind, severity, detail)
VALUES (sqlc.arg(library_id), sqlc.arg(entity_kind), sqlc.arg(entity_id),
        sqlc.arg(field_name), sqlc.arg(kind), sqlc.arg(severity), sqlc.arg(detail))
ON CONFLICT (entity_kind, entity_id, field_name, kind) WHERE resolved_at IS NULL
DO UPDATE SET
    severity = EXCLUDED.severity,
    detail = EXCLUDED.detail,
    raised_at = now()
RETURNING *;

-- name: ListOpenAlertsForManager :many
-- Alerts reach the people who can act on them: managers of the library the
-- entity belongs to, and nobody else. A user who can merely READ a library
-- is never shown its alerts.
-- The BOOK's title travels with the alert, and it is not a nicety: an alert
-- says "the narrator disagrees" or "move this folder" about an entity_id, and
-- a reader given a uuid cannot act on either. Every alert in the queue was
-- unattributable before this join.
--
-- LEFT JOIN, three times over, because entity_kind is one of four things and
-- only 'edition' reaches a work. A person or series alert keeps a NULL title
-- and the UI falls back to naming the kind, which is the honest thing to show
-- rather than an empty row. edition_works.ordinal = 0 is the primary work — it
-- has a unique index for exactly this lookup, so an omnibus resolves to one
-- title instead of multiplying the alert by its contents.
SELECT sqlc.embed(metadata_alerts),
       works.title AS book_title,
       -- Audiobook or ebook, for a card that offers to act on the copy: its
       -- sentence says which copy it means.
       editions.format AS book_format
FROM metadata_alerts
JOIN library_access ON library_access.library_id = metadata_alerts.library_id
                   AND library_access.user_id = sqlc.arg(user_id)
                   AND library_access.can_manage
LEFT JOIN editions ON editions.id = metadata_alerts.entity_id
                  AND metadata_alerts.entity_kind = 'edition'
LEFT JOIN edition_works ON edition_works.edition_id = editions.id
                       AND edition_works.ordinal = 0
LEFT JOIN works ON works.id = edition_works.work_id
WHERE metadata_alerts.resolved_at IS NULL
ORDER BY
    CASE metadata_alerts.severity
        WHEN 'critical' THEN 0
        WHEN 'warning' THEN 1
        ELSE 2
    END,
    metadata_alerts.raised_at DESC
LIMIT sqlc.arg(page_limit) OFFSET sqlc.arg(page_offset);

-- name: CountOpenAlertsForManager :one
SELECT count(*)::bigint AS total
FROM metadata_alerts
JOIN library_access ON library_access.library_id = metadata_alerts.library_id
                   AND library_access.user_id = sqlc.arg(user_id)
                   AND library_access.can_manage
WHERE metadata_alerts.resolved_at IS NULL;

-- name: ListResolvedAlertsForManager :many
-- What became of the alerts that left the queue: resolved by a person, or
-- withdrawn by the scanner once what it reported stopped being true.
--
-- The same audience as the open queue — managers of the alert's library and
-- nobody else — because the history of decisions about a library is as much
-- that library's business as the decisions were.
--
-- The resolver's NAME rather than an id, for the reason the book title travels:
-- a reader handed a uuid cannot answer "who dismissed this?". LEFT JOIN, because
-- a withdrawal was made by no person at all and has no resolver to join.
--
-- Newest resolution first, id as the tiebreak so paging stays stable when one
-- scan withdraws a run of alerts in the same instant.
SELECT sqlc.embed(metadata_alerts),
       works.title AS book_title,
       users.display_name AS resolved_by_name
FROM metadata_alerts
JOIN library_access ON library_access.library_id = metadata_alerts.library_id
                   AND library_access.user_id = sqlc.arg(user_id)
                   AND library_access.can_manage
LEFT JOIN editions ON editions.id = metadata_alerts.entity_id
                  AND metadata_alerts.entity_kind = 'edition'
LEFT JOIN edition_works ON edition_works.edition_id = editions.id
                       AND edition_works.ordinal = 0
LEFT JOIN works ON works.id = edition_works.work_id
LEFT JOIN users ON users.id = metadata_alerts.resolved_by_user_id
WHERE metadata_alerts.resolved_at IS NOT NULL
ORDER BY metadata_alerts.resolved_at DESC, metadata_alerts.id
LIMIT sqlc.arg(page_limit) OFFSET sqlc.arg(page_offset);

-- name: ResolveMetadataAlert :one
-- Records WHAT the manager did, not merely that they looked. A dismissal
-- has to stick, or the same disagreement is back next week.
UPDATE metadata_alerts
SET resolved_at = now(),
    resolved_by_user_id = sqlc.arg(resolved_by_user_id),
    resolution = sqlc.arg(resolution)
WHERE id = sqlc.arg(alert_id)
  AND resolved_at IS NULL
RETURNING *;

-- name: WithdrawScanAlert :execrows
-- The engine taking back a claim it raised, because the condition is gone.
--
-- Keyed the same way metadata_alerts_open_unique is, so it names one claim
-- about one entity rather than "the alerts on this book" — which is the whole
-- reason each scan_warning now carries its own field_name. Withdrawing by
-- (entity, kind) alone would have closed a language mismatch because a file
-- arrival had been resolved.
--
-- `resolved_at IS NULL` makes it idempotent: a scan that runs twice withdraws
-- once and reports 0 rows the second time, and a claim a PERSON already
-- accepted or dismissed keeps their resolution rather than being relabelled as
-- something the engine did.
UPDATE metadata_alerts
SET resolved_at = now(), resolution = 'withdrawn'
WHERE entity_kind = sqlc.arg(entity_kind)
  AND entity_id = sqlc.arg(entity_id)
  AND field_name = sqlc.arg(field_name)
  AND kind = sqlc.arg(kind)
  AND resolved_at IS NULL;

-- name: SettleAlertByEdit :execrows
-- A person answered what a card asked by editing the book itself, so the card
-- closes as `edited` under their name, the same record Dismiss leaves.
UPDATE metadata_alerts
SET resolved_at = now(),
    resolved_by_user_id = sqlc.arg(resolved_by_user_id),
    resolution = 'edited'
WHERE entity_kind = sqlc.arg(entity_kind)
  AND entity_id = sqlc.arg(entity_id)
  AND field_name = sqlc.arg(field_name)
  AND kind = sqlc.arg(kind)
  AND resolved_at IS NULL;

-- name: GetMetadataAlert :one
-- One alert by id, for the authorisation check before resolving it.
--
-- ResolveMetadataAlert deliberately carries NO library_access join: it is an
-- UPDATE, and this codebase scopes mutations with UserCanManageLibrary in the
-- handler rather than by joining the ACL into every write. That check needs the
-- alert's library_id, and without this query there was no way to learn it — so
-- resolve was reachable by id alone by any signed-in user.
SELECT * FROM metadata_alerts WHERE id = sqlc.arg(alert_id);

-- name: ListAlertsForEntity :many
SELECT * FROM metadata_alerts
WHERE entity_kind = sqlc.arg(entity_kind)
  AND entity_id = sqlc.arg(entity_id)
ORDER BY raised_at DESC;

-- name: WithdrawAuthorAlertsForFoldersLeft :execrows
-- Takes back every "a file here is by a different author" claim whose folder no
-- longer holds any of the book's files.
--
-- Those claims are keyed to the folder that made them (author_provenance plus
-- a colon and the folder, relative to its root), so only a scan of THAT folder
-- could withdraw one. Once filing or an import moves the book, the folder is
-- never scanned for it again, and the card stays open describing files that
-- are elsewhere: an ebook could hold a card per folder it had passed
-- through.
--
-- The book's files are asked where they are now, against every root of the
-- alert's library: current_path, and every other path the same bytes are
-- recorded at (media_file_paths) — one payload in two folders is one edition,
-- and the second folder's claim is still about something there. A
-- folder that still holds one keeps its claim: that is the folder's own scan to
-- settle. A path the disk no longer has is forgotten by forgetGonePaths before
-- this runs.
UPDATE metadata_alerts
SET resolved_at = now(), resolution = 'withdrawn'
WHERE metadata_alerts.library_id = sqlc.arg(library_id)
  AND metadata_alerts.kind = 'author_provenance_mismatch'
  AND metadata_alerts.entity_kind = 'edition'
  AND metadata_alerts.resolved_at IS NULL
  AND metadata_alerts.field_name LIKE 'author_provenance:%'
  AND NOT EXISTS (
      SELECT 1
      FROM book_groupings
      JOIN grouping_members ON grouping_members.grouping_id = book_groupings.id
      JOIN media_files ON media_files.id = grouping_members.media_file_id
      JOIN root_folders ON root_folders.library_id = metadata_alerts.library_id
      LEFT JOIN media_file_paths ON media_file_paths.media_file_id = media_files.id
      WHERE book_groupings.edition_id = metadata_alerts.entity_id
        AND root_folders.path || '/' || substr(metadata_alerts.field_name, length('author_provenance:') + 1)
            IN (regexp_replace(media_files.current_path, '/[^/]+$', ''),
                regexp_replace(media_file_paths.path, '/[^/]+$', '')));

-- name: WithdrawFolderCardsNoLongerShared :execrows
-- Takes back every "a folder holds a copy of this book" claim whose book no
-- longer has a file recorded in two folders.
--
-- The claim is raised by a scan of the folder holding the copy, and taken back
-- only by a scan of the book's own folder finding nothing elsewhere. Neither
-- comes once the copy is deleted: the copy's folder is gone, and an incremental
-- scan passes over the book's unchanged one. And the folder that raises it
-- reads the paths before forgetGonePaths has run, so a card can be raised in
-- the very scan that then forgets the folder it names.
--
-- So after the walk and the gone-path sweep, the claim is asked again of what
-- is recorded: one payload at paths in two different folders is the copy the
-- card is about. None, and there is nothing left to say. A copy beside it in
-- the SAME folder is not this claim (the tidy pass's, by name).
UPDATE metadata_alerts
SET resolved_at = now(), resolution = 'withdrawn'
WHERE metadata_alerts.library_id = sqlc.arg(library_id)
  AND metadata_alerts.kind = 'scan_warning'
  AND metadata_alerts.field_name = 'folders'
  AND metadata_alerts.entity_kind = 'edition'
  AND metadata_alerts.resolved_at IS NULL
  AND NOT EXISTS (
      SELECT 1
      FROM book_groupings
      JOIN grouping_members ON grouping_members.grouping_id = book_groupings.id
      JOIN media_file_paths ON media_file_paths.media_file_id = grouping_members.media_file_id
      WHERE book_groupings.edition_id = metadata_alerts.entity_id
      GROUP BY grouping_members.media_file_id
      HAVING count(DISTINCT regexp_replace(media_file_paths.path, '/[^/]+$', '')) > 1);

-- name: WithdrawSplitCardsNotRaised :execrows
-- Takes back every "files in this folder already belong to two different
-- books" card of one root whose folder this scan walked without finding it
-- split, or did not find at all.
--
-- A run walks its whole root, so a folder it did not raise the card for is a
-- folder that is one book now, or is gone: The Monster Men's folder held The Outlaw of Torn's
-- ebook once and no longer does, and `The Outlaw of Torn (1 of 3)` no longer exists,
-- and both cards stayed open, because nothing but a disc join ever withdrew
-- one. `keep` is the folders that split this run, and the folders whose
-- ingest failed, whose answer this run does not know.
UPDATE metadata_alerts
SET resolved_at = now(), resolution = 'withdrawn'
WHERE metadata_alerts.library_id = sqlc.arg(library_id)
  AND metadata_alerts.kind = 'split_directory'
  AND metadata_alerts.resolved_at IS NULL
  AND metadata_alerts.detail->>'root_folder_id' = sqlc.arg(root_folder_id)::text
  AND NOT (COALESCE(metadata_alerts.detail->>'dir', '') = ANY(sqlc.arg(keep)::text[]));

-- name: WithdrawSettledMergeCards :execrows
-- Takes back every "automatic merge deferred to review" card of one library
-- whose book is no longer in an open pair.
--
-- The card is raised when a proven merge cannot be applied because the copy
-- that would go carries somebody's reading, and the pair is left open for a
-- person. Once the pair is settled, by a person or by a later scan, the card
-- has nothing left to wait for.
UPDATE metadata_alerts
SET resolved_at = now(), resolution = 'withdrawn'
WHERE metadata_alerts.library_id = sqlc.arg(library_id)
  AND metadata_alerts.kind = 'scan_warning'
  AND metadata_alerts.field_name = 'reconciliation'
  AND metadata_alerts.entity_kind = 'edition'
  AND metadata_alerts.resolved_at IS NULL
  AND NOT EXISTS (
      SELECT 1
      FROM book_groupings
      JOIN grouping_reconciliations
        ON grouping_reconciliations.resolved_at IS NULL
       AND book_groupings.id IN (grouping_reconciliations.left_id, grouping_reconciliations.right_id)
      WHERE book_groupings.edition_id = metadata_alerts.entity_id);
