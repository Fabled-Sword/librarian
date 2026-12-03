-- name: UpsertAsset :one
-- Store one image, or find the one already stored.
--
-- IDEMPOTENT ON THE HASH, and that is the whole design. The same jacket is
-- embedded in every file of a 416-file audiobook, sits beside it as cover.jpg,
-- and arrives again on every rescan. A caller offers bytes without checking
-- first and gets back the row either way.
--
-- DO UPDATE rather than DO NOTHING on the conflict: DO NOTHING returns no row,
-- which would make the ordinary case — we already have this cover — look
-- identical to a failure and force a second SELECT. Assigning content_hash to
-- itself is the cheapest way to make RETURNING fire.
INSERT INTO assets (content_hash, media_type, byte_size, width, height)
VALUES (sqlc.arg(content_hash), sqlc.arg(media_type), sqlc.arg(byte_size),
        sqlc.narg(width), sqlc.narg(height))
ON CONFLICT (content_hash) DO UPDATE SET content_hash = assets.content_hash
RETURNING *;

-- name: GetAssetForUser :one
-- The read behind GET /api/assets/{id}, ACL-scoped the same way the catalogue
-- is.
--
-- An asset is reachable when the caller can see something that points at it.
-- Without this a bare uuid would be a way to read every cover in the house,
-- and the ids are guessable in exactly the sense that matters: they come back
-- in a payload the caller is allowed to have, and then get tried elsewhere.
--
-- People are deliberately NOT library-scoped. A person is global — one row is
-- an author here and a narrator there — so an author portrait is visible to
-- anyone signed in, which is what the schema already says about people. A
-- catalogue cover is global for the same reason.
SELECT assets.* FROM assets
WHERE assets.id = sqlc.arg(asset_id)
  AND (
      EXISTS (
          SELECT 1 FROM editions
          JOIN library_access ON library_access.library_id = editions.library_id
                             AND library_access.user_id = sqlc.arg(user_id)
          WHERE editions.cover_asset_id = sqlc.arg(asset_id)
      )
      OR EXISTS (
          SELECT 1 FROM people WHERE people.image_asset_id = sqlc.arg(asset_id)
      )
      -- A cover the operator has been OFFERED but not chosen. Without this
      -- clause the picker on the book page renders a row of broken images:
      -- every alternative is by definition not the current cover, so the
      -- clause above rejects exactly the ones the strip exists to show.
      OR EXISTS (
          SELECT 1 FROM field_candidates
          JOIN editions ON editions.id = field_candidates.entity_id
          JOIN library_access ON library_access.library_id = editions.library_id
                             AND library_access.user_id = sqlc.arg(user_id)
          WHERE field_candidates.entity_kind = 'edition'
            AND field_candidates.field_name = 'cover'
            AND field_candidates.value = sqlc.arg(asset_id)::text
      )
      -- A catalogue book's cover, as its provider gives it: by the book's
      -- facts or by its provider id. Global, as a portrait
      -- is: a published jacket says nothing about anybody's shelf, and every
      -- card for a book not on the shelf draws one.
      OR EXISTS (
          SELECT 1 FROM catalogue_facts WHERE catalogue_facts.cover_asset_id = sqlc.arg(asset_id)
      )
      OR EXISTS (
          SELECT 1 FROM provider_covers WHERE provider_covers.asset_id = sqlc.arg(asset_id)
      )
  );

-- name: SetEditionCoverIfUnlocked :execrows
-- Point an edition at its cover, unless a human has locked the field.
--
-- The lock check is in the STATEMENT rather than in a read-then-write, because
-- a scan and an operator editing metadata are genuinely concurrent and the gap
-- between two statements is exactly where a rescan overwrites the correction
-- someone just made. That is Audiobookshelf complaint #1, and the schema
-- exists to make it impossible rather than unlikely.
--
-- :execrows so the caller can tell "set it" from "the lock refused it" and say
-- so, instead of reporting success for something that did not happen.
UPDATE editions
SET cover_asset_id = sqlc.arg(asset_id), updated_at = now()
WHERE editions.id = sqlc.arg(edition_id)
  -- Locked (every correction is), or a more trusted source than the file: see
  -- field_write_allowed.
  AND field_write_allowed('edition', sqlc.arg(edition_id)::uuid, 'cover', 'filetag', '');

