-- name: ProposeReconciliation :one
-- Raise-once, update-in-place, safe to call on every scan. The partial unique
-- index on (left_id, right_id) WHERE resolved_at IS NULL is what makes that
-- true: the first pass raises, later passes refresh the same row, and a pair a
-- human already ruled on does not come back.
--
-- LEAST/GREATEST rather than trusting the caller to order the pair. The CHECK
-- constraint would catch a mis-ordered call, but catching it is worse than
-- making it unrepresentable: an unordered pair proposed from both sides slips
-- past the open-unique index as two rows asking the same question backwards.
INSERT INTO grouping_reconciliations (left_id, right_id, proposed, confidence, evidence)
VALUES (LEAST(sqlc.arg(grouping_a)::uuid, sqlc.arg(grouping_b)::uuid),
        GREATEST(sqlc.arg(grouping_a)::uuid, sqlc.arg(grouping_b)::uuid),
        sqlc.arg(proposed), sqlc.narg(confidence), sqlc.arg(evidence))
ON CONFLICT (left_id, right_id) WHERE resolved_at IS NULL
DO UPDATE SET
    proposed   = EXCLUDED.proposed,
    confidence = EXCLUDED.confidence,
    evidence   = EXCLUDED.evidence,
    raised_at  = now()
RETURNING *;

-- name: WithdrawReconciliation :execrows
-- The engine takes back a question it no longer asks.
--
-- A rescan that now judges a pair `distinct` writes nothing new, and without
-- this the card it raised under an older rule stays open for ever: most pair cards
-- were pairs paired by a close stated runtime alone,
-- raised under an older rule. Nothing but a person's
-- click could ever close them, and a click would record a judgement nobody was
-- asked for.
--
-- Resolved as 'distinct' by 'auto', because that is what the engine concluded.
-- Only OPEN rows: a pair a person already ruled on is theirs, and this never
-- rewrites it. LEAST/GREATEST for the same reason ProposeReconciliation uses
-- them, so a caller cannot name the pair the wrong way round.
UPDATE grouping_reconciliations
SET resolved_as = 'distinct',
    resolved_by = 'auto',
    resolved_at = now()
WHERE left_id  = LEAST(sqlc.arg(grouping_a)::uuid, sqlc.arg(grouping_b)::uuid)
  AND right_id = GREATEST(sqlc.arg(grouping_a)::uuid, sqlc.arg(grouping_b)::uuid)
  AND resolved_at IS NULL;

-- name: ResolveReconciliation :one
-- `AND resolved_at IS NULL` makes this idempotent: a second resolve returns no
-- row rather than overwriting the first decision and its timestamp. Callers
-- read pgx.ErrNoRows here as "already settled", not as failure.
--
-- resolved_by_user_id stays NULL for resolved_by = 'auto'. The three resolution
-- columns move together or not at all, enforced by
-- grouping_reconciliations_resolution_complete.
UPDATE grouping_reconciliations
SET resolved_as         = sqlc.arg(resolved_as),
    resolved_by         = sqlc.arg(resolved_by),
    resolved_by_user_id = sqlc.narg(resolved_by_user_id),
    resolved_at         = now()
WHERE id = sqlc.arg(id)
  AND resolved_at IS NULL
RETURNING *;

-- name: GetReconciliation :one
SELECT * FROM grouping_reconciliations WHERE id = sqlc.arg(id);

-- name: ListReconciliationsNeedingReview :many
-- The Stage B queue. Scoped to libraries the caller can MANAGE, on BOTH sides
-- of the pair — resolving one of these merges or splits books, so being able to
-- manage only half the question is not enough to answer it.
--
-- The two library_access joins are also the consistency check: a pair whose
-- sides live in different libraries is a bug (an audiobook grouping should
-- never be proposed as `same` as an ebook one), and it surfaces here as a row
-- nobody can see rather than as a merge nobody intended.
--
-- Titles are resolved in SQL so the queue renders without a second round-trip
-- per row, and through edition_works at ordinal 0 so a collection contributes
-- one title rather than one per contained work.
--
-- THE LIBRARY OF EACH SIDE RIDES ALONG, and it is not decoration. A scan
-- withdraws a stale card only for groupings THAT SCAN SAW, so "which library
-- do I scan to make this card go away?" is a question the
-- card has to be able to answer. It is also how a cross-format pair reads as
-- what it is — Audiobooks beside Books rather than two identical-looking titles.
-- Joined rather than derived in Go, for the same round-trip reason the titles are.
SELECT sqlc.embed(grouping_reconciliations),
       le.id AS left_edition_id,
       COALESCE(le.title, lw.title)::text AS left_title,
       le.library_id AS left_library_id,
       ll.name AS left_library_name,
       re.id AS right_edition_id,
       COALESCE(re.title, rw.title)::text AS right_title,
       re.library_id AS right_library_id,
       rl.name AS right_library_name
