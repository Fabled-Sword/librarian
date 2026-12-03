-- Reverses 0147. Rows the trigger settled and the orphans it cleared stay
-- settled: there is nothing to restore them from.

DROP INDEX root_folders_scannable;
ALTER TABLE root_folders
    ADD COLUMN kind text NOT NULL DEFAULT 'library',
    ADD COLUMN drained_at timestamp with time zone;
ALTER TABLE root_folders ALTER COLUMN kind DROP DEFAULT;
ALTER TABLE root_folders
    ADD CONSTRAINT root_folders_drained_only_migration CHECK (((drained_at IS NULL) OR (kind = 'migration_source'::text))),
    ADD CONSTRAINT root_folders_kind_check CHECK ((kind = ANY (ARRAY['library'::text, 'migration_source'::text])));
CREATE INDEX root_folders_scannable ON root_folders USING btree (kind, library_id) WHERE ((kind = 'library'::text) AND enabled);

CREATE FUNCTION withdraw_alerts_of_deleted() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    UPDATE metadata_alerts
    SET resolved_at = now(), resolution = 'withdrawn'
    WHERE entity_kind = TG_ARGV[0]
      AND entity_id = OLD.id
      AND resolved_at IS NULL;
    RETURN OLD;
END;
$$;

DROP TRIGGER editions_settle_records ON editions;
DROP TRIGGER people_settle_records ON people;
DROP TRIGGER series_settle_records ON series;
DROP TRIGGER works_settle_records ON works;
DROP FUNCTION settle_records_of_deleted();

CREATE TRIGGER editions_withdraw_alerts AFTER DELETE ON editions FOR EACH ROW EXECUTE FUNCTION withdraw_alerts_of_deleted('edition');
CREATE TRIGGER people_withdraw_alerts AFTER DELETE ON people FOR EACH ROW EXECUTE FUNCTION withdraw_alerts_of_deleted('person');
CREATE TRIGGER series_withdraw_alerts AFTER DELETE ON series FOR EACH ROW EXECUTE FUNCTION withdraw_alerts_of_deleted('series');
CREATE TRIGGER works_withdraw_alerts AFTER DELETE ON works FOR EACH ROW EXECUTE FUNCTION withdraw_alerts_of_deleted('work');
