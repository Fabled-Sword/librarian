-- Reverses 0148. The queries that read these are rewritten with them, so a
-- down migration belongs with a checkout of the queries from before.
DROP VIEW catalogue_unapplied;
DROP FUNCTION work_has_provider_cover(uuid);
DROP FUNCTION file_paths(uuid, text);
DROP FUNCTION is_whole_walk(text, text[]);