FROM grouping_reconciliations
JOIN book_groupings lg ON lg.id = grouping_reconciliations.left_id
JOIN book_groupings rg ON rg.id = grouping_reconciliations.right_id
JOIN editions le ON le.id = lg.edition_id
JOIN editions re ON re.id = rg.edition_id
JOIN libraries ll ON ll.id = le.library_id
JOIN libraries rl ON rl.id = re.library_id
JOIN edition_works lew ON lew.edition_id = le.id AND lew.ordinal = 0
JOIN works lw ON lw.id = lew.work_id
JOIN edition_works rew ON rew.edition_id = re.id AND rew.ordinal = 0
JOIN works rw ON rw.id = rew.work_id
JOIN library_access lacc ON lacc.library_id = le.library_id
                        AND lacc.user_id = sqlc.arg(user_id)
                        AND lacc.can_manage
JOIN library_access racc ON racc.library_id = re.library_id
                        AND racc.user_id = sqlc.arg(user_id)
                        AND racc.can_manage
WHERE grouping_reconciliations.resolved_at IS NULL
-- Least certain first, matching ListGroupingsNeedingReview. One ordering across
-- both queues beats two defensible-but-different ones in the same UI.
ORDER BY grouping_reconciliations.confidence NULLS FIRST,
         grouping_reconciliations.raised_at DESC
LIMIT sqlc.arg(page_limit) OFFSET sqlc.arg(page_offset);

-- name: CountReconciliationsNeedingReview :one
-- How many questions ListReconciliationsNeedingReview has, over the same
-- joins: a side with no primary work has no title to show, so its pair is
-- neither listed nor counted.
SELECT count(*)::bigint AS total
FROM grouping_reconciliations
JOIN book_groupings lg ON lg.id = grouping_reconciliations.left_id
JOIN book_groupings rg ON rg.id = grouping_reconciliations.right_id
JOIN editions le ON le.id = lg.edition_id
JOIN editions re ON re.id = rg.edition_id
JOIN edition_works lew ON lew.edition_id = le.id AND lew.ordinal = 0
JOIN edition_works rew ON rew.edition_id = re.id AND rew.ordinal = 0
JOIN library_access lacc ON lacc.library_id = le.library_id
                        AND lacc.user_id = sqlc.arg(user_id)
                        AND lacc.can_manage
JOIN library_access racc ON racc.library_id = re.library_id
                        AND racc.user_id = sqlc.arg(user_id)
                        AND racc.can_manage
WHERE grouping_reconciliations.resolved_at IS NULL;

-- name: ListReconciliationsSpanningLibraries :many
-- Consistency check, the pair-level counterpart to
-- FindGroupingsSpanningLibraries. A reconciliation whose two sides sit in
-- different libraries means something proposed an audiobook and an ebook as the
-- same FILE grouping, which is a category error: cross-format identity is a
-- works/editions relationship, never a grouping one.
--
-- Unscoped: this answers "is the engine broken", not "what may this user see".
-- The edition ids ride along so the catalogue checks can name both books;
-- whether the caller may see those names is ListEditionSummariesForUser's call.
--
-- Stage B sees across root folders so that an ebook and an audiobook of one
-- book ARE paired, and `Reconcile` calls a cross-format pair RelationVariant by
-- construction. Counting every pair whose sides sit in different libraries
-- would report that feature working as a fault.
--
-- The error is not that the two sides are in different libraries. It is a pair
-- claiming they are ONE FILE GROUPING, which is what `same` and `part_of` mean.
-- An ebook and an audiobook ARE one work and two editions, so
-- `variant` across libraries is correct, and `distinct` is a question answered
-- no. Neither belongs on an integrity report.
--
-- COALESCE(resolved_as, proposed) is "what this pair claims RIGHT NOW": the
-- answer where one has been given, the proposal where it is still open. Both
-- matter and for different reasons — an open `same` can still be confirmed and
-- would then absorb one edition's files into the other and remove it, while a
-- resolved `same` is damage already done.
--
-- `Reconcile` cannot produce a cross-format `same` at all, so this check is a
-- REGRESSION GUARD rather than a backlog, and it reads
-- zero on a healthy instance — which is the only way a health signal is worth
-- putting on a page.
--
-- `settled` says which of the two a row is, so the tab can give each its own
-- sentence instead of reporting a live risk and a past mistake in one voice.
SELECT grouping_reconciliations.id, le.library_id AS left_library_id,
       re.library_id AS right_library_id,
       le.id AS left_edition_id, re.id AS right_edition_id,
       (grouping_reconciliations.resolved_at IS NOT NULL)::boolean AS settled
