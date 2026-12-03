package enrich

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/ingest"
	"github.com/Fabled-Sword/librarian/internal/providers"
)

// Adoption: a book on the shelf finds the provider record it is, takes it, and
// the record's values are written onto it under the trust ranking —
// Hardcover's title, authors and series replace what the folder and the
// sidecar said, and a person's locked answer replaces nothing. A record another
// shelf book already holds makes this a second copy of that book, and the two
// copies become one book with two editions.
//
// DATABASE ONLY. The bibliography pass has already stored every record, so
// adoption asks no provider and runs at both ends of a lookup: first, so a book
// a scan has just catalogued is adopted within moments of the scan that kicked
// the run, and again after the bibliography pass has stored new records, which
// is the retry for a book nothing matched. The first run over an existing
// library is the one-time adoption of every book already catalogued; there is
// no separate path for it.

// AdoptionReport is what one adoption step did.
type AdoptionReport struct {
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished"`
	// Considered books are on the shelf without a provider record.
	Considered int `json:"considered"`
	// Adopted took a record no other shelf book held.
	Adopted int `json:"adopted"`
	// Joined became an edition of a book already on the shelf: the
	// GraphicAudio recording of a novel whose standard reading was matched
	// first.
	Joined int `json:"joined"`
	// Held matched and was left as it is, for a person: joining would have
	// discarded a locked field, or it sits inside a collection.
	Held int `json:"held"`
	// Fragments hold only part of a book, so they take no record at all until
	// their parts are joined. A full set joins on its own; the
	// rest wait for their missing parts to be shelved.
	Fragments int `json:"fragments"`
	// PartsJoined is how many books were joined from a full set of parts.
	PartsJoined int `json:"parts_joined"`
	// ShortCopies run far shorter than their record says the book's
	// audiobook runs, and carry a card asking whether each is one part.
	ShortCopies int `json:"short_copies"`
	// Applied books had a stored record written onto them.
	Applied int    `json:"applied"`
	Error   string `json:"error,omitempty"`
}

// add folds a later step of the same run into this report. Considered stays
// the first step's count: the books waiting when the run began.
func (r *AdoptionReport) add(o AdoptionReport) {
	r.Adopted += o.Adopted
	r.Joined += o.Joined
	r.Held += o.Held
	r.Fragments = max(r.Fragments, o.Fragments)
	r.ShortCopies = max(r.ShortCopies, o.ShortCopies)
	r.PartsJoined += o.PartsJoined
	r.Applied += o.Applied
	if o.Error != "" {
		r.Error = o.Error
	}
	r.Finished = o.Finished
}

// applyPage is how many stored records one transaction writes.
const applyPage = 50

// The review card this step raises and withdraws. metadata_alerts.kind is
// deliberately unconstrained, so a new kind ships with the code that raises it
// and needs no migration.
//
// TWO FIELD NAMES under one kind, and the split is load-bearing:
// metadata_alerts_open_unique and WithdrawScanAlert are both keyed on
// field_name, so a claim about the parts and a claim about joining are
// withdrawn independently. Sharing one name let the fragment sweep take back
// the lock card it had just raised, because that book does hold a whole book.
const (
	heldKind = "catalogue_held"
	// fieldParts: this holds only part of a book.
	fieldParts = "catalogue_parts"
	// fieldJoining: it matched another copy that is already here, and joining
	// the two needs a person.
	fieldJoining = "catalogue_joining"
)

// Why a book was left as it is, in the words the card uses. A reason a person
// cannot act on is not worth a card.
type heldReason string

const (
	heldFragment   heldReason = "fragment"
	heldLocked     heldReason = "locked"
	heldCollection heldReason = "collection"
)

// holdup is why a book was left separate, and what a person would have to
// change to release it.
//
// A struct rather than a bare reason because `locked` is the one hold whose
// resolution is a single press, and a card that will not say WHICH field is
// locked cannot offer it. The other reasons carry no fields and that
// is not a gap — "it sits inside a collection" names its own cause.
type holdup struct {
	why    heldReason
	fields []string
}

