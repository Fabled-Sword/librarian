-- name: UpsertMediaFileByHash :one
-- The scanner's entry point, and the mechanism that makes moving files safe.
-- Conflict is on content_hash, NOT on path: a renamed or relocated file
-- re-hashes to the same value and updates current_path on the existing row,
-- so its grouping — and therefore the book it belongs to — survives intact.
INSERT INTO media_files (content_hash, current_path, root_folder_id, size_bytes, mtime,
                         container, codec, duration_seconds, bitrate, channels, sample_rate)
VALUES (sqlc.arg(content_hash), sqlc.arg(current_path), sqlc.arg(root_folder_id),
        sqlc.arg(size_bytes), sqlc.narg(mtime), sqlc.narg(container), sqlc.narg(codec),
        sqlc.narg(duration_seconds), sqlc.narg(bitrate), sqlc.narg(channels),
        sqlc.narg(sample_rate))
--
-- The PROBE columns are refreshed too, and their absence was a real defect: a
-- file already in the database kept whatever the probe said the first time it
-- was read, for ever. So when probeMP3 was fixed to reject a Xing frame count
-- the bytes cannot hold, the affected files went on reporting
-- just under seven hours each for 248 seconds of audio — through a full
-- rescan, which re-probed them correctly and then threw the answer away.
--
-- COALESCE, and the direction matters: a fresh value wins, but a probe that
-- FAILED yields NULL and must not erase what a working one established. An
-- unreadable file during one scan is not evidence that its duration is
-- unknown.
ON CONFLICT (content_hash) DO UPDATE SET
    current_path = EXCLUDED.current_path,
    root_folder_id = EXCLUDED.root_folder_id,
    size_bytes = EXCLUDED.size_bytes,
    mtime = EXCLUDED.mtime,
    container = COALESCE(EXCLUDED.container, media_files.container),
    codec = COALESCE(EXCLUDED.codec, media_files.codec),
    duration_seconds = COALESCE(EXCLUDED.duration_seconds, media_files.duration_seconds),
    bitrate = COALESCE(EXCLUDED.bitrate, media_files.bitrate),
    channels = COALESCE(EXCLUDED.channels, media_files.channels),
    sample_rate = COALESCE(EXCLUDED.sample_rate, media_files.sample_rate),
    last_seen = now()
RETURNING *;

-- name: GetMediaFileByHash :one
SELECT * FROM media_files WHERE content_hash = sqlc.arg(content_hash);

-- name: ListStaleMediaFiles :many
-- Files not seen by the most recent scan of their root folder — candidates
-- for the vanished-file handling, never deleted automatically.
SELECT * FROM media_files
WHERE root_folder_id = sqlc.arg(root_folder_id)
  AND last_seen < sqlc.arg(scan_started_at)
ORDER BY current_path;

-- name: ListFilesMissedByLatestScan :many
-- Files the most recent COMPLETED scan of their folder did not come across, and
-- whether each still belongs to a book.
--
-- The same test the scan's own `vanished` count applies (ListStaleMediaFiles
-- above), asked against the latest scan that SUCCEEDED rather than the one in
-- hand. The count alone was a number nobody could act on: an
-- audiobook library could report several vanished after a full rescan while
-- every book file was verifiably on disk, and nothing in the app could say
-- which were meant.
--
-- SUCCEEDED ONLY. A cancelled or failed scan has "not seen" everything it never
-- reached, which is exactly why the scan only counts vanished files after a
-- walk that finished. A folder never successfully scanned reports nothing: no
-- scan has made a claim about it yet.
--
-- in_a_book separates the two situations this can describe. A file no book
-- holds cannot be reached through any book page, so it is invisible everywhere
-- else in the app — and the forget press drops it once it is gone,
-- refusing while its root_folder_id looks unmounted.
SELECT media_files.id AS media_file_id,
       media_files.current_path,
       media_files.root_folder_id,
       EXISTS (SELECT 1 FROM grouping_members
               WHERE grouping_members.media_file_id = media_files.id) AS in_a_book