FROM grouping_reconciliations
JOIN book_groupings lg ON lg.id = grouping_reconciliations.left_id
JOIN book_groupings rg ON rg.id = grouping_reconciliations.right_id
JOIN editions le ON le.id = lg.edition_id
JOIN editions re ON re.id = rg.edition_id
WHERE le.library_id <> re.library_id
  AND COALESCE(grouping_reconciliations.resolved_as,
               grouping_reconciliations.proposed) IN ('same', 'part_of');

-- name: ListGroupingsForContentHash :many
-- Has this file already been decided into a book — and into which books?
--
-- EVERY BOOK, not one. One payload is one media_files row however
-- many folders hold it, so a byte-identical copy filed as a book of its own
-- makes the file a member of two books. This was `LIMIT 1` with no order, and
-- whichever book Postgres happened to return decided the folder: a folder
-- whose files all belonged to one book read as "two different books" when
-- one file also belonged to a copy elsewhere, and the folder was left out of
-- the catalogue behind a card nobody could answer. existingGrouping now sees
-- every holder and takes the one holding all of the folder's files.
--
-- Oldest decision first, then id, so every caller reads them in one order.
--
-- The idempotency check the whole subsystem rests on. A grouping is decided
-- once and persisted, never re-derived, so a rescan must find the existing
-- decision rather than manufacture a second one. Keyed on content_hash because
-- that is the file's identity — a rename or a move re-hashes to the same value
-- and lands here.
--
-- The TITLE comes back too, and only so that a failure can name a book.
--
-- When two files in one directory resolve to two different groupings the scan
-- refuses the directory — correctly, because the engine cannot tell which book
-- it is looking at and guessing would be worse. But it reported that refusal as
-- two UUIDs, which is a fact about the database rather than about the library,
-- and left the operator with nothing to act on.
--
-- LEFT JOIN, and this is the load-bearing part: this query is the idempotency
-- check the whole subsystem rests on. An INNER JOIN here would drop the row
-- whenever a title could not be resolved, `existingGrouping` would report the
-- book as unknown, and the scan would manufacture a SECOND copy of it. A
-- missing title must cost a nice error message and
-- nothing else.
SELECT sqlc.embed(book_groupings), grouping_members.role, grouping_members.ordinal,
       COALESCE(editions.title, works.title, '')::text AS title
FROM grouping_members
JOIN media_files ON media_files.id = grouping_members.media_file_id
JOIN book_groupings ON book_groupings.id = grouping_members.grouping_id
LEFT JOIN editions ON editions.id = book_groupings.edition_id
LEFT JOIN edition_works ON edition_works.edition_id = editions.id AND edition_works.ordinal = 0
LEFT JOIN works ON works.id = edition_works.work_id
WHERE media_files.content_hash = sqlc.arg(content_hash)
ORDER BY book_groupings.decided_at, book_groupings.id;

-- name: MaxGroupingOrdinal :one
-- The last ordinal in use, so absorbed members append rather than collide.
SELECT COALESCE(max(ordinal), -1)::integer AS max_ordinal
FROM grouping_members WHERE grouping_id = sqlc.arg(grouping_id);

-- name: AbsorbGroupingMembers :exec
-- Move one grouping's members onto another.
--
-- INSERT ... SELECT with ON CONFLICT DO NOTHING rather than an UPDATE, and the
-- conflict clause is load-bearing: when two directories hold byte-identical
-- files they share ONE media_files row, so the same file is already a member of
-- both groupings and an UPDATE would violate the primary key. Lilliput and
-- Sylvie and Bruno are that shape.
-- The source is ALIASED because it is the same table as the insert target, and
-- an unqualified grouping_id would be ambiguous between the two.
-- The ROLE is optional, and the two callers want opposite things.
--
-- A `same` merge forces 'duplicate': every file of the losing grouping is a
-- second copy of something the survivor already holds, whatever it was called
-- before.
--
-- A `part_of` merge must PRESERVE it, and forcing 'content' there was a bug. An
-- ebook's MOBI is filed 'alternate_format' — the same book in a wrapper nothing
-- can render — and a merge that promoted it to content gave the book two files
-- claiming to be the copy you read. NULL keeps what the source said.
INSERT INTO grouping_members (grouping_id, media_file_id, ordinal, role)
SELECT sqlc.arg(target_id), src.media_file_id,
       src.ordinal + sqlc.arg(ordinal_offset)::integer,
       -- ALIASED and CAST, both required. sqlc parses the select list of an
       -- INSERT ... SELECT and refuses a target it cannot name
       -- ("*ast.ResTarget has nil name"), and the ::text is what gives the
       -- nullable parameter a type to infer from inside COALESCE.
       COALESCE(sqlc.narg(role)::text, src.role) AS role