-- name: ListCoverCandidates :many
-- Every image the scan found beside this book, for the picker on its page.
--
-- Joined on `assets.id::text = value` rather than `value::uuid = assets.id`,
-- and the direction is the point: a cast on the CANDIDATE side raises
-- 22P02 on the first row whose value is not a uuid, taking the whole query
-- down with it. field_candidates.value is a text column shared with every
-- other field in the schema — a description, a publisher, a date — so a
-- non-uuid in it is a normal thing that happens to be in a different row.
--
-- ACL by plain access, not can_manage: seeing which jackets exist is reading
-- the library. CHOOSING one is the write below, and that is gated harder.
--
-- Current cover first, then by filename. Stable across scans, and it answers
-- "which of these am I looking at" before the reader has to compare thumbnails.
--
-- IS NOT DISTINCT FROM, with the cast, and both halves are load-bearing. A
-- plain `=` against a book that has no cover yet yields NULL rather than
-- false, which sorts FIRST under DESC and would put an arbitrary thumbnail
-- where the current one belongs. And without the explicit ::bool, sqlc gives
-- up on the expression's type and generates `interface{}` — a field the
-- handler cannot assign to a bool without a type assertion that can panic.
SELECT sqlc.embed(assets),
       field_candidates.source_kind,
       field_candidates.source_ref,
       (assets.id IS NOT DISTINCT FROM editions.cover_asset_id)::bool AS is_current
FROM field_candidates
JOIN editions ON editions.id = field_candidates.entity_id
JOIN library_access ON library_access.library_id = editions.library_id
                   AND library_access.user_id = sqlc.arg(user_id)
JOIN assets ON assets.id::text = field_candidates.value
WHERE field_candidates.entity_kind = 'edition'
  AND field_candidates.entity_id = sqlc.arg(edition_id)
  AND field_candidates.field_name = 'cover'
ORDER BY (assets.id IS NOT DISTINCT FROM editions.cover_asset_id) DESC,
         field_candidates.source_ref;

-- name: SetEditionCover :execrows
-- The operator choosing one of the offered covers.
--
-- Deliberately NOT SetEditionCoverIfUnlocked: this IS the human, and the lock
-- exists to keep scans out, not its owner. Changing your mind a second time
-- must work exactly as well as the first.
--
-- The second EXISTS is what makes this "pick one of these" rather than "point
-- any book at any image". Only an asset already filed as a candidate for THIS
-- edition can be chosen, so the endpoint cannot be used to graft one book's
-- jacket onto another, or to walk the asset store by trying ids.
--
-- can_manage, unlike the read: a cover is one row that every user of the
-- library then sees. That is an edit to shared data, and the ACL already has
-- the column that says who may make one.
--
-- `::uuid::text` on the candidate comparison, and the FIRST cast is the one
-- that matters. This parameter is also the value assigned to a uuid column in
-- the SET above, and a bare `::text` DECLARES its type to Postgres — so the
-- statement parsed with $1 as text and every call died on
--
--     column "cover_asset_id" is of type uuid but expression is of type text
--
-- sqlc cannot see this. It reads the SET clause, types the Go parameter
-- pgtype.UUID, and never asks a server: the query is well-formed, correctly
-- typed on our side, and impossible to execute. Declaring uuid and rendering
-- text is the same comparison with the parameter typed once, and it matches
-- how ListCoverCandidates joins these rows in the first place.
UPDATE editions
SET cover_asset_id = sqlc.arg(asset_id), updated_at = now()
WHERE editions.id = sqlc.arg(edition_id)
  AND EXISTS (
      SELECT 1 FROM library_access
      WHERE library_access.library_id = editions.library_id
        AND library_access.user_id = sqlc.arg(user_id)
        AND library_access.can_manage
  )
  AND EXISTS (
      SELECT 1 FROM field_candidates
      WHERE field_candidates.entity_kind = 'edition'
        AND field_candidates.entity_id = sqlc.arg(edition_id)
        AND field_candidates.field_name = 'cover'
        AND field_candidates.value = sqlc.arg(asset_id)::uuid::text
  );

