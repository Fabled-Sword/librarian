-- name: ListBetterRecordCandidates :many
-- For each shelf book, the stored records of the same title that more people
-- read than the one it holds. Only a CANDIDATE: the pass decides in Go
-- whether the titles really agree and an author is shared, so the SQL is
-- generous and the rule is the code's.
--
-- Not a candidate:
--   - a record Hardcover marks as a duplicate of another (canonical_id): the
--     bibliography pass folds those already;
--   - a record already aliased to another (record_aliases): one the shelf has
--     moved off;
--   - a record another shelf book holds: that is a second edition question,
--     adoption's, not this pass's;
--   - a record a person refused for one of this book's copies (record_refusals).
--
-- "More" is at least twice as many readers and at least min_gain more, so a
-- record one reader ahead today is not moved to and back as the counts drift.
SELECT works.id AS work_id, works.title AS work_title,
       COALESCE(work_author_names(works.id), '{}')::text[] AS work_authors,
       -- The authors' own provider ids, where the bibliography pass linked
       -- them: a pen name's record and its writers' record share no name.
       COALESCE((SELECT array_agg(DISTINCT person_identifiers.value)
                   FROM work_contributors
                   JOIN person_identifiers ON person_identifiers.person_id = work_contributors.person_id
                                          AND person_identifiers.scheme = held.scheme
                  WHERE work_contributors.work_id = works.id
                    AND work_contributors.role = 'author'), '{}')::text[] AS work_author_ids,
       cur.external_id AS current_id, cur.payload AS current_payload,
       cand.external_id AS candidate_id, cand.payload AS candidate_payload
FROM works
JOIN work_identifiers held ON held.work_id = works.id AND held.scheme = sqlc.arg(provider_code)::text
JOIN provider_records cur ON cur.provider_code = held.scheme AND cur.kind = 'book'
                         AND cur.external_id = held.value
JOIN provider_records cand ON cand.provider_code = cur.provider_code AND cand.kind = 'book'
                          AND record_title_key(cand.payload->>'title') IN (
                              record_title_key(works.title), record_title_key(cur.payload->>'title'))
LEFT JOIN work_identifiers holder ON holder.scheme = cand.provider_code
                                 AND holder.value = cand.external_id
WHERE EXISTS (SELECT 1 FROM edition_works WHERE edition_works.work_id = works.id)
  AND cand.external_id <> cur.external_id
  AND jsonb_typeof(cand.payload->'canonical_id') IS DISTINCT FROM 'number'
  AND COALESCE((cand.payload->>'users_count')::bigint, 0)
      >= 2 * COALESCE((cur.payload->>'users_count')::bigint, 0)
  AND COALESCE((cand.payload->>'users_count')::bigint, 0)
      >= COALESCE((cur.payload->>'users_count')::bigint, 0) + sqlc.arg(min_gain)::bigint
  AND NOT EXISTS (SELECT 1 FROM record_aliases
                  WHERE record_aliases.provider = cand.provider_code
                    AND record_aliases.record_id = cand.external_id)
  AND (holder.work_id IS NULL OR holder.work_id = works.id)
  AND NOT EXISTS (SELECT 1 FROM record_refusals
                  JOIN edition_works ON edition_works.edition_id = record_refusals.edition_id
                  WHERE edition_works.work_id = works.id
                    AND record_refusals.provider = cand.provider_code
                    AND record_refusals.record_id = cand.external_id)
ORDER BY works.id, cur.external_id, COALESCE((cand.payload->>'users_count')::bigint, 0) DESC, cand.external_id;

-- name: DropOtherWorkIdentifiers :many
-- The records a work held besides the one it moved to, taken off it; the pass
-- aliases each to the one it kept.
DELETE FROM work_identifiers
WHERE work_id = sqlc.arg(work_id) AND scheme = sqlc.arg(scheme)::text AND value <> sqlc.arg(kept)::text
RETURNING value;

-- name: AliasRecord :exec
-- A record the shelf moved off is the same book as the one it moved to. Any
-- alias that pointed at the record now points past it, so a chain never
-- forms: A moved to B, then B to C, leaves A and B both naming C. The record
-- moved TO is nobody's alias any more, since a book holds it.
WITH repointed AS (
    UPDATE record_aliases SET same_as = sqlc.arg(same_as)::text
    WHERE provider = sqlc.arg(provider)::text AND same_as = sqlc.arg(record_id)::text
      AND record_id <> sqlc.arg(same_as)::text
), cleared AS (
    DELETE FROM record_aliases
    WHERE provider = sqlc.arg(provider)::text AND record_id = sqlc.arg(same_as)::text
)
INSERT INTO record_aliases (provider, record_id, same_as)
VALUES (sqlc.arg(provider)::text, sqlc.arg(record_id)::text, sqlc.arg(same_as)::text)
ON CONFLICT (provider, record_id) DO UPDATE SET same_as = EXCLUDED.same_as, aliased_at = now();

-- name: ListRecordAliases :many
SELECT record_id, same_as FROM record_aliases
WHERE provider = sqlc.arg(provider)::text AND record_id = ANY(sqlc.arg(record_ids)::text[]);