FROM media_files
JOIN LATERAL (
    SELECT scans.started_at
    FROM scans
    WHERE scans.root_folder_id = media_files.root_folder_id
      -- A whole walk: one of a single folder did not look anywhere else.
      AND is_whole_walk(scans.state, scans.paths)
    ORDER BY scans.started_at DESC
    LIMIT 1
) latest ON true
WHERE media_files.last_seen < latest.started_at
ORDER BY media_files.current_path;

-- name: ListBooksMissedByLatestScan :many
-- Books whose EVERY file the most recent completed scan of its folder did not
-- come across — the books "Forget books and files that are gone"
-- considers. The same missed-file test as ListFilesMissedByLatestScan above,
-- asked per book: one file still seen and the book is not listed.
--
-- A candidate list and no more. The caller stats every path before anything
-- is removed, because a scan's "did not see" is not "is gone": an NFS share
-- that did not come back looks exactly like this.
SELECT book_groupings.id AS grouping_id,
       book_groupings.edition_id,
       edition_hand_edited(book_groupings.edition_id)::boolean AS hand_edited,
       array_agg(media_files.id ORDER BY media_files.current_path)::uuid[] AS media_file_ids,
       array_agg(media_files.current_path ORDER BY media_files.current_path)::text[] AS paths,
       -- The folders the paths are under, so the caller can refuse a press
       -- while one of them is not mounted.
       array_agg(DISTINCT media_files.root_folder_id)::uuid[] AS root_folder_ids
FROM book_groupings
JOIN grouping_members ON grouping_members.grouping_id = book_groupings.id
JOIN media_files ON media_files.id = grouping_members.media_file_id
LEFT JOIN LATERAL (
    SELECT scans.started_at
    FROM scans
    WHERE scans.root_folder_id = media_files.root_folder_id
      -- A whole walk: one of a single folder did not look anywhere else.
      AND is_whole_walk(scans.state, scans.paths)
    ORDER BY scans.started_at DESC
    LIMIT 1
) latest ON true
GROUP BY book_groupings.id, book_groupings.edition_id
HAVING bool_and(latest.started_at IS NOT NULL AND media_files.last_seen < latest.started_at)
ORDER BY book_groupings.edition_id;

-- name: ListBooksWithNoFiles :many
-- Books whose grouping holds no file at all. Forget books and files that are
-- gone takes them too.
--
-- THE ENGINE EMPTIES THESE, NOT THE DISK. An edition is created together with
-- its grouping and its files. A book loses its last file only when the
-- catalogue moves that file elsewhere: a rescan drops a member its folder no
-- longer holds, or a file is joined to another edition. Middlemarch, say,
-- whose .mobi joined the edition beside it.
-- Each would still show on the shelf with nothing to open, and five held a pair card,
-- "another edition?", against the edition that took their file.
--
-- A grouping-less edition is not listed. That is a book the scanner never
-- finished creating, reported apart as "Books with no work".
SELECT book_groupings.id AS grouping_id,
       book_groupings.edition_id,
       edition_hand_edited(book_groupings.edition_id)::boolean AS hand_edited
FROM book_groupings
WHERE NOT EXISTS (SELECT 1 FROM grouping_members
                  WHERE grouping_members.grouping_id = book_groupings.id)
ORDER BY book_groupings.edition_id;

-- name: DeleteUnheldMediaFiles :execrows
-- The file rows of a book just forgotten, once no book holds them.
-- Their bytes are gone — the caller stat'd every one — so the row is all that
-- is left of them, and left behind it would stay on the "files the last scan
-- did not find" list for ever. A file another book still holds is kept.
DELETE FROM media_files
WHERE media_files.id = ANY(sqlc.arg(media_file_ids)::uuid[])
  AND NOT EXISTS (SELECT 1 FROM grouping_members
                  WHERE grouping_members.media_file_id = media_files.id);

-- name: UpsertFileFingerprint :exec
INSERT INTO file_fingerprints (media_file_id, kind, value)
VALUES (sqlc.arg(media_file_id), sqlc.arg(kind), sqlc.arg(value))
ON CONFLICT (media_file_id, kind) DO UPDATE SET value = EXCLUDED.value;