-- name: ListEbooksDueCatalogueCover :many
-- The ebooks whose cover the catalogue should give: a book whose work
-- has taken its Hardcover record and whose own cover is not the record's yet.
--
-- The record's picture is the url its facts name, or, when they name none,
-- the one Hardcover gives for the work's Hardcover id — the same two places
-- the book page's picker looks (catalogueCoverAsset). Facts written from a
-- search hit often carry no url, and those books would otherwise keep a
-- file's foreign jacket while the English one sat in the picker.
--
-- EBOOKS, because an audiobook's square art is the right shape and a jacket is
-- not. ONE WORK, because an omnibus's cover is not any one novel's. And only
-- where Hardcover may write — field_write_allowed refuses a cover a person
-- chose, which is locked.
--
-- A picture that could not be had lately is left out until the hour is up,
-- as the book page's lazy fetch does, so a dead url is not asked for on every
-- pass.
WITH due AS (
    SELECT editions.id AS edition_id,
           edition_works.work_id,
           editions.cover_asset_id AS current_asset_id,
           COALESCE(catalogue_facts.cover_url, '') AS cover_url,
           catalogue_facts.cover_asset_id AS facts_asset_id,
           catalogue_facts.cover_checked_at,
           COALESCE((SELECT wi.value FROM work_identifiers wi
                     WHERE wi.work_id = edition_works.work_id AND wi.scheme = 'hardcover'
                     ORDER BY wi.value LIMIT 1), '') AS hardcover_id
    FROM editions
    JOIN edition_works ON edition_works.edition_id = editions.id
    JOIN catalogue_facts ON catalogue_facts.work_id = edition_works.work_id
    WHERE editions.format = 'ebook'
      AND catalogue_facts.provider_code = 'hardcover'
      AND catalogue_facts.applied_at IS NOT NULL
      AND NOT EXISTS (SELECT 1 FROM edition_works other
                       WHERE other.edition_id = editions.id AND other.work_id <> edition_works.work_id)
      AND field_write_allowed('edition', editions.id, 'cover', 'provider', 'hardcover')
)
SELECT due.edition_id,
       due.work_id,
       due.cover_url::text AS cover_url,
       due.hardcover_id::text AS hardcover_id,
       COALESCE(due.facts_asset_id, provider_covers.asset_id)::uuid AS cover_asset_id
FROM due
LEFT JOIN provider_covers ON provider_covers.provider_code = 'hardcover'
                         AND provider_covers.external_id = due.hardcover_id
                         AND due.cover_url = ''
WHERE (due.cover_url <> '' OR due.hardcover_id <> '')
  AND due.current_asset_id IS DISTINCT FROM COALESCE(due.facts_asset_id, provider_covers.asset_id)
  AND (COALESCE(due.facts_asset_id, provider_covers.asset_id) IS NOT NULL
       OR (due.cover_url <> ''
           AND (due.cover_checked_at IS NULL OR due.cover_checked_at < now() - interval '1 hour'))
       OR (due.cover_url = ''
           AND (provider_covers.checked_at IS NULL OR provider_covers.checked_at < now() - interval '1 hour')))
ORDER BY due.edition_id
LIMIT sqlc.arg(max_rows);

-- name: SetEditionCoverFromCatalogue :execrows
-- The catalogue's cover on one edition, unless a person locked the field. The
-- check is in the statement for SetEditionCoverIfUnlocked's reason: a person
-- choosing a cover and this pass are concurrent.
UPDATE editions
SET cover_asset_id = sqlc.arg(asset_id), updated_at = now()
WHERE editions.id = sqlc.arg(edition_id)
  AND field_write_allowed('edition', sqlc.arg(edition_id)::uuid, 'cover', 'provider', 'hardcover');

-- name: ListAssetHashes :many
-- Every stored picture's id and hash, for the sweep that finds the ones whose
-- file has gone from the data folder.
SELECT id, content_hash FROM assets ORDER BY id;

-- name: ReleaseMissingAssets :exec
-- Lets go of pictures whose files are gone, wherever a pass knows how to fetch
-- them again: a catalogue record's cover and a provider's cover are fetched
-- again once they read as never tried, and an author with no portrait is given
-- one. Fetching the same bytes again yields the same asset row, so an edition
-- that wears one of these covers keeps pointing at it and needs no change here.
WITH facts AS (
    UPDATE catalogue_facts SET cover_asset_id = NULL, cover_checked_at = NULL
    WHERE cover_asset_id = ANY(sqlc.arg(asset_ids)::uuid[])
), covers AS (
    DELETE FROM provider_covers WHERE asset_id = ANY(sqlc.arg(asset_ids)::uuid[])
)
UPDATE people SET image_asset_id = NULL, updated_at = now()
WHERE image_asset_id = ANY(sqlc.arg(asset_ids)::uuid[]);

-- name: ListEditionFileCoverHashes :many
-- The hashes of the pictures a book's own files offered as its cover. A rescan
-- reads the files' pictures again when any of these has no file on disk.
SELECT assets.content_hash
FROM field_candidates
JOIN assets ON assets.id::text = field_candidates.value
WHERE field_candidates.entity_kind = 'edition'
  AND field_candidates.entity_id = sqlc.arg(edition_id)
  AND field_candidates.field_name = 'cover'
  AND field_candidates.source_kind = 'filetag';
