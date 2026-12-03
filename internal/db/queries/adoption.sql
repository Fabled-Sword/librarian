-- Adoption (internal/enrich/adopt.go): a book on the shelf finds
-- the catalogue book it is, takes that record, and the record's values are
-- written onto it under the trust ranking.

-- name: ListWorksAwaitingCatalogue :many
-- Books on the shelf with no record from the provider yet, with what can find
-- one: the records listing any of their editions' ISBNs or ASINs
-- (work_records_by_identifier), and the people credited as their authors.
SELECT works.id AS work_id, works.title,
       work_records_by_identifier(works.id, sqlc.arg(provider_code)::text)::text[] AS identified_as,
       COALESCE((
           SELECT array_agg(work_contributors.person_id) FROM work_contributors
           WHERE work_contributors.work_id = works.id AND work_contributors.role = 'author'
       ), '{}')::uuid[] AS author_ids
FROM works
WHERE EXISTS (SELECT 1 FROM edition_works WHERE edition_works.work_id = works.id)
  AND NOT EXISTS (SELECT 1 FROM work_identifiers
                  WHERE work_identifiers.work_id = works.id
                    AND work_identifiers.scheme = sqlc.arg(provider_code)::text)
ORDER BY works.title, works.id;

-- name: ListMatchCandidates :many
-- The records credited to any of these people, and how many of the
-- provider's readers have each: the title route's candidates. From the
-- authors' stored bibliographies, and from the shelf's own matched books by
-- them, whose record may have come by another route than a bibliography.
SELECT DISTINCT ON (candidates.record_id)
       candidates.record_id::text AS record_id, candidates.title::text AS title,
       candidates.readers::integer AS readers
FROM (
    SELECT bibliography_books.external_id AS record_id, bibliography_books.title, bibliography_books.readers
    FROM bibliography_books
    WHERE bibliography_books.provider_code = sqlc.arg(provider_code)::text
      AND bibliography_books.person_id = ANY(sqlc.arg(author_ids)::uuid[])
    UNION ALL
    SELECT work_identifiers.value, works.title, COALESCE(catalogue_facts.readers, 0)
    FROM works
    JOIN work_identifiers ON work_identifiers.work_id = works.id
                         AND work_identifiers.scheme = sqlc.arg(provider_code)::text
    LEFT JOIN catalogue_facts ON catalogue_facts.work_id = works.id
    WHERE EXISTS (SELECT 1 FROM work_contributors
                  WHERE work_contributors.work_id = works.id
                    AND work_contributors.role = 'author'
                    AND work_contributors.person_id = ANY(sqlc.arg(author_ids)::uuid[]))
) AS candidates
ORDER BY candidates.record_id, candidates.readers DESC;

-- name: GetAdoptionState :one
-- What decides how a work may take part in an adoption, read inside its
-- transaction.
--
--   owned      an edition is on the shelf.
--   linked     it already holds a record from the provider.
--   locked     a person locked one of its fields: removing the work would take
--              their answer with it.
--   fragment   an edition of it holds only part of the book
--              (edition_holds_whole_book). A third of a dramatised adaptation is not the book, so it
--              neither joins another book's work NOR takes a record of its
--              own: it claims a title, a blurb and a series that describe
--              three times what it holds.
--   secondary  it is a later work inside a collection edition, where
--              RepointEditionWork (ordinal 0 only) cannot move it.
SELECT EXISTS (SELECT 1 FROM edition_works WHERE edition_works.work_id = sqlc.arg(work_id))::boolean AS owned,
       EXISTS (SELECT 1 FROM work_identifiers
               WHERE work_identifiers.work_id = sqlc.arg(work_id)
                 AND work_identifiers.scheme = sqlc.arg(provider_code)::text)::boolean AS linked,
       EXISTS (SELECT 1 FROM field_provenance
               WHERE field_provenance.entity_kind = 'work'
                 AND field_provenance.entity_id = sqlc.arg(work_id)
                 AND field_provenance.locked)::boolean AS locked,
       -- WHICH fields, not just whether. The card this feeds told a
       -- person "a field here is locked" and left them to find it by opening
       -- the dialog and reading five padlocks — on the one hold whose whole
       -- resolution is a single unlock.
       COALESCE((SELECT array_agg(field_provenance.field_name ORDER BY field_provenance.field_name)
                 FROM field_provenance
                 WHERE field_provenance.entity_kind = 'work'
                   AND field_provenance.entity_id = sqlc.arg(work_id)
                   AND field_provenance.locked), '{}')::text[] AS locked_fields,
       (NOT work_holds_whole_book(sqlc.arg(work_id)::uuid))::boolean AS fragment,
       EXISTS (SELECT 1 FROM edition_works
               WHERE edition_works.work_id = sqlc.arg(work_id)
                 AND edition_works.ordinal <> 0)::boolean AS secondary;

