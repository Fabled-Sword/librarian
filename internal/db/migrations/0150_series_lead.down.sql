-- Reverses 0150. The queries that read it are rewritten with it, so a down
-- migration belongs with a checkout of the queries from before.
DROP FUNCTION series_lead(uuid, uuid);