-- name: UpsertBookGrouping :one
-- The grouping decision, STORED. Once written it is never re-derived from
-- the filesystem — that is the invariant the whole subsystem exists to
-- protect, and the reason a rescan cannot re-split a confirmed book.
INSERT INTO book_groupings (edition_id, status, confidence, signals, decided_by)
VALUES (sqlc.arg(edition_id), sqlc.arg(status), sqlc.narg(confidence),
        sqlc.arg(signals), sqlc.arg(decided_by))
ON CONFLICT (edition_id) DO UPDATE SET
    status = EXCLUDED.status,
    confidence = EXCLUDED.confidence,
    signals = EXCLUDED.signals,
    decided_at = now(),
    decided_by = EXCLUDED.decided_by
RETURNING *;

-- name: GetGroupingForEdition :one
SELECT * FROM book_groupings WHERE edition_id = sqlc.arg(edition_id);

-- name: ListGroupingsNeedingReview :many
-- The review queue, ACL-scoped to libraries the caller can MANAGE — reading
-- a library is not enough to be shown its unresolved decisions.
--
-- `= needs_review`, not `<> confirmed`, and the difference is a whole feature:
-- `quarantined` is what an operator answering "this is NOT one book" leaves
-- behind, and `<> confirmed` would put that answer straight back on the
-- screen it was answered from. A queue is what still needs a decision, not
-- everything that is not yet perfect.
SELECT sqlc.embed(book_groupings), sqlc.embed(editions), sqlc.embed(works)
FROM book_groupings
JOIN editions ON editions.id = book_groupings.edition_id
JOIN edition_works ON edition_works.edition_id = editions.id AND edition_works.ordinal = 0
JOIN works ON works.id = edition_works.work_id
JOIN library_access ON library_access.library_id = editions.library_id
                   AND library_access.user_id = sqlc.arg(user_id)
                   AND library_access.can_manage
WHERE book_groupings.status = 'needs_review'
ORDER BY book_groupings.confidence NULLS FIRST, works.sort_title
LIMIT sqlc.arg(page_limit) OFFSET sqlc.arg(page_offset);

-- name: AddGroupingMember :exec
INSERT INTO grouping_members (grouping_id, media_file_id, ordinal, role)
VALUES (sqlc.arg(grouping_id), sqlc.arg(media_file_id), sqlc.arg(ordinal), sqlc.arg(role))
ON CONFLICT (grouping_id, media_file_id) DO UPDATE SET
    ordinal = EXCLUDED.ordinal,
    role = EXCLUDED.role;

-- name: SetGroupingMemberRole :execrows
-- Restate one member's ROLE and nothing else.
--
-- UPDATE, never an upsert, and that is the whole reason it exists beside
-- AddGroupingMember. This is the one write the re-derive path is allowed to
-- make against a grouping a HUMAN decided, so it must be incapable of adding a
-- member: a person who answered "these files are not one book" excluded files
-- on purpose, and an INSERT here would quietly put them back. :execrows so the
-- caller can tell "the role moved" from "that file is not a member of this
-- book" rather than assuming.
UPDATE grouping_members SET role = sqlc.arg(role)
WHERE grouping_id = sqlc.arg(grouping_id)
  AND media_file_id = sqlc.arg(media_file_id);

-- name: ListGroupingMembers :many
SELECT sqlc.embed(media_files), grouping_members.ordinal, grouping_members.role
FROM grouping_members
JOIN media_files ON media_files.id = grouping_members.media_file_id
WHERE grouping_members.grouping_id = sqlc.arg(grouping_id)
ORDER BY grouping_members.ordinal;

-- name: RemoveGroupingMember :exec
DELETE FROM grouping_members
WHERE grouping_id = sqlc.arg(grouping_id) AND media_file_id = sqlc.arg(media_file_id);

