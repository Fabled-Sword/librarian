-- Reverses 0151: edition_hand_edited asks about every field on its own again.
-- The queries that call edition_hand_edited_besides are rewritten with it, so
-- a down migration belongs with a checkout of the queries from before.
CREATE OR REPLACE FUNCTION edition_hand_edited(edition uuid) RETURNS boolean
    LANGUAGE sql STABLE
    AS $$
    SELECT EXISTS (
        SELECT 1 FROM field_provenance
        WHERE (field_provenance.locked OR field_provenance.source_kind = 'human')
          AND ((field_provenance.entity_kind = 'edition' AND field_provenance.entity_id = edition)
            OR (field_provenance.entity_kind = 'work' AND field_provenance.entity_id IN (
                    SELECT edition_works.work_id FROM edition_works
                    WHERE edition_works.edition_id = edition)))
    )
$$;

DROP FUNCTION edition_hand_edited_besides(uuid, text);