FROM grouping_members AS src
WHERE src.grouping_id = sqlc.arg(source_id)
ON CONFLICT (grouping_id, media_file_id) DO NOTHING;

-- name: CountUserDataForEdition :one
-- Everything a person would lose if this edition were deleted.
--
-- Checked BEFORE any merge removes an edition. Eight tables cascade off
-- editions, five of them per-user: positions, bookmarks, highlights,
-- finished history and did-not-finish. A merge is a cataloguing decision and must never silently
-- take somebody's place in a book with it.
-- Every column is TABLE-QUALIFIED. Four sibling scalar subqueries each expose
-- an `edition_id`, and sqlc resolves them in one scope rather than separately,
-- so the bare name is ambiguous no matter what the placeholder is called.
-- Renaming the parameter does not help; qualifying does.
SELECT (
    (SELECT count(*) FROM reading_positions WHERE reading_positions.edition_id = sqlc.arg(subject)) +
    (SELECT count(*) FROM bookmarks         WHERE bookmarks.edition_id         = sqlc.arg(subject)) +
    (SELECT count(*) FROM highlights        WHERE highlights.edition_id        = sqlc.arg(subject)) +
    (SELECT count(*) FROM finished_records  WHERE finished_records.edition_id  = sqlc.arg(subject)) +
    -- Did-not-finish is a reader's verdict on the book, and a book
    -- marked so with no place kept in it was otherwise counted as nobody's.
    (SELECT count(*) FROM reading_dnf       WHERE reading_dnf.edition_id       = sqlc.arg(subject))
)::bigint AS user_rows;

-- name: DeleteEdition :exec
-- Removes the edition and, by cascade, its grouping, members and work links.
-- Only ever called after CountUserDataForEdition returns zero.
DELETE FROM editions WHERE id = sqlc.arg(edition_id);

-- name: RepointEditionWork :exec
-- Move an edition's work link onto a different work.
--
-- The `variant` resolution: two genuinely different recordings of one book stay
-- as two editions and stop being two works. The GraphicAudio The Monster Men is a
-- full-cast dramatisation, not a duplicate of the standard reading, and a
-- reader wants both offered under one title.
UPDATE edition_works
SET work_id = sqlc.arg(work_id)
WHERE edition_id = sqlc.arg(edition_id) AND ordinal = 0;

-- name: DeleteOrphanedWork :exec
-- Drops a work no edition points at any more, which is what a `variant` merge
-- leaves behind. Guarded by the NOT EXISTS rather than by the caller's
-- bookkeeping, so a work that gained an edition in between is never removed.
DELETE FROM works
WHERE id = sqlc.arg(work_id)
  AND NOT EXISTS (SELECT 1 FROM edition_works WHERE work_id = works.id);

-- name: GetEditionForGrouping :one
SELECT sqlc.embed(editions), book_groupings.id AS grouping_id
FROM book_groupings
JOIN editions ON editions.id = book_groupings.edition_id
WHERE book_groupings.id = sqlc.arg(grouping_id);

-- name: GetPrimaryWorkForEdition :one
SELECT work_id FROM edition_works
WHERE edition_id = sqlc.arg(edition_id) AND ordinal = 0;