-- name: ListContentsFiledInSeveralFolders :many
-- One payload written under several names, and where.
--
-- A FACT ABOUT THE DISK, not a defect in the engine, and that is why it belongs
-- in the maintenance report rather than in the review queue. content_hash is
-- UNIQUE, so one payload is ONE media_files row however many directories hold
-- it: the catalogue shows one book because there is one file, and the other
-- names promise books the operator does not have. It is common in a real
-- library: one file copied under two authors' folders is one book on the shelf
-- and two on the disk.
--
-- Nothing here is answerable by a decision, which is the whole reason this
-- moved: it asks the operator to go and look at a download, and a queue of
-- things nobody can answer is a queue nobody reads.
--
-- DIFFERENT FOLDERS ONLY. Two names in one directory are the ordinary
-- `Title.epub` beside `Author - Title.epub` shape — common in a library filled from
-- several sources — and reporting those would bury the ones that matter.
--
-- Unscoped, like the other maintenance checks: this answers "what is on the
-- disk", and the handler names only the books the caller may see.
SELECT media_files.id AS media_file_id,
       array_agg(DISTINCT media_file_paths.path ORDER BY media_file_paths.path)::text[] AS paths
FROM media_files
JOIN media_file_paths ON media_file_paths.media_file_id = media_files.id
GROUP BY media_files.id
HAVING count(DISTINCT left(media_file_paths.path,
                           length(media_file_paths.path)
                           - length(regexp_replace(media_file_paths.path, '^.*/', '')) - 1)) > 1
ORDER BY media_files.id;

-- name: ListGroupingMemberPlacement :many
-- Where each member of a book is filed, relative to one folder.
--
-- The question a scan must answer before a folder may re-derive a book: is this
-- the book's folder, or a folder that happens to share some of its bytes? One
-- payload is ONE media_files row however many directories hold it, so a
-- content-hash match alone cannot tell them apart. For example, a mislabeled
-- copy of The Phoenix and the Carpet inside Five Children and It' folder
-- made the two folders one book, and a full rescan let each folder rewrite it
-- in turn — the title of whichever sorted last, and both folders' files at
-- ordinal 0.
--
-- A prefix, not a parent: an audiobook's files can sit in disc subfolders. The
-- left()-compare rather than LIKE, as CountGroupingFilesOutsidePrefix does,
-- because LIKE would read a % or _ in a folder name as a wildcard.
--
-- current_path stands in for a file with no recorded paths — the same fallback
-- ListEditionFiles makes. The casts are for sqlc, which otherwise types a
-- boolean OR as interface{}.
SELECT media_files.id AS media_file_id, media_files.content_hash,
       (EXISTS (
            SELECT 1 FROM media_file_paths p
            WHERE p.media_file_id = media_files.id
              AND left(p.path, length(sqlc.arg(dir)::text) + 1) = sqlc.arg(dir)::text || '/'
        ) OR (
            NOT EXISTS (SELECT 1 FROM media_file_paths p WHERE p.media_file_id = media_files.id)
            AND left(media_files.current_path, length(sqlc.arg(dir)::text) + 1) = sqlc.arg(dir)::text || '/'
        ))::boolean AS filed_here,
       (EXISTS (
            SELECT 1 FROM media_file_paths p
            WHERE p.media_file_id = media_files.id
              AND left(p.path, length(sqlc.arg(dir)::text) + 1) <> sqlc.arg(dir)::text || '/'
        ) OR (
            NOT EXISTS (SELECT 1 FROM media_file_paths p WHERE p.media_file_id = media_files.id)
            AND left(media_files.current_path, length(sqlc.arg(dir)::text) + 1) <> sqlc.arg(dir)::text || '/'
        ))::boolean AS filed_elsewhere
FROM grouping_members
JOIN media_files ON media_files.id = grouping_members.media_file_id
WHERE grouping_members.grouping_id = sqlc.arg(grouping_id);

-- name: FindGroupingsSpanningLibraries :many
-- The consistency check for the denormalised editions.library_id. Every file
-- in an edition's grouping must resolve to that edition's library; anything
-- this returns is a bug, so it should return nothing.
SELECT DISTINCT book_groupings.edition_id
FROM book_groupings
JOIN editions ON editions.id = book_groupings.edition_id
JOIN grouping_members ON grouping_members.grouping_id = book_groupings.id
JOIN media_files ON media_files.id = grouping_members.media_file_id
JOIN root_folders ON root_folders.id = media_files.root_folder_id
WHERE root_folders.library_id <> editions.library_id;