// AdoptCatalogue matches the shelf's unlinked books to provider records, then
// writes every record not yet applied. A named result for the deferred
// Finished stamp, as FillSeries.
func (s *Service) AdoptCatalogue(ctx context.Context) (rep AdoptionReport) {
	rep.Started = time.Now()
	defer func() { rep.Finished = time.Now() }()

	works, err := s.Q.ListWorksAwaitingCatalogue(ctx, catalogueProvider)
	if err != nil {
		rep.Error = fmt.Sprintf("list shelf books: %v", err)
		return rep
	}
	rep.Considered = len(works)

	for _, w := range works {
		if ctx.Err() != nil {
			rep.Error = ctx.Err().Error()
			return rep
		}
		// Read per book rather than once: a record adopted a moment ago now
		// names the shelf book a second recording of it joins.
		candidates, err := s.matchCandidates(ctx, w.AuthorIds)
		if err != nil {
			rep.Error = err.Error()
			return rep
		}
		identifiedAs, candidates, err := s.withoutRefused(ctx, w.WorkID, w.Title, w.IdentifiedAs, candidates)
		if err != nil {
			rep.Error = err.Error()
			return rep
		}
		target, ok := matchCatalogue(w.Title, identifiedAs, candidates)
		if !ok {
			continue
		}
		var outcome adoption
		var hold holdup
		err = s.inTx(ctx, func(q *dbq.Queries) error {
			var err error
			outcome, hold, err = adopt(ctx, q, w.WorkID, target)
			return err
		})
		if err != nil {
			s.log().Warn("enrich: could not adopt a record", "title", w.Title, "err", err)
			continue
		}
		switch outcome {
		case adopted:
			rep.Adopted++
		case joined:
			rep.Joined++
		case held:
			rep.Held++
			// A fragment gets its card from the sweep below, which finds the
			// ones that already hold a record too.
			if hold.why != heldFragment {
				s.cardHeld(ctx, w.WorkID, hold)
			}
		}
		if outcome != held {
			// Adopted, joined, or the question answered while we read it: no
			// joining card stands on this book any more.
			s.withdrawCard(ctx, w.WorkID)
		}
	}

	rep.Applied, err = s.applyStored(ctx)
	if err != nil {
		rep.Error = err.Error()
	}
	rep.Fragments, rep.PartsJoined = s.cardFragments(ctx)
	rep.ShortCopies = s.cardShortCopies(ctx)
	return rep
}

// cardFragments joins every full set of parts on the shelf into one book, and
// cards only the full sets that could not be joined. A part whose
// other parts are not all here carries no card: there is nothing for a
// person to answer until they are shelved. Cards whose parts
// have since been joined, or are no longer all here, are taken back.
//
// It sweeps the shelf rather than only the books this run matched, because a
// fragment wearing a whole book's title already HOLDS its record —
// nothing would match them again, and they are the ones with wrong data.
func (s *Service) cardFragments(ctx context.Context) (fragments, joined int) {
	joined, stuck := s.joinPartSets(ctx)
	rows, err := s.Q.ListShelfFragments(ctx, dbq.ListShelfFragmentsParams{FieldName: fieldParts, Kind: heldKind})
	if err != nil {
		s.log().Warn("enrich: could not list the shelf's fragments", "err", err)
		return 0, joined
	}
	for _, r := range rows {
		why, held := stuck[r.EditionID.Bytes]
		switch {
		case !held && r.Carded:
			if _, err := s.Q.WithdrawScanAlert(ctx, dbq.WithdrawScanAlertParams{
				EntityKind: "edition", EntityID: r.EditionID, FieldName: fieldParts, Kind: heldKind,
			}); err != nil {
				s.log().Warn("enrich: could not withdraw a card", "err", err)
			}
		case held && !r.Carded && !r.Dismissed:
			if err := s.raiseCard(ctx, r.EditionID, r.LibraryID, heldKind, fieldParts, fragmentMessage(r.PartIndex, r.PartCount, why)); err != nil {
				s.log().Warn("enrich: could not card a fragment", "title", r.Title, "err", err)
			}
		}
	}
	stale, err := s.Q.ListStaleHeldCards(ctx, dbq.ListStaleHeldCardsParams{FieldName: fieldParts, Kind: heldKind})
	if err != nil {
		s.log().Warn("enrich: could not list stale cards", "err", err)
		return len(rows), joined
	}
	for _, editionID := range stale {
		if _, err := s.Q.WithdrawScanAlert(ctx, dbq.WithdrawScanAlertParams{
			EntityKind: "edition", EntityID: editionID, FieldName: fieldParts, Kind: heldKind,
		}); err != nil {
			s.log().Warn("enrich: could not withdraw a card", "err", err)
		}
	}
	return len(rows), joined
}

