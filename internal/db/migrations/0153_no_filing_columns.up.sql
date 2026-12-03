-- Librarian reads the library in place and files nothing, so the columns that
-- tracked filing have nothing left to record: when a copy was filed, when
-- filing it was last tried, a person's "leave it where it is", and the stamp
-- that queued a copy for refiling when its title, authors or work changed.
-- The triggers that wrote that stamp go with it. A scan no longer tidies
-- folders, so its tidied and reclaimed counts go too.
--
-- filing_moves stays: Settings -> Log shows the moves earlier versions made.
DROP TRIGGER IF EXISTS edition_moved_work ON edition_works;
DROP TRIGGER IF EXISTS work_authors_resourced ON field_provenance;
DROP TRIGGER IF EXISTS work_authors_sourced ON field_provenance;
DROP TRIGGER IF EXISTS works_title_changed ON works;
DROP FUNCTION IF EXISTS requeue_edition_for_filing();
DROP FUNCTION IF EXISTS requeue_work_editions_for_filing();

DROP INDEX IF EXISTS editions_awaiting_auto_filing;
DROP INDEX IF EXISTS editions_catalogue_changed;
ALTER TABLE editions
    DROP COLUMN auto_filed_at,
    DROP COLUMN catalogue_changed_at,
    DROP COLUMN auto_filing_tried_at,
    DROP COLUMN keep_location;

ALTER TABLE scans
    DROP CONSTRAINT scans_tidy_counts_sane,
    DROP COLUMN tidied,
    DROP COLUMN reclaimed;