-- name: ListEditionFiles :many
-- EVERY file in this book's grouping, for the file list on its page.
--
-- Deliberately not ListEditionTracks, and the difference is the role filter.
-- That query is the PLAYER's, and it is content-only because a bonus
-- interview or a publisher's sample must never land in the middle of chapter
-- 12. This one answers a different question — "what is actually in here?" —
-- and for that question the bonus interview is precisely what the reader
-- needs to see. Adding a flag to one query would have made the playback
-- sequence depend on a caller getting the flag right.
--
-- Same structural ACL as every other read: the library_access JOIN, not a
-- WHERE clause a handler can forget.
--
-- current_path in full rather than a basename. The DIRECTORY is the evidence
-- when the question is "did the engine group these correctly" — release_naming
-- and the grouping verdict are both about how files are filed — so trimming it
-- to a filename would remove the part being checked. Anyone who can read this
-- can already stream every one of these files.
-- `paths` is EVERY place this file is filed, not just current_path. One file
-- under four names is a real shape, and a page that showed a
-- Burroughs title above a L. M. Montgomery path — because current_path holds
-- whichever directory was scanned last — reads as a broken catalogue rather
-- than as a fact about the disk.
--
-- COALESCE, so a file whose paths have not been recorded yet still renders as
-- itself rather than as a null the client has to guess about.
SELECT sqlc.embed(media_files), grouping_members.ordinal, grouping_members.role,
       file_paths(media_files.id, media_files.current_path)::text[] AS paths
FROM editions
JOIN book_groupings ON book_groupings.edition_id = editions.id
JOIN grouping_members ON grouping_members.grouping_id = book_groupings.id
JOIN media_files ON media_files.id = grouping_members.media_file_id
JOIN library_access ON library_access.library_id = editions.library_id
                   AND library_access.user_id = sqlc.arg(user_id)
WHERE editions.id = sqlc.arg(edition_id)
ORDER BY grouping_members.ordinal;

-- name: RecordMediaFilePath :many
-- File this path against its content, and return EVERY path that content is at.
--
-- One statement rather than an upsert followed by a read, because the scan
-- does this per file and thousands of files is thousands of extra round trips.
--
-- The UNION is load-bearing and the pitfall is worth naming: a plain
-- `SELECT ... FROM media_file_paths` beside the CTE would run against the
-- statement's own snapshot and NOT see the row the CTE just inserted. So a
-- brand-new path would be missing from its own answer, and a file at two paths
-- would report one — which is exactly the case this table exists for. Reading
-- the CTE's own RETURNING and unioning it in is what makes the answer complete.
WITH upserted AS (
    INSERT INTO media_file_paths (media_file_id, root_folder_id, path)
    VALUES (sqlc.arg(media_file_id), sqlc.arg(root_folder_id), sqlc.arg(path))
    ON CONFLICT (media_file_id, path) DO UPDATE SET last_seen = now()
    RETURNING path
)
SELECT path FROM upserted
UNION
SELECT media_file_paths.path FROM media_file_paths
WHERE media_file_paths.media_file_id = sqlc.arg(media_file_id)
ORDER BY path;

-- name: CountGroupingsNeedingReview :one
-- How many groupings are outstanding, not how many fit on a page.
--
-- The nav badge summed the LENGTHS of the three review lists, and all three are
-- LIMIT 50 — so it read far more than was actually waiting, and no
-- amount of work could move it: clearing the visible fifty only pulls the next
-- fifty into the same cap. A backlog an operator cannot see the size of is one
-- they cannot plan around, and a number that does not fall when they work is
-- worse than no number.
--
-- Same predicate and same ACL as ListGroupingsNeedingReview, and they have to
-- stay that way: a count that disagreed with its own list would be a different
-- lie. So it joins what the list joins: a book with no primary work has no
-- card to show, and is not counted either.
SELECT count(*)::bigint AS total
FROM book_groupings
JOIN editions ON editions.id = book_groupings.edition_id
JOIN edition_works ON edition_works.edition_id = editions.id AND edition_works.ordinal = 0
JOIN library_access ON library_access.library_id = editions.library_id
                   AND library_access.user_id = sqlc.arg(user_id)
                   AND library_access.can_manage
