-- A SERIES' LEAD AUTHOR for one reader: the author most of the reader's books
-- in it are by, ties going to the name that sorts first. NULL when none of
-- those books credits an author. The series page heads with this author, the
-- series shelf's card names them, and the navbar's search shows them beside
-- the series, so all three read it here.
--
-- Only the reader's own books are counted (user_owns_work): a book in a
-- library they cannot open must not decide whose name they are shown.
CREATE FUNCTION series_lead(reader uuid, of_series uuid) RETURNS uuid
    LANGUAGE sql STABLE
    AS $$
    SELECT people.id
      FROM work_series
      JOIN work_contributors ON work_contributors.work_id = work_series.work_id
                            AND work_contributors.role = 'author'
      JOIN people ON people.id = work_contributors.person_id
     WHERE work_series.series_id = of_series
       AND user_owns_work(reader, work_series.work_id)
     GROUP BY people.id, people.name
     ORDER BY count(*) DESC, people.name
     LIMIT 1
$$;