-- name: ListPrimaryEditionsOfWork :many
-- The editions a work is the primary work of, with what raising a card on one
-- needs: its library, and the part numbers the card quotes back.
SELECT editions.id AS edition_id, editions.library_id,
       editions.part_index, editions.part_count
FROM edition_works
JOIN editions ON editions.id = edition_works.edition_id
WHERE edition_works.work_id = sqlc.arg(work_id) AND edition_works.ordinal = 0
ORDER BY editions.id;

-- name: ListShelfFragments :many
-- Every book on the shelf holding only part of a book, whether or not it has a
-- catalogue record. The ones that DO have one can be wearing a whole book's
-- title, so they are carded too.
--
-- dismissed is a card a person dismissed: their answer that the parts stay as
-- they are, so it is not raised again for that edition.
SELECT works.id AS work_id, works.title, editions.id AS edition_id,
       editions.library_id, editions.part_index, editions.part_count,
       EXISTS (SELECT 1 FROM metadata_alerts
               WHERE metadata_alerts.entity_kind = 'edition'
                 AND metadata_alerts.entity_id = editions.id
                 AND metadata_alerts.field_name = sqlc.arg(field_name)::text
                 AND metadata_alerts.kind = sqlc.arg(kind)::text
                 AND metadata_alerts.resolved_at IS NULL)::boolean AS carded,
       EXISTS (SELECT 1 FROM metadata_alerts
               WHERE metadata_alerts.entity_kind = 'edition'
                 AND metadata_alerts.entity_id = editions.id
                 AND metadata_alerts.field_name = sqlc.arg(field_name)::text
                 AND metadata_alerts.kind = sqlc.arg(kind)::text
                 AND metadata_alerts.resolution = 'dismissed')::boolean AS dismissed
FROM works
JOIN edition_works ON edition_works.work_id = works.id AND edition_works.ordinal = 0
JOIN editions ON editions.id = edition_works.edition_id
WHERE NOT edition_holds_whole_book(editions.id)
ORDER BY works.title, works.id;

-- name: ListShelfParts :many
-- Every book on the shelf catalogued as one part of a book, with what says
-- which book it is a part of: its library, its format, its first author, its
-- marker, its count, its title and its places in series. The fragment sweep joins a full set into one book,
-- so its running time comes too — a place in part 2 is carried into
-- the whole book at the length of part 1.
--
-- series_places are "<series id>#<position>", one per series the work holds
-- a position in. Parts named differently (one by its folder, one by the
-- catalogue) still share their place in the series.
--
-- hand_edited leaves out `naming`, the part pair itself: a person saying
-- "this is part 2 of 3" is what lets the set be joined (see
-- edition_hand_edited_besides).
SELECT editions.id AS edition_id, book_groupings.id AS grouping_id,
       editions.library_id, editions.format,
       editions.part_index::int AS part_index, editions.part_count::int AS part_count,
       COALESCE(editions.edition_marker, '')::text AS marker,
       COALESCE(editions.runtime_seconds, 0)::int AS runtime_seconds,
       works.id AS work_id, works.title,
       COALESCE((work_author_ids(works.id))[1], '')::text AS author_id,
       COALESCE((SELECT array_agg(work_series.series_id::text || '#' || work_series.position
                                  ORDER BY work_series.series_id)
                 FROM work_series
                 WHERE work_series.work_id = works.id AND work_series.position <> ''),
                '{}')::text[] AS series_places,
       edition_hand_edited_besides(editions.id, 'naming')::boolean AS hand_edited