WHERE book_groupings.status = 'needs_review';

-- name: RederiveBookGrouping :execrows
-- Re-decide a book that is ALREADY decided, reusing its rows.
--
-- The "already decided" short-circuit is the only thing stopping CreateWork
-- and CreateEdition running again, so a re-decision must stay inside it or
-- every full rescan would build a second copy of the library. This never
-- creates anything: the edition, the work and
-- the grouping row all stay, and only the DECISION is rewritten.
--
-- `WHERE book_groupings.decided_by = 'auto'` on the conflict path is the whole
-- safety property. A human who answered "not one book" — or confirmed one the
-- engine was unsure about — has made a decision that outranks any signal, and
-- re-deriving over it would put their own answer back in front of them next
-- scan. :execrows so the caller can tell "re-decided" from "left alone", which
-- are different things and worth counting separately.
INSERT INTO book_groupings (edition_id, status, confidence, signals, decided_by)
VALUES (sqlc.arg(edition_id), sqlc.arg(status), sqlc.narg(confidence),
        sqlc.arg(signals), 'auto')
ON CONFLICT (edition_id) DO UPDATE SET
    status = EXCLUDED.status,
    confidence = EXCLUDED.confidence,
    signals = EXCLUDED.signals,
    decided_at = now()
WHERE book_groupings.decided_by = 'auto';

-- name: ListRewrittenMediaFiles :many
-- Files rewritten IN PLACE: the same recording at the same path, under a new
-- content hash.
--
-- content_hash is a file's identity, and a retag changes it. A tagging tool
-- can retag a whole audiobook without changing a byte of audio or a file's
-- size; then every file in the folder hashes anew, no hash matches a book, and
-- the scan founds a SECOND book beside the first. The old rows keep their paths
-- and could never be seen again — files that look vanished, all still on disk.
--
-- A pair here is POSITIVE evidence, which is why acting on it is safe where
-- acting on the vanished sweep is not. An NFS mount that failed to come back
-- makes files unseen; it cannot make the same audio stream appear, seen by
-- this scan, at the path the unseen row was filed at. Both halves are needed:
--
--   - the AUDIO STREAM hash, which excludes the tags, says it is the same
--     recording. Two rips of one book filed side by side agree on it too, so
--     it cannot decide alone;
--   - the PATH says it is the same file. Different tags on the same audio in
--     two folders are two copies, and must stay two rows.
--
-- The old row must be unseen by this scan and the new one seen by it, so a
-- file still holding the old bytes at another of the row's paths keeps it alive.
SELECT old.id AS old_id, new.id AS new_id
FROM media_files old
JOIN file_fingerprints old_fp ON old_fp.media_file_id = old.id
                             AND old_fp.kind = 'audio_stream_sha256'
JOIN file_fingerprints new_fp ON new_fp.kind = 'audio_stream_sha256'
                             AND new_fp.value = old_fp.value
                             AND new_fp.media_file_id <> old.id
JOIN media_files new ON new.id = new_fp.media_file_id
WHERE old.root_folder_id = sqlc.arg(root_folder_id)
  AND new.root_folder_id = sqlc.arg(root_folder_id)
  AND old.last_seen < sqlc.arg(seen_since)::timestamptz
  AND new.last_seen >= sqlc.arg(seen_since)::timestamptz
  AND (old.current_path = new.current_path OR EXISTS (
        SELECT 1 FROM media_file_paths old_p
        JOIN media_file_paths new_p ON new_p.path = old_p.path
        WHERE old_p.media_file_id = old.id AND new_p.media_file_id = new.id))
ORDER BY old.id, new.id;

-- name: CarryGroupingMembership :exec
-- Puts the rewritten file where the file it replaces was: the same books, at
-- the same ordinal, in the same role. ON CONFLICT DO NOTHING because the new
-- row may already be a member — of the book a previous scan wrongly founded,
-- or of the very book, when only some of its files were rewritten.
INSERT INTO grouping_members (grouping_id, media_file_id, ordinal, role)
SELECT src.grouping_id, sqlc.arg(new_id), src.ordinal, src.role::text
FROM grouping_members src
WHERE src.media_file_id = sqlc.arg(old_id)
ON CONFLICT DO NOTHING;