-- name: ListCrossFormatCandidates :many
-- Every already-ingested grouping of the OTHER format whose primary work
-- normalises to one of these titles, holds one of these identifiers, or has an
-- open card with one of these groupings.
--
-- Stage B reconciles the directories ONE RUN walked, and a run is scoped to a
-- single root folder whose format is audiobook or ebook. So an audiobook and
-- an ebook of one book are never in the same subject set, and the pair that
-- would link them as editions of one work is not unlikely — it is unreachable.
-- This is what the run cannot see.
--
-- TWO KEYS, EITHER OF WHICH IS ENOUGH.
--
-- `sort_title` is already `grouping.NormalizeTitle(title)` — written by
-- ingest.titleFor and therefore the same key CandidatePairs buckets on.
-- Matching on it in SQL rather than loading the library and normalising in Go
-- keeps this an indexed lookup on the titles this run actually produced,
-- instead of a scan whose cost grows with the shelf.
--
-- But a title is also the weakest thing that can pair two books, and some
-- pairs are filed under names that do not normalise
-- together at all: `下 - The Time Machine`, `1, part 3 - A Princess of Mars`,
-- `The Gods of Mars: Book Two of Barsoom`. So an identifier is the
-- second key: two works sharing an ISBN or an ASIN are the same book whatever
-- they are called, and that is STRONGER evidence than the title match already
-- being acted on.
--
-- FROM edition_identifiers, and that is a correction rather than a choice.
-- The column this query returned before asked work_identifiers, which a scan
-- NEVER writes: ingest records what it read from a book's files per EDITION
-- (see the AddEditionIdentifier call), and work_identifiers holds only the
-- provider links the catalogue pass writes at its own scheme. So the old
-- identifiers column could only ever come back empty for a scanned book,
-- which is the likeliest reason nothing ever missed it.
--
-- Matched by value across the three schemes rather than as scheme/value pairs,
-- because an ISBN-13 is not reused as an ASIN and the join stays a simple
-- `= ANY`. The length floor is the guard that makes that safe: every ISBN-10
-- and ASIN is 10 characters and every ISBN-13 is 13, so a junk row carrying
-- something short cannot pair two unrelated books. It is a floor, not a
-- classifier — the scheme column below is what says which kind a value is.
--
-- AND THE COLLISION IS THE SIGNAL. edition_identifiers is UNIQUE on
-- (scheme, value), so the audiobook and the ebook of one book can never both
-- hold its ISBN: whichever was scanned first owns the row and the other gets a
-- scan alert. That is why this asks for the
-- OTHER format's rows using the identifiers THIS RUN read from its files,
-- rather than looking for two works that share a stored value — which the
-- schema forbids and no shelf could ever satisfy.
--
-- The author comes back as the work's own credits rather than from the folder
-- path. Those are the tree's answer — the filed author wins unless a sidecar
-- agrees with it — and grouping.SamePerson absorbs the spelling difference
-- when a sidecar does. A row with a wrongly credited author simply fails to
-- match and gets a review card, which is the safe direction.
SELECT book_groupings.id AS grouping_id,
       editions.id       AS edition_id,
       editions.format,
       works.id          AS work_id,
       works.title,
       works.sort_title,
       COALESCE(
           (SELECT array_agg(people.name ORDER BY people.name)
              FROM work_contributors
              JOIN people ON people.id = work_contributors.person_id
             WHERE work_contributors.work_id = works.id
               AND work_contributors.role = 'author'),
           '{}'
       )::text[] AS authors,
       -- ONE SLOT EACH, picked BY SCHEME rather than by the shape of the
       -- value. grouping.Identity carries a single ASIN and a single ISBN and
       -- compares them slot for slot, and the earlier pass left them empty
       -- here because filling them from a flat list would have meant a third
       -- copy of the rule scanner.asISBN already owns. It does not: the
       -- database recorded which kind each value is when it stored it, so the
       -- answer is a column, not a classifier.
       COALESCE(
           (SELECT edition_identifiers.value FROM edition_identifiers
             WHERE edition_identifiers.edition_id = editions.id
               AND edition_identifiers.scheme = 'asin'
             ORDER BY edition_identifiers.value LIMIT 1),
           ''
       )::text AS asin,
       -- isbn13 before isbn10 (scheme DESC sorts it that way), because the
       -- 13-digit form is what a modern sidecar and every provider state, so
       -- preferring it is what makes two sides most likely to agree. Two
       -- editions holding different forms of one ISBN still fail to match —
       -- Identity has one slot and no check-digit conversion — which is a
       -- known limit of that struct rather than of this query.
       COALESCE(
           (SELECT edition_identifiers.value FROM edition_identifiers
             WHERE edition_identifiers.edition_id = editions.id
               AND edition_identifiers.scheme IN ('isbn13', 'isbn10')
             ORDER BY edition_identifiers.scheme DESC, edition_identifiers.value LIMIT 1),
           ''
       )::text AS isbn,
       -- EVERY identifier as well as the two slots, upper-cased, because the
       -- slots alone are not enough to keep a pair this query found.
       --
       -- The scan side fills Identity.ASIN and Identity.ISBN straight from the
       -- sidecar FIELD NAME, while ingest files the value by its shape — so an
       -- ISBN-10 sitting in an asin field is Identity.ASIN on one side and
       -- scheme isbn10 here. Identity compares slot for slot, so those two
       -- would share nothing, Reconcile would answer distinct, and the pair
       -- would be found and then thrown away. The caller uses this set to put
       -- the value in the slot the run already holds it in.
       COALESCE(
           (SELECT array_agg(upper(edition_identifiers.value))
              FROM edition_identifiers
             WHERE edition_identifiers.edition_id = editions.id
               AND edition_identifiers.scheme IN ('isbn13', 'isbn10', 'asin')),
           '{}'
       )::text[] AS identifiers,
       -- THE THIRD WAY IN: this run's groupings an OPEN card pairs this
       -- one with. A card raised under an older rule may join two books that
       -- no longer share a title or an identifier — C. J. Cutcliffe Hyne's Desperate
       -- Measures, once read by its series tag as "Ralph 124C 41+", against
       -- H. Rider Haggard's Ralph 124C 41+ — and then neither key ever brings the pair
       -- back, so it is never asked again and never withdrawn. Asked again
       -- here, by today's rules, it stays open only if the engine still asks.
       COALESCE(
           (SELECT array_agg(CASE WHEN gr.left_id = book_groupings.id THEN gr.right_id ELSE gr.left_id END)
              FROM grouping_reconciliations gr
             WHERE gr.resolved_at IS NULL
               AND ((gr.left_id = book_groupings.id AND gr.right_id = ANY (sqlc.arg(grouping_ids)::uuid[]))
                 OR (gr.right_id = book_groupings.id AND gr.left_id = ANY (sqlc.arg(grouping_ids)::uuid[])))),
           '{}'
       )::uuid[] AS open_with
