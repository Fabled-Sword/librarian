-- A book's writers are all 'author', in the order they are credited: nothing
-- reads a separate co-author, and nothing writes one. Any row that carries the
-- role becomes an author row, unless that person is already an author of the
-- work, and the role goes.
DELETE FROM work_contributors c
 WHERE c.role = 'co_author'
   AND EXISTS (SELECT 1 FROM work_contributors a
                WHERE a.work_id = c.work_id AND a.person_id = c.person_id AND a.role = 'author');
UPDATE work_contributors SET role = 'author' WHERE role = 'co_author';
DELETE FROM contributor_roles WHERE code = 'co_author';

CREATE OR REPLACE FUNCTION work_author_ids(work uuid) RETURNS text[]
    LANGUAGE sql STABLE
    AS $$
    SELECT COALESCE((
        SELECT array_agg(people.id::text ORDER BY work_contributors.ordinal, people.sort_name, people.id)
          FROM work_contributors
          JOIN people ON people.id = work_contributors.person_id
         WHERE work_contributors.work_id = work
           AND work_contributors.role = 'author'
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
           AND work_contributors.role = 'author'
    ), '{}')
$$;
