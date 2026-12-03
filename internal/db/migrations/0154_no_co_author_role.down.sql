INSERT INTO contributor_roles (code, label, applies_to) VALUES ('co_author', 'Co-author', 'work')
ON CONFLICT (code) DO NOTHING;

CREATE OR REPLACE FUNCTION work_author_ids(work uuid) RETURNS text[]
    LANGUAGE sql STABLE
    AS $$
    SELECT COALESCE((
        SELECT array_agg(people.id::text ORDER BY work_contributors.ordinal, people.sort_name, people.id)
          FROM work_contributors
          JOIN people ON people.id = work_contributors.person_id
         WHERE work_contributors.work_id = work
           AND work_contributors.role IN ('author', 'co_author')
    ), '{}')
$$;

CREATE OR REPLACE FUNCTION work_author_names(work uuid) RETURNS text[]
    LANGUAGE sql STABLE
    AS $$
    SELECT COALESCE((
        SELECT array_agg(people.name ORDER BY work_contributors.ordinal, people.sort_name, people.id)
          FROM work_contributors
          JOIN people ON people.id = work_contributors.person_id
         WHERE work_contributors.work_id = work
           AND work_contributors.role IN ('author', 'co_author')
    ), '{}')
$$;