FROM editions
JOIN book_groupings ON book_groupings.edition_id = editions.id
JOIN edition_works ON edition_works.edition_id = editions.id AND edition_works.ordinal = 0
JOIN works ON works.id = edition_works.work_id
WHERE editions.part_index IS NOT NULL
  AND editions.part_count > 1
  AND NOT edition_holds_whole_book(editions.id)
ORDER BY editions.library_id, editions.part_index, editions.id;

-- name: ListShortAudiobooks :many
-- Every audiobook on the shelf running under share of what its catalogue
-- record says the book's audiobook runs: a copy that may hold one part of a
-- book sold in parts though nothing in its folder said so.
--
-- Only a recording of one book that is not already known to be a part, and
-- only against a record of one book: a novel matched to an omnibus is short
-- for another reason. A copy whose card a person answered, by dismissing it
-- or by saying which part it is, is left out, because that answer stands.
SELECT editions.id AS edition_id, editions.library_id, works.title,
       editions.runtime_seconds::int AS runtime_seconds,
       catalogue_facts.audio_seconds::int AS stated_seconds,
       EXISTS (SELECT 1 FROM metadata_alerts
               WHERE metadata_alerts.entity_kind = 'edition'
                 AND metadata_alerts.entity_id = editions.id
                 AND metadata_alerts.field_name = sqlc.arg(field_name)::text
                 AND metadata_alerts.kind = sqlc.arg(kind)::text
                 AND metadata_alerts.resolved_at IS NULL)::boolean AS carded
FROM editions
JOIN edition_works ON edition_works.edition_id = editions.id AND edition_works.ordinal = 0
JOIN works ON works.id = edition_works.work_id
JOIN catalogue_facts ON catalogue_facts.work_id = works.id
WHERE editions.format = 'audiobook'
  AND COALESCE(editions.part_count, 1) = 1
  AND editions.runtime_seconds > 0
  AND NOT catalogue_facts.compilation
  AND editions.runtime_seconds < catalogue_facts.audio_seconds * sqlc.arg(share)::float8
  AND NOT EXISTS (SELECT 1 FROM edition_works AS more
                  WHERE more.edition_id = editions.id AND more.ordinal > 0)
  AND NOT EXISTS (SELECT 1 FROM metadata_alerts
                  WHERE metadata_alerts.entity_kind = 'edition'
                    AND metadata_alerts.entity_id = editions.id
                    AND metadata_alerts.field_name = sqlc.arg(field_name)::text
                    AND metadata_alerts.kind = sqlc.arg(kind)::text
                    AND metadata_alerts.resolution IN ('dismissed', 'edited'))
ORDER BY works.title, editions.id;

-- name: ListOpenEditionCards :many
-- The editions carrying an open card of this field and kind: what a sweep
-- checks against what it found, to take back the cards that stopped being true.
SELECT metadata_alerts.entity_id AS edition_id
FROM metadata_alerts
WHERE metadata_alerts.entity_kind = 'edition'
  AND metadata_alerts.field_name = sqlc.arg(field_name)::text
  AND metadata_alerts.kind = sqlc.arg(kind)::text
  AND metadata_alerts.resolved_at IS NULL;

-- name: ListStaleHeldCards :many
-- Cards this step raised that have stopped being true — the parts were joined,
-- or a person unlocked the field. Withdrawn rather than left for somebody to
-- dismiss: the engine raised them, so the engine takes them back.
SELECT metadata_alerts.entity_id AS edition_id
FROM metadata_alerts
JOIN editions ON editions.id = metadata_alerts.entity_id
WHERE metadata_alerts.entity_kind = 'edition'
  AND metadata_alerts.field_name = sqlc.arg(field_name)::text
  AND metadata_alerts.kind = sqlc.arg(kind)::text
  AND metadata_alerts.resolved_at IS NULL
  AND edition_holds_whole_book(editions.id);

