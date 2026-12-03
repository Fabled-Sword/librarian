-- WHETHER A PERSON CORRECTED A BOOK, leaving one field out of the question.
-- A field counts as corrected when a person set it or it is locked, on the
-- edition or on any work the edition holds.
--
-- The field left out is the one a caller is about to act on. Joining a book's
-- parts asks with `naming` left out: a person saying "this is part 2 of 3" is
-- what lets the parts be joined, and the join is what that answer was for, so
-- it is not a correction the join would lose. Every other caller asks about
-- every field, through edition_hand_edited.
CREATE FUNCTION edition_hand_edited_besides(edition uuid, besides text) RETURNS boolean
    LANGUAGE sql STABLE
    AS $$
    SELECT EXISTS (
        SELECT 1 FROM field_provenance
        WHERE (field_provenance.locked OR field_provenance.source_kind = 'human')
          AND field_provenance.field_name <> besides
          AND ((field_provenance.entity_kind = 'edition' AND field_provenance.entity_id = edition)
            OR (field_provenance.entity_kind = 'work' AND field_provenance.entity_id IN (
                    SELECT edition_works.work_id FROM edition_works
                    WHERE edition_works.edition_id = edition)))
    )
$$;

CREATE OR REPLACE FUNCTION edition_hand_edited(edition uuid) RETURNS boolean
    LANGUAGE sql STABLE
    AS $$
    SELECT edition_hand_edited_besides(edition, '')
$$;
