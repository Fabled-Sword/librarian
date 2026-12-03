CREATE OR REPLACE FUNCTION work_series_name(work uuid) RETURNS text
    LANGUAGE sql STABLE
    AS $$
    SELECT COALESCE((
        SELECT series.name FROM work_series
          JOIN series ON series.id = work_series.series_id
         WHERE work_series.work_id = work
         ORDER BY series.name LIMIT 1
    ), '')
$$;
