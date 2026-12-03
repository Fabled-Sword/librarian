-- A book in two series is named by the series the shelf lists it under: the
-- first by sort name, then id, so "The Alpha Saga" files under A everywhere.
CREATE OR REPLACE FUNCTION work_series_name(work uuid) RETURNS text
    LANGUAGE sql STABLE
    AS $$
    SELECT COALESCE((
        SELECT series.name FROM work_series
          JOIN series ON series.id = work_series.series_id
         WHERE work_series.work_id = work
         ORDER BY series.sort_name, series.id LIMIT 1
    ), '')
$$;