FROM book_groupings
JOIN editions ON editions.id = book_groupings.edition_id
JOIN edition_works ON edition_works.edition_id = editions.id AND edition_works.ordinal = 0
JOIN works ON works.id = edition_works.work_id
WHERE editions.format <> sqlc.arg(format)::text
  AND (works.sort_title = ANY (sqlc.arg(sort_titles)::text[])
       OR EXISTS (SELECT 1 FROM edition_identifiers
                   WHERE edition_identifiers.edition_id = editions.id
                     AND edition_identifiers.scheme IN ('isbn13', 'isbn10', 'asin')
                     AND length(edition_identifiers.value) >= 10
                     AND upper(edition_identifiers.value) = ANY (sqlc.arg(identifiers)::text[]))
       OR EXISTS (SELECT 1 FROM grouping_reconciliations gr
                   WHERE gr.resolved_at IS NULL
                     AND ((gr.left_id = book_groupings.id AND gr.right_id = ANY (sqlc.arg(grouping_ids)::uuid[]))
                       OR (gr.right_id = book_groupings.id AND gr.left_id = ANY (sqlc.arg(grouping_ids)::uuid[])))));

-- name: CarryWorkFieldsToSurvivor :execrows
-- Move what the losing work knows onto the surviving one before it is dropped.
--
-- WHY THIS EXISTS. linkAsVariant keeps one work, repoints the other edition
-- onto it and deletes the orphan — and which side survives comes from
-- keepForAutoMerge, which answers row.LeftID unless exactly one side carries a
-- human correction. left_id is LEAST() over two UUIDs. So the survivor is
-- effectively chosen at random, and with it the subtitle, description, language
-- and publication date the catalogue then shows. The title is the one field
-- that does not matter: the pair paired BECAUSE the titles normalise the same.
-- Everything else does. An EPUB's OPF states a blurb, a language and often a
-- full date where an audiobook directory states none, so a coin flip loses the
-- better record about half the time — and a rescan links many books at
-- once.
--
-- Rather than choosing a better survivor, this makes the choice STOP MATTERING,
-- which is the more durable shape: whichever row survives ends up holding the
-- best of both.
--
-- THE RULE, and it is stated once here rather than copied per column because
-- that is how two of four copies come to differ. A field is carried when:
--
--   1. field_write_allowed says the losing side's source may write it, which
--      is what refuses a LOCKED field — a person who cleared or set a blurb by
--      hand is not overruled by a merge — and refuses a value whose source
--      ranks below what the survivor already has; AND
--   2. the survivor has nothing there, OR the losing side's source STRICTLY
--      outranks the survivor's.
--
-- The second half is what (1) alone does not give. field_write_allowed permits
-- an EQUAL rank, deliberately, so a source can restate its own answer — but
-- between two filetag values there is nothing to choose, and letting the loser
-- win would put the coin flip back where it was. Strictly-better only.
--
-- A field nothing claimed reads as 'derived', which source_rank puts last, so
-- an unclaimed value can fill a hole but never displace a claimed one.
WITH prov AS (
    SELECT field_provenance.entity_id,
           COALESCE(max(field_provenance.source_kind) FILTER (WHERE field_provenance.field_name = 'subtitle'), 'derived') AS subtitle_kind,
           COALESCE(max(field_provenance.source_ref)  FILTER (WHERE field_provenance.field_name = 'subtitle'), '')        AS subtitle_ref,
           COALESCE(max(field_provenance.source_kind) FILTER (WHERE field_provenance.field_name = 'description'), 'derived') AS description_kind,
           COALESCE(max(field_provenance.source_ref)  FILTER (WHERE field_provenance.field_name = 'description'), '')        AS description_ref,
           COALESCE(max(field_provenance.source_kind) FILTER (WHERE field_provenance.field_name = 'language'), 'derived') AS language_kind,
           COALESCE(max(field_provenance.source_ref)  FILTER (WHERE field_provenance.field_name = 'language'), '')        AS language_ref,
           COALESCE(max(field_provenance.source_kind) FILTER (WHERE field_provenance.field_name = 'original_publication_date'), 'derived') AS date_kind,
           COALESCE(max(field_provenance.source_ref)  FILTER (WHERE field_provenance.field_name = 'original_publication_date'), '')        AS date_ref
    FROM field_provenance
    WHERE field_provenance.entity_kind = 'work'
      AND field_provenance.entity_id IN (sqlc.arg(keep_work), sqlc.arg(from_work))
    GROUP BY field_provenance.entity_id
),
-- LEFT JOINed and coalesced, because a work with no provenance rows at all has
-- no row in prov — the commonest case for a value no writer stamped.
sides AS (
    SELECT loser.subtitle, loser.description, loser.language, loser.original_publication_date,
           COALESCE(lp.subtitle_kind, 'derived')    AS l_subtitle_kind,
           COALESCE(lp.subtitle_ref, '')            AS l_subtitle_ref,
           COALESCE(lp.description_kind, 'derived') AS l_description_kind,
           COALESCE(lp.description_ref, '')         AS l_description_ref,
           COALESCE(lp.language_kind, 'derived')    AS l_language_kind,
           COALESCE(lp.language_ref, '')            AS l_language_ref,
           COALESCE(lp.date_kind, 'derived')        AS l_date_kind,
           COALESCE(lp.date_ref, '')                AS l_date_ref,
           COALESCE(kp.subtitle_kind, 'derived')    AS k_subtitle_kind,
           COALESCE(kp.subtitle_ref, '')            AS k_subtitle_ref,
           COALESCE(kp.description_kind, 'derived') AS k_description_kind,
           COALESCE(kp.description_ref, '')         AS k_description_ref,
           COALESCE(kp.language_kind, 'derived')    AS k_language_kind,
           COALESCE(kp.language_ref, '')            AS k_language_ref,
           COALESCE(kp.date_kind, 'derived')        AS k_date_kind,
           COALESCE(kp.date_ref, '')                AS k_date_ref
    FROM works AS loser
    LEFT JOIN prov lp ON lp.entity_id = loser.id
    LEFT JOIN prov kp ON kp.entity_id = sqlc.arg(keep_work)
    WHERE loser.id = sqlc.arg(from_work)
)
UPDATE works AS keep SET
    subtitle = CASE
        WHEN sides.subtitle IS NOT NULL
         AND field_write_allowed('work', keep.id, 'subtitle', sides.l_subtitle_kind, sides.l_subtitle_ref)
         AND (keep.subtitle IS NULL
              OR source_rank('subtitle', sides.l_subtitle_kind, sides.l_subtitle_ref)
                 < source_rank('subtitle', sides.k_subtitle_kind, sides.k_subtitle_ref))
        THEN sides.subtitle ELSE keep.subtitle END,
    description = CASE
        WHEN sides.description IS NOT NULL
         AND field_write_allowed('work', keep.id, 'description', sides.l_description_kind, sides.l_description_ref)
         AND (keep.description IS NULL
              OR source_rank('description', sides.l_description_kind, sides.l_description_ref)
                 < source_rank('description', sides.k_description_kind, sides.k_description_ref))
        THEN sides.description ELSE keep.description END,
    language = CASE
        WHEN sides.language IS NOT NULL
         AND field_write_allowed('work', keep.id, 'language', sides.l_language_kind, sides.l_language_ref)
         AND (keep.language IS NULL
              OR source_rank('language', sides.l_language_kind, sides.l_language_ref)
                 < source_rank('language', sides.k_language_kind, sides.k_language_ref))
        THEN sides.language ELSE keep.language END,
    original_publication_date = CASE
        WHEN sides.original_publication_date IS NOT NULL
         AND field_write_allowed('work', keep.id, 'original_publication_date', sides.l_date_kind, sides.l_date_ref)
         AND (keep.original_publication_date IS NULL
              OR source_rank('original_publication_date', sides.l_date_kind, sides.l_date_ref)
                 < source_rank('original_publication_date', sides.k_date_kind, sides.k_date_ref))
        THEN sides.original_publication_date ELSE keep.original_publication_date END,
    updated_at = now()