-- name: DeleteMediaFile :exec
-- Only for a row a rewrite superseded (see ListRewrittenMediaFiles). Its bytes
-- are gone and its successor holds its place; fingerprints, paths and
-- memberships cascade. Nothing on disk is touched.
DELETE FROM media_files WHERE id = sqlc.arg(media_file_id);

-- name: ListBooksHoldingMediaFile :many
-- Every book one file belongs to, with what decides which of two survives a
-- merge: what people have attached to it, whether a person decided it or
-- corrected it, and its age.
SELECT book_groupings.id AS grouping_id, book_groupings.edition_id,
       (book_groupings.decided_by = 'human')::boolean AS decided_by_human,
       edition_hand_edited(book_groupings.edition_id)::boolean AS hand_edited,
       editions.created_at AS edition_created_at,
       (
         (SELECT count(*) FROM reading_positions WHERE reading_positions.edition_id = book_groupings.edition_id) +
         (SELECT count(*) FROM bookmarks         WHERE bookmarks.edition_id         = book_groupings.edition_id) +
         (SELECT count(*) FROM highlights        WHERE highlights.edition_id        = book_groupings.edition_id) +
         (SELECT count(*) FROM finished_records  WHERE finished_records.edition_id  = book_groupings.edition_id)
       )::bigint AS user_rows
FROM grouping_members
JOIN book_groupings ON book_groupings.id = grouping_members.grouping_id
JOIN editions ON editions.id = book_groupings.edition_id
WHERE grouping_members.media_file_id = sqlc.arg(media_file_id)
ORDER BY editions.created_at, book_groupings.id;

-- name: GroupingsHoldTheSameFiles :one
-- Whether two books are made of exactly the same files. The only shape in which
-- one of them is merely a copy of the other's record; any difference is a
-- question for contents_in_several_folders or the review queue, not a merge.
SELECT (
  NOT EXISTS (SELECT 1 FROM grouping_members a WHERE a.grouping_id = sqlc.arg(left_id)
              AND NOT EXISTS (SELECT 1 FROM grouping_members b
                              WHERE b.grouping_id = sqlc.arg(right_id) AND b.media_file_id = a.media_file_id))
  AND
  NOT EXISTS (SELECT 1 FROM grouping_members b WHERE b.grouping_id = sqlc.arg(right_id)
              AND NOT EXISTS (SELECT 1 FROM grouping_members a
                              WHERE a.grouping_id = sqlc.arg(left_id) AND a.media_file_id = b.media_file_id))
)::boolean AS same_files;

-- name: GroupingHandEdited :one
-- Whether the book behind a grouping carries a person's correction. Stage B
-- asks before an automatic merge picks which side to keep; see
-- edition_hand_edited for what counts.
SELECT edition_hand_edited(book_groupings.edition_id)::boolean AS hand_edited
FROM book_groupings
WHERE book_groupings.id = sqlc.arg(grouping_id);

-- name: ListEditionFiledDirs :many
-- The distinct directories this book's files currently sit in, with the root
-- folder each is under.
--
-- For re-deriving the title from the FOLDER without walking the disk. The
-- caller takes the longest common prefix of these and reads its leaf, which is
-- correct for both shapes on the shelf: a flat book yields its own folder, and
-- an audiobook in CD1/CD2 subfolders yields the folder above them, because that
-- is where the two diverge.
--
-- current_path, NOT media_file_paths, and that is the important choice. One
-- media_files row can be filed under four names, and a common
-- prefix taken across all of them would walk up past the book — a Burroughs
-- title and a L. M. Montgomery path share only /media. current_path is ONE
-- directory per file, which is the question being asked here: where does this
-- book sit now.
--
-- The root comes back so the caller can refuse an answer that escaped the
-- library: if the common prefix is the root itself, the files disagree about
-- which folder they are in and no folder name can be
-- trusted to name the book.
SELECT DISTINCT regexp_replace(media_files.current_path, '/[^/]+$', '') AS dir,
       COALESCE(root_folders.path, '') AS root