-- name: DropProvenanceOfRemovedWork :exec
-- field_provenance and field_candidates have no foreign key (the reference is
-- polymorphic), so a removed work's rows are cleared here. Guarded by the work
-- being gone, as DeleteOrphanedWork is guarded by having no edition.
WITH gone AS (
    SELECT sqlc.arg(work_id)::uuid AS id
    WHERE NOT EXISTS (SELECT 1 FROM works WHERE works.id = sqlc.arg(work_id)::uuid)
), candidates AS (
    DELETE FROM field_candidates
    WHERE field_candidates.entity_kind = 'work' AND field_candidates.entity_id IN (SELECT id FROM gone)
)
DELETE FROM field_provenance
WHERE field_provenance.entity_kind = 'work' AND field_provenance.entity_id IN (SELECT id FROM gone);

-- name: ListCatalogueUnapplied :many
-- Books whose stored record has not been written onto them, in id order after
-- a cursor so one that fails to apply cannot be read again in the same pass.
SELECT catalogue_unapplied.work_id, catalogue_unapplied.provider_code, catalogue_unapplied.payload
FROM catalogue_unapplied
WHERE catalogue_unapplied.work_id > sqlc.arg(after)
ORDER BY catalogue_unapplied.work_id
LIMIT sqlc.arg(page_limit);

-- name: MarkCatalogueApplied :exec
UPDATE catalogue_facts SET applied_at = now() WHERE work_id = sqlc.arg(work_id);

-- name: DetachWorkFromProvider :execrows
-- Un-match a work from a provider's record, so the next pass may match it
-- afresh.
--
-- An adoption was the only decision in this system with no reverse. A grouping
-- goes to a review queue and can be re-decided; a merge can be split; a field
-- can be unlocked; a scan can be re-run in full. A provider match, once
-- written, was load-bearing for the title, the series and the identifiers, and
-- nothing revisited it — so a real The Time Machine audiobook kept the
-- title of Hardcover's Japanese volume through a deploy, two full rescans and a
-- lookup.
--
-- THE LINK IS THIS ROW. ListOwnedWorksByAuthor computes `provider_id` from
-- work_identifiers at the provider's own scheme, and planOwned skips any work
-- that has one. Deleting it is what re-opens the question.
--
-- :execrows so a caller can tell "unlinked it" from "there was nothing to
-- unlink", which are different things worth counting apart.
DELETE FROM work_identifiers
WHERE work_identifiers.work_id = sqlc.arg(work_id)
  AND work_identifiers.scheme = sqlc.arg(provider_code)::text;

-- name: DropProviderProvenanceOfWork :execrows
-- Forget that a provider set these fields, WITHOUT touching the values.
--
-- NO VALUE IS RESTORED, and that is the design rather than a shortcut: two
-- passes already know how to write the right one. If the re-match finds the
-- correct record it overwrites the field with provider provenance; if it finds
-- nothing, the next scan's RefreshWorkTitleIfUnlocked now passes
-- field_write_allowed(..., 'filetag', '') and rewrites the title from the
-- folder. Either way the repair is done by machinery that exists, so this
-- statement only has to lower the barrier.
--
-- A LOCKED FIELD IS NEVER TOUCHED. `locked` is independent of source_kind
--: a provider-sourced field a person locked is their decision, and
-- un-matching the book must not quietly reopen it to the next provider that
-- comes along.
--
-- Scoped to the provider that wrote them, so detaching from Hardcover leaves
-- an Audible-sourced blurb exactly as it was.
DELETE FROM field_provenance
WHERE field_provenance.entity_kind = 'work'
  AND field_provenance.entity_id = sqlc.arg(work_id)
  AND field_provenance.source_kind = 'provider'
  AND field_provenance.source_ref = sqlc.arg(provider_code)::text
  AND NOT field_provenance.locked;

