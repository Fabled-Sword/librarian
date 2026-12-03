-- The libraries an invite grants. Whoever registers with the invite is given
-- each of these rows in library_access, in the same transaction that spends
-- it, so a new person's first page already shows the shelf they were invited
-- to rather than "Nothing shared with you yet".
--
-- A library deleted before the invite is used takes its row with it, and so
-- does a revoked invite.
CREATE TABLE invite_libraries (
    invite_id uuid NOT NULL REFERENCES invites(id) ON DELETE CASCADE,
    library_id uuid NOT NULL REFERENCES libraries(id) ON DELETE CASCADE,
    can_manage boolean DEFAULT false NOT NULL,
    PRIMARY KEY (invite_id, library_id)
);

CREATE INDEX invite_libraries_library_id_idx ON invite_libraries (library_id);