// fragmentMessage is the card on a part whose whole set is here and was not
// joined, saying why.
func fragmentMessage(index, count *int32, why string) string {
	which := "only part of the book"
	if index != nil && count != nil {
		which = fmt.Sprintf("part %d of %d of the book", *index, *count)
	}
	return "This holds " + which + ". Every part is on your shelf, but they were not joined into one book: " +
		why + ". Join the parts (\"part of\" in this queue) and the next lookup gives the joined book its entry."
}

// cardHeld explains a book adoption matched and would not touch.
func (s *Service) cardHeld(ctx context.Context, workID pgtype.UUID, hold holdup) {
	// NAMED, not just counted. "A field here is locked" left a person
	// to open the dialog and read five padlocks to find the one press that
	// resolves the hold — on the only hold that HAS one press.
	locked := "a field here is locked"
	if n := len(hold.fields); n > 0 {
		locked = fmt.Sprintf("the %s is locked", fieldList(hold.fields))
		if n > 1 {
			locked = fmt.Sprintf("the %s are locked", fieldList(hold.fields))
		}
	}
	msg := map[heldReason]string{
		heldLocked: "This looks like another copy of a book already on your shelf, and the two would be joined " +
			"into one book with two editions — but " + locked + ", and joining would remove the work " +
			"holding it. Unlock it and the next lookup joins them.",
		heldCollection: "This looks like another copy of a book already on your shelf, but it sits inside a " +
			"collection edition, so joining it is a person's decision rather than this step's.",
	}[hold.why]
	if msg == "" {
		return
	}
	editions, err := s.Q.ListPrimaryEditionsOfWork(ctx, workID)
	if err != nil || len(editions) == 0 {
		return
	}
	if err := s.raiseCard(ctx, editions[0].EditionID, editions[0].LibraryID, heldKind, fieldJoining, msg); err != nil {
		s.log().Warn("enrich: could not card a held book", "err", err)
	}
}

// raiseCard puts a catalogue card on an edition: one per kind and field, so a
// card raised again is refreshed rather than repeated.
func (s *Service) raiseCard(ctx context.Context, editionID, libraryID pgtype.UUID, kind, field, msg string) error {
	detail, err := json.Marshal(map[string]string{"source": "catalogue", "message": msg})
	if err != nil {
		return err
	}
	if _, err := s.Q.RaiseMetadataAlert(ctx, dbq.RaiseMetadataAlertParams{
		LibraryID: libraryID, EntityKind: "edition", EntityID: editionID,
		FieldName: field, Kind: kind, Severity: "warning", Detail: detail,
	}); err != nil {
		return err
	}
	return nil
}

// withdrawCard takes back the joining card on a book adoption has settled —
// taken its record, joined another copy, or found the question already
// answered. The parts card is the fragment sweep's to withdraw, because only a
// join of the files ends that claim.
func (s *Service) withdrawCard(ctx context.Context, workID pgtype.UUID) {
	editions, err := s.Q.ListPrimaryEditionsOfWork(ctx, workID)
	if err != nil {
		return
	}
	for _, e := range editions {
		if _, err := s.Q.WithdrawScanAlert(ctx, dbq.WithdrawScanAlertParams{
			EntityKind: "edition", EntityID: e.EditionID, FieldName: fieldJoining, Kind: heldKind,
		}); err != nil {
			s.log().Warn("enrich: could not withdraw a card", "err", err)
		}
	}
}

// matchCandidate is a provider record the title route may match.
type matchCandidate struct {
	Record  string
	Title   string
	Readers int
}

