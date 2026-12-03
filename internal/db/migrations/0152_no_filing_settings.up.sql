-- Librarian reads the library in place and files nothing, so the switch that
-- paused automatic filing and the cap on how many books one pass moved have
-- nothing left to govern. Their stored values go with them.
DELETE FROM settings WHERE key IN ('filing.automatic', 'filing.per_pass');