FROM sides
WHERE keep.id = sqlc.arg(keep_work);

-- name: CarryWorkProvenanceToSurvivor :exec
-- The stamps that go with the values above.
--
-- A carried blurb whose provenance stayed behind is worse than no blurb: the
-- edit dialog would call it "from the scan", and the next pass by the source
-- that actually wrote it would be refused for ranking below a 'derived' row
-- that is a lie. So the loser's stamp comes too, for the fields the survivor
-- has no stamp of its own on.
--
-- ON CONFLICT DO NOTHING rather than overwriting: if the survivor already has
-- a stamp for a field, either it kept its own value (so its own stamp is
-- right) or the UPDATE above only replaced it because the loser's source
-- outranked it — and in that second case the stamp is wrong, which the caller
-- fixes by stamping the field itself. Carrying it here would be guessing.
INSERT INTO field_provenance (entity_kind, entity_id, field_name, source_kind, source_ref, locked)
SELECT 'work', sqlc.arg(keep_work), field_provenance.field_name,
       field_provenance.source_kind, field_provenance.source_ref, false
FROM field_provenance
WHERE field_provenance.entity_kind = 'work'
  AND field_provenance.entity_id = sqlc.arg(from_work)
  AND field_provenance.field_name IN ('subtitle', 'description', 'language', 'original_publication_date')
