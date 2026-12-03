-- name: IdentifierRefused :one
-- Whether this edition's claim to an identifier was settled: its scan
-- then claims nothing and raises nothing. Every verdict refuses — even
-- same_book, where the edition holding it already is the book it names.
SELECT EXISTS (SELECT 1 FROM identifier_verdicts
               WHERE edition_id = sqlc.arg(edition_id) AND scheme = sqlc.arg(scheme)
                 AND value = sqlc.arg(value))::boolean AS refused;

-- name: EditionsShareWork :one
-- Whether two editions are copies of one book: an audiobook and its ebook, or
-- two copies of one format, which the one-copy pass settles. An identifier
-- one of them holds is no news to the other.
SELECT EXISTS (SELECT 1 FROM edition_works a
               JOIN edition_works b ON b.work_id = a.work_id AND b.ordinal = 0
               WHERE a.edition_id = sqlc.arg(a)::uuid AND a.ordinal = 0
                 AND b.edition_id = sqlc.arg(b)::uuid)::boolean AS shared;

-- name: ListIdentifierCollisions :many
-- Every open "identifier … already names another edition" card, with what
-- settling it needs: the identifier, the edition that holds it, both books,
-- and the Hardcover book the catalogue matched each book to (0 when none).
--
-- THE CATALOGUE'S MATCH, NOT THE EDITION'S HARDCOVER LINK: the holder's link
-- may have been found by the very identifier in dispute, and would then
-- always agree with it. The catalogue matched the book by title and author.
--
-- THE VALUE IS READ BACK OUT OF THE CARD'S MESSAGE, which ingest writes as
-- "identifier <scheme>=<value> already names another edition". A card whose
-- message does not parse comes back with value '' and is left alone.
WITH open_cards AS (
    SELECT metadata_alerts.entity_id AS claimant,
           metadata_alerts.field_name,
           split_part(metadata_alerts.field_name, ':', 2)::text AS scheme,
           COALESCE(substring(metadata_alerts.detail->>'message' from '=([^ ]+) already names'), '')::text AS value
    FROM metadata_alerts
    WHERE metadata_alerts.resolved_at IS NULL
      AND metadata_alerts.kind = 'scan_warning'
      AND metadata_alerts.entity_kind = 'edition'
      AND metadata_alerts.field_name LIKE 'identifier:%'
)
SELECT open_cards.claimant, open_cards.field_name, open_cards.scheme, open_cards.value,
       COALESCE(edition_identifiers.edition_id, '00000000-0000-0000-0000-000000000000')::uuid AS owner,
       COALESCE((SELECT edition_works.work_id FROM edition_works
                 WHERE edition_works.edition_id = open_cards.claimant AND edition_works.ordinal = 0),
                '00000000-0000-0000-0000-000000000000')::uuid AS claimant_work,
       COALESCE((SELECT edition_works.work_id FROM edition_works
                 WHERE edition_works.edition_id = edition_identifiers.edition_id AND edition_works.ordinal = 0),
                '00000000-0000-0000-0000-000000000000')::uuid AS owner_work,
       COALESCE((SELECT work_identifiers.value FROM edition_works
                 JOIN work_identifiers ON work_identifiers.work_id = edition_works.work_id
                                      AND work_identifiers.scheme = 'hardcover'
                 WHERE edition_works.edition_id = open_cards.claimant AND edition_works.ordinal = 0
                   AND work_identifiers.value ~ '^[0-9]+$'
                 LIMIT 1), '0')::integer AS claimant_book,
       COALESCE((SELECT work_identifiers.value FROM edition_works
                 JOIN work_identifiers ON work_identifiers.work_id = edition_works.work_id
                                      AND work_identifiers.scheme = 'hardcover'
                 WHERE edition_works.edition_id = edition_identifiers.edition_id AND edition_works.ordinal = 0
                   AND work_identifiers.value ~ '^[0-9]+$'
                 LIMIT 1), '0')::integer AS owner_book
FROM open_cards
LEFT JOIN edition_identifiers ON edition_identifiers.scheme = open_cards.scheme
                             AND edition_identifiers.value = open_cards.value
ORDER BY open_cards.claimant, open_cards.field_name;

