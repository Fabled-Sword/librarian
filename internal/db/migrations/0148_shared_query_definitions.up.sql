-- Definitions several queries share. Each is written once here, so the
-- queries that ask the same question cannot drift into different answers.

-- A WHOLE WALK: a scan that succeeded and was not limited to some folders
-- (`paths` names the folders of a partial scan). Only a whole walk says
-- anything about what is missing, and only a whole walk satisfies a request to
-- rescan a root. Plain SQL and IMMUTABLE, so the planner reads it inline.
CREATE FUNCTION is_whole_walk(state text, paths text[]) RETURNS boolean
    LANGUAGE sql IMMUTABLE
    AS $$
    SELECT state = 'succeeded' AND paths IS NULL
$$;

-- Every path one stored file is at, sorted, or its current path when the path
-- table has no row for it. One payload can sit at several paths.
CREATE FUNCTION file_paths(file uuid, fallback text) RETURNS text[]
    LANGUAGE sql STABLE
    AS $$
    SELECT COALESCE((SELECT array_agg(media_file_paths.path ORDER BY media_file_paths.path)
                       FROM media_file_paths
                      WHERE media_file_paths.media_file_id = file),
                    ARRAY[fallback])
$$;

-- Whether a provider can give this book a cover: its stored record names one,
-- or it is matched to a Hardcover book. The cover endpoint falls back to these
-- in that order, after the shelf's own picture.
CREATE FUNCTION work_has_provider_cover(work uuid) RETURNS boolean
    LANGUAGE sql STABLE
    AS $$
    SELECT EXISTS (SELECT 1 FROM catalogue_facts
                    WHERE catalogue_facts.work_id = work AND catalogue_facts.cover_url <> '')
        OR EXISTS (SELECT 1 FROM work_identifiers
                    WHERE work_identifiers.work_id = work AND work_identifiers.scheme = 'hardcover')
$$;

-- A book's stored provider record that has not been written onto it yet. The
-- lookup pass applies these, and so does the button on a book page, so both
-- read this one view. A book matched to two records of one provider takes the
-- one whose id sorts first, so both always apply the same record.
CREATE VIEW catalogue_unapplied AS
SELECT DISTINCT ON (catalogue_facts.work_id)
       catalogue_facts.work_id, provider_records.provider_code, provider_records.payload
FROM catalogue_facts
JOIN work_identifiers ON work_identifiers.work_id = catalogue_facts.work_id
                     AND work_identifiers.scheme = catalogue_facts.provider_code
JOIN provider_records ON provider_records.provider_code = catalogue_facts.provider_code
                     AND provider_records.kind = 'book'
                     AND provider_records.external_id = work_identifiers.value
WHERE catalogue_facts.applied_at IS NULL
ORDER BY catalogue_facts.work_id, provider_records.external_id;