FROM book_groupings
JOIN grouping_members ON grouping_members.grouping_id = book_groupings.id
JOIN media_files ON media_files.id = grouping_members.media_file_id
LEFT JOIN root_folders ON root_folders.id = media_files.root_folder_id
WHERE book_groupings.edition_id = sqlc.arg(edition_id)
  AND media_files.current_path <> ''
  AND strpos(media_files.current_path, '/') > 0;

-- name: ForgetMediaFilePath :execrows
-- One path row for a payload that no longer lives there.
--
-- Written for the redundant-copy removal: the file has just been
-- unlinked from disk, so the row promising it is now a lie. Keyed on the exact
-- path rather than a prefix, because exactly one copy went and its siblings
-- under the same folder — a cover, a sidecar — are untouched.
DELETE FROM media_file_paths
WHERE media_file_id = (SELECT id FROM media_files WHERE content_hash = sqlc.arg(content_hash))
  AND path = sqlc.arg(path);

-- name: ListPathsUnseenSince :many
-- This root's path rows the scan in hand did not come across, each with every
-- path its payload is filed at.
--
-- A CANDIDATE LIST, NOT A VERDICT. A scan can pass over a file that is still on
-- disk — one still settling, one it could not read, a folder whose transaction
-- failed — so "unseen" only nominates a path, and the disk decides. all_paths
-- is across every root, because the one rule the caller holds is that a
-- payload's LAST path is never forgotten here: a file gone from everywhere is a
-- vanished book, which Forget answers with a person watching.
SELECT p.media_file_id,
       p.path,
       m.content_hash,
       m.current_path,
       file_paths(p.media_file_id, m.current_path)::text[] AS all_paths
FROM media_file_paths p
JOIN media_files m ON m.id = p.media_file_id
WHERE p.root_folder_id = sqlc.arg(root_folder_id)
  AND p.last_seen < sqlc.arg(seen_since)::timestamptz
ORDER BY p.media_file_id, p.path;

-- name: RepointCurrentPath :execrows
-- Move current_path off a copy that has been removed.
--
-- current_path is informational — nothing joins on it — but it
-- is what the catalogue SHOWS, and leaving it pointing at a file this scan
-- deleted would put a path on screen that does not exist. Only moved when it is
-- the removed copy: a current_path already naming the surviving file is right.
UPDATE media_files
SET current_path = sqlc.arg(keep)
WHERE content_hash = sqlc.arg(content_hash)
  AND current_path = sqlc.arg(gone);


-- name: ListFilesNoBookHolds :many
-- Files the catalogue knows that no book holds: a second copy of a book in a
-- format it already has, which the scan keeps out of the book, or a file left
-- over when a book was taken apart. They stay where the program that filed
-- them put them; Settings → Maintenance lists them for a person to look at.
SELECT media_files.id, media_files.current_path
FROM media_files
WHERE NOT EXISTS (
    SELECT 1 FROM grouping_members WHERE grouping_members.media_file_id = media_files.id
)
ORDER BY media_files.current_path;

-- name: FollowBooksIntoTheirLibrary :many
-- A book whose files have all moved under another library's folders, of the
-- book's own format, now belongs to that library: the edition follows them.
-- editions.library_id is what decides which library shows a book and who may
-- see it, and the walk records where a file is but never which library its
-- edition is in. A book whose files sit in two libraries, or that landed in a
-- library of the other format, is left where it is: the first is listed under
-- Maintenance and the second raises a misfiled card.
UPDATE editions SET library_id = moved.library_id
FROM (
    SELECT book_groupings.edition_id, min(root_folders.library_id::text)::uuid AS library_id
    FROM book_groupings
    JOIN grouping_members ON grouping_members.grouping_id = book_groupings.id
    JOIN media_files ON media_files.id = grouping_members.media_file_id
    JOIN root_folders ON root_folders.id = media_files.root_folder_id
    GROUP BY book_groupings.edition_id
    HAVING count(DISTINCT root_folders.library_id) = 1
) AS moved
JOIN libraries ON libraries.id = moved.library_id
WHERE editions.id = moved.edition_id
  AND editions.library_id <> moved.library_id
  AND libraries.format = editions.format
RETURNING editions.id;