-- name: RecordIdentifierVerdict :exec
INSERT INTO identifier_verdicts (edition_id, scheme, value, verdict, hardcover_book)
VALUES (sqlc.arg(edition_id), sqlc.arg(scheme), sqlc.arg(value), sqlc.arg(verdict), sqlc.narg(hardcover_book))
ON CONFLICT (edition_id, scheme, value) DO UPDATE
   SET verdict = EXCLUDED.verdict, hardcover_book = EXCLUDED.hardcover_book, decided_at = now();

-- name: GiveIdentifierTo :execrows
-- The identifier moves to the edition it names, from the one it does not.
UPDATE edition_identifiers SET edition_id = sqlc.arg(claimant)
WHERE scheme = sqlc.arg(scheme) AND value = sqlc.arg(value) AND edition_id = sqlc.arg(owner);

-- name: ForgetHardcoverLinks :exec
-- Two editions whose identifiers changed are due a fresh Hardcover link. A
-- person's pick stays.
DELETE FROM hardcover_links
WHERE edition_id = ANY(sqlc.arg(edition_ids)::uuid[]) AND chosen_by IS NULL;

-- name: EditionIdentifiersNamingWork :many
-- The ISBNs and ASINs an edition holds that a work's identifiers hold too:
-- what ties this copy to that record. Read before a person's "Read it
-- again" takes the copy off the record. These are what the lookup after pairs
-- on first (GetWorkAwaitingCatalogue's identified_as, matched the same way), so
-- one left in place sends the copy straight back to the book it was taken off.
-- Beyond Thirty (Prose Version) held Beyond Thirty, Vol. 2's ISBN, from a
-- metadata.json another tool wrote, and went back to Vol. 2.
SELECT edition_identifiers.scheme, edition_identifiers.value,
       COALESCE((SELECT linked.value FROM work_identifiers AS linked
                 WHERE linked.work_id = sqlc.arg(work_id) AND linked.scheme = 'hardcover'
                   AND linked.value ~ '^[0-9]+$'
                 LIMIT 1), '0')::integer AS hardcover_book
FROM edition_identifiers
JOIN work_identifiers AS held
  ON held.work_id = sqlc.arg(work_id)
 AND held.value = edition_identifiers.value
 AND held.scheme = CASE edition_identifiers.scheme WHEN 'audible_asin' THEN 'asin'
                                                   ELSE edition_identifiers.scheme END
WHERE edition_identifiers.edition_id = sqlc.arg(edition_id)
  AND edition_identifiers.scheme IN ('isbn13', 'isbn10', 'asin', 'audible_asin')
ORDER BY edition_identifiers.scheme, edition_identifiers.value;

-- name: DropEditionIdentifier :exec
DELETE FROM edition_identifiers
WHERE edition_id = sqlc.arg(edition_id) AND scheme = sqlc.arg(scheme) AND value = sqlc.arg(value);

-- name: RefuseRecord :exec
-- A person's "Read it again" says this copy is not the record it leaves.
-- The record's provider id, read from the work being left.
INSERT INTO record_refusals (edition_id, provider, record_id, refused_by)
SELECT sqlc.arg(edition_id), work_identifiers.scheme, work_identifiers.value, sqlc.narg(refused_by)
FROM work_identifiers
WHERE work_identifiers.work_id = sqlc.arg(work_id)
  AND work_identifiers.scheme = sqlc.arg(provider_code)::text
ON CONFLICT (edition_id, provider, record_id) DO NOTHING;

-- name: RefusedRecordsForWork :many
-- The records a person has said one of this work's copies is not: what
-- neither the scheduled match nor "look it up again" may pair it with. With
-- their titles, for the siblings that agree with them only as they did.
SELECT DISTINCT record_refusals.record_id,
       COALESCE(provider_records.payload->>'title', '')::text AS title
FROM edition_works
JOIN record_refusals ON record_refusals.edition_id = edition_works.edition_id
LEFT JOIN provider_records ON provider_records.provider_code = record_refusals.provider
                          AND provider_records.kind = 'book'
                          AND provider_records.external_id = record_refusals.record_id
WHERE edition_works.work_id = sqlc.arg(work_id);
