-- What a deleted book, work, person or series leaves behind, and root folders
-- of one kind.

-- 1. A deleted entity's polymorphic rows.
--
-- Flags, alerts, field provenance and field candidates name their entity by
-- kind and id, with no foreign key to cascade. When the entity goes, its open
-- alerts are withdrawn, its open flags are cleared, and its field rows are
-- dropped. Clearing a flag goes through its book, so a flag left open on a
-- book that is gone could never be cleared, and would sit in the managers'
-- queue and its count for good.

CREATE FUNCTION settle_records_of_deleted() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    UPDATE metadata_alerts
    SET resolved_at = now(), resolution = 'withdrawn'
    WHERE entity_kind = TG_ARGV[0]
      AND entity_id = OLD.id
      AND resolved_at IS NULL;
    UPDATE data_flags
    SET cleared_at = now()
    WHERE entity_kind = TG_ARGV[0]
      AND entity_id = OLD.id
      AND cleared_at IS NULL;
    DELETE FROM field_provenance WHERE entity_kind = TG_ARGV[0] AND entity_id = OLD.id;
    DELETE FROM field_candidates WHERE entity_kind = TG_ARGV[0] AND entity_id = OLD.id;
    RETURN OLD;
END;
$$;

DROP TRIGGER editions_withdraw_alerts ON editions;
DROP TRIGGER people_withdraw_alerts ON people;
DROP TRIGGER series_withdraw_alerts ON series;
DROP TRIGGER works_withdraw_alerts ON works;
DROP FUNCTION withdraw_alerts_of_deleted();

CREATE TRIGGER editions_settle_records AFTER DELETE ON editions FOR EACH ROW EXECUTE FUNCTION settle_records_of_deleted('edition');
CREATE TRIGGER people_settle_records AFTER DELETE ON people FOR EACH ROW EXECUTE FUNCTION settle_records_of_deleted('person');
CREATE TRIGGER series_settle_records AFTER DELETE ON series FOR EACH ROW EXECUTE FUNCTION settle_records_of_deleted('series');
CREATE TRIGGER works_settle_records AFTER DELETE ON works FOR EACH ROW EXECUTE FUNCTION settle_records_of_deleted('work');

-- The rows already left behind by entities deleted before this trigger.
UPDATE data_flags
SET cleared_at = now()
WHERE cleared_at IS NULL
  AND NOT (
       (entity_kind = 'edition' AND EXISTS (SELECT 1 FROM editions x WHERE x.id = data_flags.entity_id))
    OR (entity_kind = 'work'    AND EXISTS (SELECT 1 FROM works x    WHERE x.id = data_flags.entity_id))
    OR (entity_kind = 'person'  AND EXISTS (SELECT 1 FROM people x   WHERE x.id = data_flags.entity_id))
    OR (entity_kind = 'series'  AND EXISTS (SELECT 1 FROM series x   WHERE x.id = data_flags.entity_id)));

DELETE FROM field_provenance
WHERE NOT (
       (entity_kind = 'edition' AND EXISTS (SELECT 1 FROM editions x WHERE x.id = field_provenance.entity_id))
    OR (entity_kind = 'work'    AND EXISTS (SELECT 1 FROM works x    WHERE x.id = field_provenance.entity_id))
    OR (entity_kind = 'person'  AND EXISTS (SELECT 1 FROM people x   WHERE x.id = field_provenance.entity_id))
    OR (entity_kind = 'series'  AND EXISTS (SELECT 1 FROM series x   WHERE x.id = field_provenance.entity_id)));

DELETE FROM field_candidates
WHERE NOT (
       (entity_kind = 'edition' AND EXISTS (SELECT 1 FROM editions x WHERE x.id = field_candidates.entity_id))
    OR (entity_kind = 'work'    AND EXISTS (SELECT 1 FROM works x    WHERE x.id = field_candidates.entity_id))
    OR (entity_kind = 'person'  AND EXISTS (SELECT 1 FROM people x   WHERE x.id = field_candidates.entity_id))
    OR (entity_kind = 'series'  AND EXISTS (SELECT 1 FROM series x   WHERE x.id = field_candidates.entity_id)));

-- 2. A root folder is a library folder.
--
-- Every root folder is walked and catalogued in place. A second kind, read once
-- by an import, was never built, so the kind column and the drained date it
-- carried go. A row of that kind, if one exists, becomes a library folder that
-- is switched off: nothing is walked that nobody asked for, and the folder
-- stays in Settings to remove or switch on.

UPDATE root_folders SET enabled = false WHERE kind <> 'library';

ALTER TABLE root_folders
    DROP CONSTRAINT root_folders_drained_only_migration,
    DROP CONSTRAINT root_folders_kind_check;
DROP INDEX root_folders_scannable;
ALTER TABLE root_folders
    DROP COLUMN drained_at,
    DROP COLUMN kind;

CREATE INDEX root_folders_scannable ON root_folders USING btree (library_id) WHERE enabled;
