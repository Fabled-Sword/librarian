-- name: UpsertSubject :one
-- Find or create one subject label.
--
-- A real upsert on (kind, sort_label). Unlike people — where two humans can
-- share a name and a hard constraint would make one unrepresentable — two
-- genres with the same normalised label ARE the same genre.
--
-- The FIRST spelling keeps the display label. Overwriting on every conflict
-- would make it depend on scan order, so the same library would render
-- "FICTION" one day and "Fiction" the next.
INSERT INTO subjects (label, sort_label, kind)
VALUES (sqlc.arg(label), sqlc.arg(sort_label), sqlc.arg(kind))
ON CONFLICT (kind, sort_label) DO UPDATE SET sort_label = subjects.sort_label
RETURNING *;

-- name: AddWorkSubject :exec
-- DO NOTHING on conflict: a rescan re-derives the same pairs every time.
INSERT INTO work_subjects (work_id, subject_id, source_kind)
VALUES (sqlc.arg(work_id), sqlc.arg(subject_id), sqlc.arg(source_kind))
ON CONFLICT (work_id, subject_id) DO NOTHING;

-- name: ListSubjectsForWork :many
-- What this book is about, for its page.
--
-- Ordered by kind then label so a book renders the same way every time, and so
-- the cleaner `tag` values group together rather than interleaving with the
-- genre soup.
SELECT sqlc.embed(subjects), work_subjects.source_kind
FROM work_subjects
JOIN subjects ON subjects.id = work_subjects.subject_id
WHERE work_subjects.work_id = sqlc.arg(work_id)
ORDER BY subjects.kind, subjects.label;