// matchCandidates is every record credited to any of these authors: what
// matchCatalogue pairs a shelf book against. No authors, no candidates — a
// title alone is not enough to say two books are one.
func (s *Service) matchCandidates(ctx context.Context, authorIDs []pgtype.UUID) ([]matchCandidate, error) {
	if len(authorIDs) == 0 {
		return nil, nil
	}
	rows, err := s.Q.ListMatchCandidates(ctx, dbq.ListMatchCandidatesParams{
		ProviderCode: catalogueProvider, AuthorIds: authorIDs,
	})
	if err != nil {
		return nil, fmt.Errorf("list match candidates: %w", err)
	}
	out := make([]matchCandidate, 0, len(rows))
	for _, r := range rows {
		out = append(out, matchCandidate{Record: r.RecordID, Title: r.Title, Readers: int(r.Readers)})
	}
	return out, nil
}

// withoutRefused takes out of a match's evidence every record a person has
// said one of this work's copies is not: by identifier and
// by title alike, since either would pair the copy straight back. Both the
// scheduled pass and a person's "look it up again" go through it, so neither
// can undo the other.
//
// AND ITS SIBLINGS, by title (live): a candidate that agrees with a
// refused record's title is out unless it agrees with ours AS STATED. White
// Sand (Prose Version) reads as "Beyond Thirty", which agrees with "Beyond Thirty,
// Vol. 2" once the volume comes off — and, with Vol. 2 refused, with "White
// Sand, Vol. 1" just the same: a person's press put it on Vol. 1, and the next
// would have put it on Vol. 3. A sibling that matches only the way the refused
// record did is no better evidence than it was. A record titled as the copy
// is ("Beyond Thirty", the novel) still is.
func (s *Service) withoutRefused(ctx context.Context, work pgtype.UUID, title string, identifiedAs []string, candidates []matchCandidate) ([]string, []matchCandidate, error) {
	refused, err := s.Q.RefusedRecordsForWork(ctx, work)
	if err != nil {
		return nil, nil, fmt.Errorf("read refused records: %w", err)
	}
	if len(refused) == 0 {
		return identifiedAs, candidates, nil
	}
	ids := slices.DeleteFunc(slices.Clone(identifiedAs), func(id string) bool {
		return slices.ContainsFunc(refused, func(r dbq.RefusedRecordsForWorkRow) bool { return r.RecordID == id })
	})
	kept := slices.DeleteFunc(slices.Clone(candidates), func(c matchCandidate) bool {
		return refusedFamily(title, c, refused)
	})
	return ids, kept, nil
}

// refusedFamily is whether a candidate is a refused record, or a sibling of
// one that the copy's title does not name as stated.
func refusedFamily(title string, c matchCandidate, refused []dbq.RefusedRecordsForWorkRow) bool {
	for _, r := range refused {
		if r.RecordID == c.Record {
			return true
		}
	}
	if providers.TitleAgreement(title, c.Title) == providers.TitleStated {
		return false
	}
	for _, r := range refused {
		if providers.TitleAgreement(c.Title, r.Title) != providers.TitleDiffers {
			return true
		}
	}
	return false
}

// matchCatalogue decides which provider record a shelf book is.
//
// A PURE FUNCTION, because this is the decision that can put one book's files
// under another's title. planOwned's title stage ranks with it too, so a book
// is matched the same way whether found from its shelf copy or its author's
// bibliography.
//
//  1. By identifier: one of our editions' ISBNs or ASINs names exactly one
//     record. Two is a provider listing one number under two books, and says
//     nothing about which this is.
//  2. By title, among the books credited to our book's authors: the strict
//     test the series lookup uses (providers.SameTitle), most-read first. Two
//     candidates with equal readers is a guess, and matches nothing.
func matchCatalogue(title string, identifiedAs []string, candidates []matchCandidate) (string, bool) {
	if len(identifiedAs) == 1 {
		return identifiedAs[0], true
	}
	var best *matchCandidate
	var strength providers.TitleMatch
	tied := false
	for i := range candidates {
		c := &candidates[i]
		switch agreement := providers.TitleAgreement(title, c.Title); {
		case agreement == providers.TitleDiffers || agreement < strength:
			// Not this book, or weaker evidence than something already found.
		case agreement > strength:
			// STRONGER EVIDENCE WINS OUTRIGHT and clears any tie, whoever has
			// the readers: a title that agrees as stated is a better answer
			// than one agreeing only once decoration comes off. It is what
			// keeps `Barsoom Adventure Game: Thuvia, Maid of Mars` from outranking
			// the novel's own record for a shelf book called `Thuvia, Maid of
			// Mars`.
			best, strength, tied = c, agreement, false
		case c.Readers > best.Readers:
			best, tied = c, false
		case c.Readers == best.Readers && c.Record != best.Record:
			tied = true
		}
	}
	if best == nil || tied {
		return "", false
	}
	return best.Record, true
}

