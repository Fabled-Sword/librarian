-- Reverses 0153: the columns come back empty, as a copy never filed reads.
ALTER TABLE scans
    ADD COLUMN tidied integer DEFAULT 0 NOT NULL,
    ADD COLUMN reclaimed bigint DEFAULT 0 NOT NULL,
    ADD CONSTRAINT scans_tidy_counts_sane CHECK (((tidied >= 0) AND (reclaimed >= 0)));

ALTER TABLE editions
    ADD COLUMN auto_filed_at timestamp with time zone,
    ADD COLUMN catalogue_changed_at timestamp with time zone,
    ADD COLUMN auto_filing_tried_at timestamp with time zone,
    ADD COLUMN keep_location boolean DEFAULT false NOT NULL;
CREATE INDEX editions_awaiting_auto_filing ON editions USING btree (id) WHERE (auto_filed_at IS NULL);
CREATE INDEX editions_catalogue_changed ON editions USING btree (id) WHERE (catalogue_changed_at IS NOT NULL);

CREATE FUNCTION requeue_edition_for_filing() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    UPDATE editions SET catalogue_changed_at = now() WHERE id = NEW.edition_id;
    RETURN NULL;
END $$;

CREATE FUNCTION requeue_work_editions_for_filing() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    changed uuid;
BEGIN
    IF TG_TABLE_NAME = 'works' THEN
        changed := NEW.id;
    ELSE
        changed := NEW.entity_id;
    END IF;
    UPDATE editions SET catalogue_changed_at = now()
    WHERE id IN (SELECT edition_id FROM edition_works WHERE work_id = changed);
    RETURN NULL;
END $$;

CREATE TRIGGER edition_moved_work AFTER UPDATE OF work_id ON edition_works FOR EACH ROW WHEN ((old.work_id IS DISTINCT FROM new.work_id)) EXECUTE FUNCTION requeue_edition_for_filing();
CREATE TRIGGER work_authors_resourced AFTER UPDATE ON field_provenance FOR EACH ROW WHEN (((new.entity_kind = 'work'::text) AND (new.field_name = 'authors'::text) AND ((old.source_kind IS DISTINCT FROM new.source_kind) OR (old.source_ref IS DISTINCT FROM new.source_ref)))) EXECUTE FUNCTION requeue_work_editions_for_filing();
CREATE TRIGGER work_authors_sourced AFTER INSERT ON field_provenance FOR EACH ROW WHEN (((new.entity_kind = 'work'::text) AND (new.field_name = 'authors'::text))) EXECUTE FUNCTION requeue_work_editions_for_filing();
CREATE TRIGGER works_title_changed AFTER UPDATE OF title ON works FOR EACH ROW WHEN ((old.title IS DISTINCT FROM new.title)) EXECUTE FUNCTION requeue_work_editions_for_filing();