-- name: DetachEditionsWorkFromProvider :execrows
-- A person taking back the provider match on the book in front of them.
--
-- EDITION-SCOPED because that is what a person is looking at: the book page is
-- an edition, and asking them to know which `works` row it answers to would be
-- asking them about the schema. The work is reached through edition_works at
-- ordinal 0, the same primary-work join every list query uses.
--
-- can_manage, and for the reason the cover write has it: the title and series
-- this releases are one row that every user of the library then sees. That is
-- an edit to shared data.
--
-- SEPARATE FROM DetachWorkFromProvider rather than sharing it, and the
-- difference is the ACL: the other one is called by the bibliography pass,
-- which is the system acting on its own and has no user to check. Folding a
-- nullable user into one statement would make the ungated path the easy one to
-- call by accident.
DELETE FROM work_identifiers
WHERE work_identifiers.scheme = sqlc.arg(provider_code)::text
  AND work_identifiers.work_id = (
      SELECT edition_works.work_id FROM edition_works
      WHERE edition_works.edition_id = sqlc.arg(edition_id) AND edition_works.ordinal = 0
  )
  AND EXISTS (
      SELECT 1 FROM editions
      JOIN library_access ON library_access.library_id = editions.library_id
      WHERE editions.id = sqlc.arg(edition_id)
        AND library_access.user_id = sqlc.arg(user_id)
        AND library_access.can_manage
  );

-- name: DropProviderProvenanceOfEditionsWork :exec
-- The stamps that go with the link above, for the same book and provider.
--
-- Called only after DetachEditionsWorkFromProvider has reported a row, so the
-- ACL has already been enforced; repeating the join here would be a second
-- chance to get it subtly different. A locked field is still spared, because
-- that is not about permission — it is a person's own decision, and the person
-- pressing this button may not be the one who made it.
DELETE FROM field_provenance
WHERE field_provenance.entity_kind = 'work'
  AND field_provenance.source_kind = 'provider'
  AND field_provenance.source_ref = sqlc.arg(provider_code)::text
  AND NOT field_provenance.locked
  AND field_provenance.entity_id = (
      SELECT edition_works.work_id FROM edition_works
      WHERE edition_works.edition_id = sqlc.arg(edition_id) AND edition_works.ordinal = 0
  );

-- name: GetEditionsProviderMatch :one
-- Whether the book in front of a person is linked to a provider record, for
-- the detail read — so the take-back control above can be offered only where
-- there is something to take back.
--
-- READS THE LINK, not the provenance. A person's instinct would be to infer it
-- from `sources` — some field says "Hardcover", so a match exists — but the
-- two can disagree in both directions: an adoption that found every field
-- already locked writes no stamp at all and would look unmatched, and a field
-- whose stamp a person locked outlives the detach and would look matched
-- forever. One row in work_identifiers is the match.
--
-- No ACL: it says no more than the book read already does, and a reader who
-- cannot manage the library is shown the fact without the button.
SELECT COALESCE((
    SELECT work_identifiers.value FROM work_identifiers
    WHERE work_identifiers.scheme = sqlc.arg(provider_code)::text
      AND work_identifiers.work_id = (
          SELECT edition_works.work_id FROM edition_works
          WHERE edition_works.edition_id = sqlc.arg(edition_id) AND edition_works.ordinal = 0
      )
    LIMIT 1
), '')::text AS external_id;

-- name: GetWorkAwaitingCatalogue :one
-- ListWorksAwaitingCatalogue's question asked about ONE work, for the per-book
-- "look it up again" a person can press.
--
-- Same projection and the same two routes to a record — the identifiers its
-- editions hold, and the people credited as its authors — so the button and the
-- scheduled pass cannot come to different conclusions about the same book.
--
-- WITHOUT the "no provider link yet" filter the list has, because a caller
-- naming one work is entitled to be told it is already matched rather than
-- getting an empty answer that reads like "nothing found". `matched` carries
-- that, and the handler turns it into the difference.
SELECT works.id AS work_id, works.title,
       EXISTS (SELECT 1 FROM work_identifiers
               WHERE work_identifiers.work_id = works.id
                 AND work_identifiers.scheme = sqlc.arg(provider_code)::text) AS matched,
       work_records_by_identifier(works.id, sqlc.arg(provider_code)::text)::text[] AS identified_as,
       COALESCE((
           SELECT array_agg(work_contributors.person_id) FROM work_contributors
           WHERE work_contributors.work_id = works.id AND work_contributors.role = 'author'
       ), '{}')::uuid[] AS author_ids