type adoption int

const (
	skipped adoption = iota
	adopted
	joined
	held
)

// adopt ties a shelf book to the record matched for it, inside one
// transaction.
//
// A FRAGMENT takes no part: an edition holding one part of a split book is not
// the book, so it neither joins another book's work nor takes a record whose
// title, blurb and series describe three times what it holds. "Fragment" is
// measured, not assumed from the part marker — see edition_holds_whole_book
// — so a book whose parts have since been joined adopts normally.
//
//   - A record no shelf book holds is CLAIMED: the book takes its id, the
//     ISBNs and ASINs it lists, and its facts marked for the apply step, which
//     writes its values under the trust ranking.
//   - A record another shelf book holds makes this a second edition of that
//     book, and our edition joins its work (RepointEditionWork, as a `variant`
//     resolution does), leaving our work to DeleteOrphanedWork. Held instead
//     when that would lose something: a person's locked field on our work, or
//     a work inside a collection.
//
// Neither merges two editions: an edition is only ever moved onto a work.
func adopt(ctx context.Context, q *dbq.Queries, work pgtype.UUID, record string) (adoption, holdup, error) {
	ours, err := q.GetAdoptionState(ctx, dbq.GetAdoptionStateParams{WorkID: work, ProviderCode: catalogueProvider})
	if err != nil {
		return skipped, holdup{}, fmt.Errorf("read shelf book: %w", err)
	}
	// Re-read inside the transaction: a scan or a person may have moved the
	// book since the worklist was read.
	if !ours.Owned || ours.Linked {
		return skipped, holdup{}, nil
	}
	// BEFORE the two paths below: checking it on the join path alone would let
	// whichever part reached an unclaimed record first wear the whole book's
	// title, and hold its sibling.
	if ours.Fragment {
		return held, holdup{why: heldFragment}, nil
	}

	holder, err := q.GetWorkByProviderID(ctx, dbq.GetWorkByProviderIDParams{Scheme: catalogueProvider, Value: record})
	switch {
	case ingest.NoRows(err):
		return claimRecord(ctx, q, work, record)
	case err != nil:
		return skipped, holdup{}, fmt.Errorf("find the record's book: %w", err)
	case holder.WorkID == work || !holder.Owned:
		return skipped, holdup{}, nil
	}

	switch {
	case ours.Locked:
		return held, holdup{why: heldLocked, fields: ours.LockedFields}, nil
	case ours.Secondary:
		return held, holdup{why: heldCollection}, nil
	}
	if err := joinWork(ctx, q, work, holder.WorkID); err != nil {
		return skipped, holdup{}, err
	}
	return joined, holdup{}, nil
}

// claimRecord gives a shelf book a record nothing holds: its id, the ISBNs and
// ASINs it lists, and its facts, left unapplied for the apply step to write.
func claimRecord(ctx context.Context, q *dbq.Queries, work pgtype.UUID, record string) (adoption, holdup, error) {
	payload, err := q.GetBookRecord(ctx, dbq.GetBookRecordParams{ProviderCode: catalogueProvider, ExternalID: record})
	if ingest.NoRows(err) {
		return skipped, holdup{}, nil
	}
	if err != nil {
		return skipped, holdup{}, fmt.Errorf("read record %s: %w", record, err)
	}
	b, err := providers.CatalogueBookFromRecord(catalogueProvider, payload)
	if err != nil {
		return skipped, holdup{}, fmt.Errorf("decode record %s: %w", record, err)
	}
	n, err := q.ClaimWorkIdentifier(ctx, dbq.ClaimWorkIdentifierParams{WorkID: work, Scheme: catalogueProvider, Value: record})
	if err != nil {
		return skipped, holdup{}, fmt.Errorf("claim record %s: %w", record, err)
	}
	if n == 0 {
		return skipped, holdup{}, nil
	}
	if err := claimIdentifiers(ctx, q, work, b.Identifiers); err != nil {
		return skipped, holdup{}, err
	}
	if err := q.UpsertCatalogueFacts(ctx, catalogueFacts(work, b, true)); err != nil {
		return skipped, holdup{}, fmt.Errorf("store facts: %w", err)
	}
	return adopted, holdup{}, nil
}