ON CONFLICT (entity_kind, entity_id, field_name) DO NOTHING;

-- name: ListOpenReconciliationsAmong :many
-- Every open card whose BOTH groupings are in the given set — the sweep that
-- closes a question the engine has stopped asking at all.
--
-- WithdrawReconciliation already closes a pair a rescan judges `distinct`. It
-- cannot close a pair the rescan never reaches: once two books share no title,
-- identifier, runtime or first-file hash, CandidatePairs never offers them
-- again, Reconcile is never called, and the card stays open for ever with
-- evidence describing files that are no longer there. A library
-- can hold one — "Rilla of Ingleside" against "Sylvie and Bruno", proposed `same` at confidence 1.0 on "2 vs 1" files, when each
-- grouping holds exactly one file and no two files on disk match.
--
-- BOTH sides, not either. A scan knows what it looked at; a pair with one side
-- in another root, or in a folder this run did not walk, is a question this
-- run was never in a position to ask, and closing it would be closing someone
-- else's card.
SELECT id, left_id, right_id
FROM grouping_reconciliations
WHERE resolved_at IS NULL
  AND left_id  = ANY(sqlc.arg(grouping_ids)::uuid[])
  AND right_id = ANY(sqlc.arg(grouping_ids)::uuid[]);

-- name: ListEditionFilesForDelete :many
-- Every file of one edition, every path it is filed at, and whether another
-- book also holds it — what "delete this edition" would remove.
--
-- A file another book holds stays on disk: its bytes are that book's too, and
-- deleting this edition is not a decision about the other one. paths falls back
-- to current_path for a row the path table never recorded.
SELECT media_files.id AS media_file_id,
       media_files.content_hash,
       media_files.size_bytes,
       file_paths(media_files.id, media_files.current_path)::text[] AS paths,
       EXISTS (SELECT 1
                 FROM grouping_members other
                 JOIN book_groupings other_book ON other_book.id = other.grouping_id
                WHERE other.media_file_id = media_files.id
                  AND other_book.edition_id <> sqlc.arg(edition_id))::boolean AS held_elsewhere
FROM book_groupings
JOIN grouping_members ON grouping_members.grouping_id = book_groupings.id
JOIN media_files ON media_files.id = grouping_members.media_file_id
WHERE book_groupings.edition_id = sqlc.arg(edition_id)
ORDER BY grouping_members.ordinal, media_files.id;

-- name: PersonRuledOnPair :one
-- What a person last answered about this pair, or no row when nobody has.
--
-- An automatic link must not overrule a person. A resolved row does not
-- block a fresh proposal, because the open-unique index is partial, so without
-- this the next scan would link as editions a pair somebody already called
-- distinct. LEAST/GREATEST as in ProposeReconciliation.
SELECT resolved_as::text AS resolved_as
FROM grouping_reconciliations
WHERE left_id  = LEAST(sqlc.arg(grouping_a)::uuid, sqlc.arg(grouping_b)::uuid)
  AND right_id = GREATEST(sqlc.arg(grouping_a)::uuid, sqlc.arg(grouping_b)::uuid)
  AND resolved_by = 'human'
ORDER BY resolved_at DESC
LIMIT 1;

-- name: SettleOpenPairAsOneWork :execrows
-- Close the open card for a pair that is already one work, as the variant it
-- is, by the engine.
--
-- Stage B returns early for such a pair so the ledger does not grow on every
-- scan. That early return also skips a card an older rule raised, which would
-- otherwise stay open for ever, asking about a pair the engine has already
-- settled. Only OPEN rows, so a person's ruling is
-- never rewritten. LEAST/GREATEST as in ProposeReconciliation.
UPDATE grouping_reconciliations
SET resolved_as = 'variant',
    resolved_by = 'auto',
    resolved_at = now()
WHERE left_id  = LEAST(sqlc.arg(grouping_a)::uuid, sqlc.arg(grouping_b)::uuid)
  AND right_id = GREATEST(sqlc.arg(grouping_a)::uuid, sqlc.arg(grouping_b)::uuid)
  AND resolved_at IS NULL;