FROM works
WHERE works.id = sqlc.arg(work_id);

-- name: GetCatalogueUnappliedForWork :one
-- ListCatalogueUnapplied, for one work.
--
-- The button has to leave the book LOOKING different or it has not answered the
-- person: the adoption above writes the link, and this is what finds the stored
-- record whose values the link entitles the book to. Without it the title would
-- arrive on whatever schedule the adoption pass next runs on.
SELECT catalogue_unapplied.work_id, catalogue_unapplied.provider_code, catalogue_unapplied.payload
FROM catalogue_unapplied
WHERE catalogue_unapplied.work_id = sqlc.arg(work_id);

-- name: MarkAuthorsOfWorkBibliographyDue :execrows
-- Make this book's authors due for a bibliography read on the next lookup.
--
-- This is what stops the automatic path being mysterious: a book whose match
-- was just taken back, or that a person asked to be looked up again and which
-- nothing local could match, needs its author re-read, and waiting for the
-- author's turn in ListAuthorsDue can take days on a large shelf.
--
-- NULL rather than an old timestamp: due is the absence of a check, which is
-- how a person who has never been read is already spelled.
UPDATE people SET bibliography_checked_at = NULL
WHERE people.id IN (
    SELECT work_contributors.person_id FROM work_contributors
    WHERE work_contributors.work_id = sqlc.arg(work_id)
      AND work_contributors.role = 'author'
);

-- name: ListUnmatchedShelfBooks :many
-- Every book on the shelf that holds no record from the provider, WITH THE
-- REASON.
--
-- The gap this closes: adoption reported "19 unmatched" in the Providers card
-- and nothing anywhere named the 19. A read-only sweep of /api/books could not
-- find them either, because a work sitting inside a collection edition is not
-- listed there at all — which is exactly one of the reasons a book ends up
-- here, so the missing books were disproportionately the unfindable ones.
--
-- THE REASONS ARE NOT ONE THING, which is why this returns a reason rather
-- than a list:
--
--   fragment        an edition holds only part of the book, so it is refused a
--                   record describing the whole. Already carded.
--   collection      a later work inside a collection edition; joining it is a
--                   person's decision.
--   no_author       nothing is credited as author, so there is no bibliography
--                   to search. A lookup cannot help until the book has one.
--   author_unknown  no bibliography is stored for any of its authors — the
--                   shape behind `The Sea-Wolf` filed under Morgan Blake and
--                   `The Valley of Fear` under Riley Shaw, where the "author" is the
--                   narrator and no bibliography was ever stored for them.
--   no_title_match  the author IS known and their books ARE stored, so the
--                   title is the thing that disagrees: `A Princess of Mars`
--                   against Hardcover's `Barsoom: A Princess of Mars`.
--
-- The order of the CASE is the order of usefulness: a fragment is also
-- authorless in some fixtures, and naming the structural reason first is what
-- stops the list blaming a library's metadata for a decision this code made.
--
-- Cursor on (sort_title, id) so the page loads as it scrolls rather than
-- behind a button, and so a book cannot be shown twice when two share a title.
SELECT works.id AS work_id, works.title, works.sort_title,
       (SELECT edition_works.edition_id FROM edition_works
        WHERE edition_works.work_id = works.id
        ORDER BY edition_works.ordinal LIMIT 1) AS edition_id,
       COALESCE((SELECT array_agg(people.name ORDER BY people.name)
                 FROM work_contributors
                 JOIN people ON people.id = work_contributors.person_id
                 WHERE work_contributors.work_id = works.id
                   AND work_contributors.role = 'author'), '{}')::text[] AS authors,
       CASE
           WHEN NOT work_holds_whole_book(works.id) THEN 'fragment'
           WHEN EXISTS (SELECT 1 FROM edition_works
                        WHERE edition_works.work_id = works.id
                          AND edition_works.ordinal <> 0) THEN 'collection'
           WHEN NOT EXISTS (SELECT 1 FROM work_contributors
                            WHERE work_contributors.work_id = works.id
                              AND work_contributors.role = 'author') THEN 'no_author'
           WHEN NOT EXISTS (
               SELECT 1 FROM work_contributors AS mine
               JOIN bibliography_books
                 ON bibliography_books.person_id = mine.person_id
                AND bibliography_books.provider_code = sqlc.arg(provider_code)::text
               WHERE mine.work_id = works.id AND mine.role = 'author'
           ) THEN 'author_unknown'
           ELSE 'no_title_match'
       END AS reason