// joinWork makes every edition of `from` an edition of `into`, then removes
// `from`. Two shelf books found to be one: adoption, and a
// shelf book matched to a record the provider marks a duplicate.
func joinWork(ctx context.Context, q *dbq.Queries, from, into pgtype.UUID) error {
	editions, err := q.ListPrimaryEditionsOfWork(ctx, from)
	if err != nil {
		return fmt.Errorf("list editions: %w", err)
	}
	for _, ed := range editions {
		if err := q.RepointEditionWork(ctx, dbq.RepointEditionWorkParams{EditionID: ed.EditionID, WorkID: into}); err != nil {
			return fmt.Errorf("repoint edition: %w", err)
		}
	}
	return removeWork(ctx, q, from)
}

// removeWork drops a work nothing holds any more, and the provenance rows that
// have no foreign key to go with it.
func removeWork(ctx context.Context, q *dbq.Queries, work pgtype.UUID) error {
	if err := q.DeleteOrphanedWork(ctx, work); err != nil {
		return fmt.Errorf("drop emptied work: %w", err)
	}
	if err := q.DropProvenanceOfRemovedWork(ctx, work); err != nil {
		return fmt.Errorf("drop emptied work's provenance: %w", err)
	}
	return nil
}

// applyStored writes every stored record not yet applied onto its work, a page
// per transaction. A record that cannot be read is logged and passed over; the
// cursor keeps it from being read again this pass.
func (s *Service) applyStored(ctx context.Context) (int, error) {
	applied := 0
	var after pgtype.UUID
	after.Valid = true // the zero uuid sorts before every real one
	for {
		if ctx.Err() != nil {
			return applied, ctx.Err()
		}
		rows, err := s.Q.ListCatalogueUnapplied(ctx, dbq.ListCatalogueUnappliedParams{After: after, PageLimit: applyPage})
		if err != nil {
			return applied, fmt.Errorf("list unapplied records: %w", err)
		}
		if len(rows) == 0 {
			return applied, nil
		}
		after = rows[len(rows)-1].WorkID
		n := 0
		err = s.inTx(ctx, func(q *dbq.Queries) error {
			n = 0
			for _, r := range rows {
				b, err := providers.CatalogueBookFromRecord(r.ProviderCode, r.Payload)
				if err != nil {
					s.log().Warn("enrich: a stored record could not be read", "work", r.WorkID, "err", err)
					continue
				}
				if err := applyBook(ctx, q, r.WorkID, b); err != nil {
					return fmt.Errorf("apply %q: %w", b.Title, err)
				}
				if err := q.MarkCatalogueApplied(ctx, r.WorkID); err != nil {
					return fmt.Errorf("mark %q applied: %w", b.Title, err)
				}
				n++
			}
			return nil
		})
		if err != nil {
			return applied, err
		}
		applied += n
		if len(rows) < applyPage {
			return applied, nil
		}
	}
}

// fieldList reads a set of field names as a person would say them: "title",
// "title and series", "title, series and narrators".
//
// The names are the ones field_provenance stores, which are also the ones the
// edit dialog's padlocks carry, so a person can match the card to the control
// without translating. Underscores become spaces for the one field that has
// one (original_publication_date).
func fieldList(fields []string) string {
	pretty := make([]string, 0, len(fields))
	for _, f := range fields {
		pretty = append(pretty, strings.ReplaceAll(f, "_", " "))
	}
	switch len(pretty) {
	case 0:
		return ""
	case 1:
		return pretty[0]
	}
	return strings.Join(pretty[:len(pretty)-1], ", ") + " and " + pretty[len(pretty)-1]
}