FROM works
WHERE EXISTS (SELECT 1 FROM edition_works WHERE edition_works.work_id = works.id)
  AND NOT EXISTS (SELECT 1 FROM work_identifiers
                  WHERE work_identifiers.work_id = works.id
                    AND work_identifiers.scheme = sqlc.arg(provider_code)::text)
  AND (works.sort_title, works.id) > (sqlc.arg(after_title)::text, sqlc.arg(after_id)::uuid)
ORDER BY works.sort_title, works.id
LIMIT sqlc.arg(page_limit);

-- name: CountUnmatchedShelfBooks :one
-- The same population as a total, so the page can say "19" before it has
-- loaded 19 rows and can be trusted against the number the lookup reported.
SELECT count(*)::bigint FROM works
WHERE EXISTS (SELECT 1 FROM edition_works WHERE edition_works.work_id = works.id)
  AND NOT EXISTS (SELECT 1 FROM work_identifiers
                  WHERE work_identifiers.work_id = works.id
                    AND work_identifiers.scheme = sqlc.arg(provider_code)::text);

-- name: ListRecordingsToAsk :many
-- Audiobook editions with an ASIN that Audnexus could still improve.
--
-- Keyed on the ASIN because that is the only key Audnexus has: there is no
-- search and no title route, so a recording with no ASIN cannot be asked about
-- at all. That is a fact about the shelf, not a failure — a fair share of
-- items carry neither an ASIN nor an ISBN.
--
-- WHAT "COULD STILL IMPROVE" MEANS, and both halves are deliberate:
--
--   chapters         THE RANKING DECIDES, not the row count. `field_priorities`
--                    ranks chapters audnexus 1 against filetag 2, because
--                    Audnexus carries the published chapter names, so a list the
--                    scanner derived from filenames is meant to be displaced.
--
--                    Not `count(*) = 0`: nearly every audiobook already has
--                    chapters the scanner derived, often two rows for a
--                    twelve-hour book both named after the album tag, where
--                    Audnexus has the real ones. Asking only about books with
--                    none would let junk rows outrank the only source that
--                    knows.
--
--                    A person's list is still safe: the lock is inside
--                    field_write_allowed, and it beats every source. And the
--                    second clause stops the asking once Audnexus has answered,
--                    so this does not re-ask every run for ever — an EQUAL rank
--                    is allowed on purpose, which alone would not stop.
--   no narrator      edition_contributors holds none at role 'narrator'. A
--                    book whose narrator a person set is excluded by the same
--                    condition, because their answer is already there.
--
-- Either is reason enough to ask, because one call answers both.
--
-- FORMAT-SCOPED to audiobooks. Audnexus knows nothing about an EPUB, and
-- asking it about one would spend the rate limit to be told 404 — which would
-- also cache a miss against an ASIN that may be a perfectly good audio ASIN on
-- another edition.
--
-- The provider cache is what stops this re-asking every run: a hit lives for
-- ttl_days and a miss for negative_ttl_hours, so a book Audnexus does not hold
-- is asked about again tomorrow rather than in a month. No "last asked" column
-- is needed here and adding one would be a second, disagreeing answer.
SELECT editions.id AS edition_id, editions.library_id,
       edition_identifiers.value AS asin,
       -- ::boolean because field_write_allowed is declared to return a nullable
       -- one, and sqlc would otherwise hand the loop a *bool to dereference.
       (field_write_allowed('edition', editions.id, 'chapters', 'provider', 'audnexus')
        AND NOT EXISTS (SELECT 1 FROM field_provenance fp
                        WHERE fp.entity_kind = 'edition' AND fp.entity_id = editions.id
                          AND fp.field_name = 'chapters'
                          AND fp.source_kind = 'provider' AND fp.source_ref = 'audnexus'))::boolean AS wants_chapters,
       NOT EXISTS (SELECT 1 FROM edition_contributors
                   WHERE edition_contributors.edition_id = editions.id
                     AND edition_contributors.role = 'narrator') AS wants_narrator
FROM editions
JOIN edition_identifiers ON edition_identifiers.edition_id = editions.id
                        AND edition_identifiers.scheme IN ('asin', 'audible_asin')
WHERE editions.format = 'audiobook'
  AND length(edition_identifiers.value) = 10
  -- The same two questions the projection answers, so a row is offered up
  -- exactly when there is something to write. They were allowed to disagree
  -- once — the projection asked the ranking while this still counted rows, so
  -- every already-chaptered book was filtered out before the ranking was
  -- consulted, and `wants_chapters` could never be true for the books that
  -- needed it most.
  AND (field_write_allowed('edition', editions.id, 'chapters', 'provider', 'audnexus')
         AND NOT EXISTS (SELECT 1 FROM field_provenance fp
                         WHERE fp.entity_kind = 'edition' AND fp.entity_id = editions.id
                           AND fp.field_name = 'chapters'
                           AND fp.source_kind = 'provider' AND fp.source_ref = 'audnexus')
       OR NOT EXISTS (SELECT 1 FROM edition_contributors
                      WHERE edition_contributors.edition_id = editions.id
                        AND edition_contributors.role = 'narrator'))
ORDER BY editions.id
LIMIT sqlc.arg(page_limit);

-- name: ListMatchedBooksForFileCheck :many
-- Every provider-matched book with the one file that can say what it is: the
-- first content member of its grouping, by ordinal — among the files
-- whose container states a title at all. A pdf, mobi or azw3 says nothing
-- scanner.Embedded can read, and taking one first left the check blind to a
-- book: filing named The Green Flag' azw3 first, and a card raised under an older
-- rule was never checked again, so never withdrawn.
--
-- MATCHED ONLY. The check asks whether a provider record describes the book
-- the file says it is; a work with no record is titled from its own files and
-- folder already, and has nothing to disagree with.
--
-- A COLLECTION IS SKIPPED (editions.title set): its file names the omnibus and
-- its works name the stories, and the two disagreeing is what a collection is.
SELECT editions.id AS edition_id,
       editions.library_id,
       works.title,
       COALESCE(credited.names, ARRAY[]::text[])::text[] AS authors,
       first_file.current_path,
       -- A file titled by its series names the series, not another book.
       work_series_name(works.id) AS series
FROM editions
JOIN edition_works ON edition_works.edition_id = editions.id AND edition_works.ordinal = 0
JOIN works ON works.id = edition_works.work_id
JOIN book_groupings ON book_groupings.edition_id = editions.id
JOIN LATERAL (
    SELECT media_files.current_path
    FROM grouping_members
    JOIN media_files ON media_files.id = grouping_members.media_file_id
    WHERE grouping_members.grouping_id = book_groupings.id
      AND grouping_members.role = 'content'
    ORDER BY media_files.current_path ~* '\.(pdf|mobi|azw3?|kfx|prc|cbz|cbr|djvu|fb2|txt|rtf)$',
             grouping_members.ordinal
    LIMIT 1
) first_file ON true
LEFT JOIN LATERAL (
    SELECT array_agg(people.name ORDER BY work_contributors.ordinal, people.sort_name) AS names
    FROM work_contributors
    JOIN people ON people.id = work_contributors.person_id
    WHERE work_contributors.work_id = works.id
      AND work_contributors.role = 'author'
) credited ON true
WHERE editions.title IS NULL
  AND EXISTS (
      SELECT 1 FROM work_identifiers
      WHERE work_identifiers.work_id = works.id
        AND work_identifiers.scheme = sqlc.arg(provider_code)::text
  )
ORDER BY editions.id;
