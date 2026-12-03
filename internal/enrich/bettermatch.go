package enrich

import (
	"context"
	"fmt"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/grouping"
	"github.com/Fabled-Sword/librarian/internal/ingest"
	"github.com/Fabled-Sword/librarian/internal/providers"
)

// betterReadersGain is how many more readers a record needs, beside having
// twice as many, before a shelf book moves to it: a record a few readers ahead
// today must not be moved to and back as the counts drift.
const betterReadersGain = 10

// BetterRecordReport is what one pass of MoveToBetterRecords did.
type BetterRecordReport struct {
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished"`
	// Considered is how many shelf books had a better-read record of the same
	// title to weigh.
	Considered int `json:"considered"`
	// Moved is how many took one.
	Moved int    `json:"moved"`
	Error string `json:"error,omitempty"`
}

// MoveToBetterRecords moves each shelf book matched to a thin Hardcover record
// onto the better-read record of the same book.
//
// Hardcover holds more than one record for plenty of books, and only some are
// marked as duplicates. Waterloo matched 2780484 — two readers, no date,
// Émile Erckmann and Alexandre Chatrian as two authors — while 434434, the record 3,466
// people read under Erckmann-Chatrian, was held by nothing at all. The
// bibliography pass cannot see this: neither record says it is the other.
// Hardcover is crowd-sourced, and the record people use is the one that keeps
// growing, so a regular check finds it and the book follows the record that
// keeps getting updates as Hardcover evolves.
//
// From stored records only, so it costs no provider calls and runs every
// enrich run. The record moved off is aliased to the one moved to, so the
// next bibliography pass reads it as a duplicate rather than as a book of its
// own (storeBibliography).
func (s *Service) MoveToBetterRecords(ctx context.Context) (rep BetterRecordReport) {
	rep.Started = time.Now()
	defer func() { rep.Finished = time.Now() }()

	rows, err := s.Q.ListBetterRecordCandidates(ctx, dbq.ListBetterRecordCandidatesParams{
		ProviderCode: catalogueProvider, MinGain: betterReadersGain,
	})
	if err != nil {
		rep.Error = fmt.Sprintf("list candidates: %v", err)
		return rep
	}
	moved := map[pgtype.UUID]bool{}
	for _, question := range recordQuestions(rows) {
		if ctx.Err() != nil {
			rep.Error = ctx.Err().Error()
			return rep
		}
		// A book holding two records is asked once per record; the first
		// move settles it, and drops the other.
		if moved[question.work] {
			continue
		}
		rep.Considered++
		best, ok := betterRecord(question)
		if !ok {
			continue
		}
		var did bool
		err := s.inTx(ctx, func(q *dbq.Queries) error {
			var err error
			did, err = moveToRecord(ctx, q, question.work, best)
			return err
		})
		if err != nil {
			s.log().Warn("enrich: could not move a shelf book to the better-read record",
				"work", question.work, "title", question.title, "record", best.ID, "err", err)
			continue
		}
		if did {
			rep.Moved++
			moved[question.work] = true
			s.log().Info("enrich: a shelf book moved to the better-read record of the same book",
				"work", question.work, "title", question.title,
				"from", question.current.ID, "from_readers", question.current.Readers,
				"to", best.ID, "to_readers", best.Readers)
		}
	}
	return rep
}

// recordQuestion is one shelf book, the record it holds, and the stored
// records of the same title that more people read.
type recordQuestion struct {
	work       pgtype.UUID
	title      string
	authors    []string
	authorIDs  []string
	current    providers.CatalogueBook
	candidates []providers.CatalogueBook
}

// recordQuestions groups the candidate rows by the record a work holds. A
// record that cannot be read is left out, as applyStored leaves one out.
func recordQuestions(rows []dbq.ListBetterRecordCandidatesRow) []recordQuestion {
	var out []recordQuestion
	for _, r := range rows {
		cur, err := providers.CatalogueBookFromRecord(catalogueProvider, r.CurrentPayload)
		if err != nil {
			continue
		}
		cand, err := providers.CatalogueBookFromRecord(catalogueProvider, r.CandidatePayload)
		if err != nil {
			continue
		}
		if n := len(out); n == 0 || out[n-1].work != r.WorkID || out[n-1].current.ID != cur.ID {
			out = append(out, recordQuestion{
				work: r.WorkID, title: r.WorkTitle, authors: r.WorkAuthors, authorIDs: r.WorkAuthorIds, current: cur,
			})
		}
		out[len(out)-1].candidates = append(out[len(out)-1].candidates, cand)
	}
	return out
}

// betterRecord picks the record a shelf book should hold instead of the one
// it does, if one is plainly the same book and plainly better read.
//
// The SAME BOOK is asked strictly, because moving is a match made without a
// person:
//   - the titles agree as STATED, against the shelf book's title or its
//     record's. Decoration is not enough: the relaxed rules see past a
//     franchise prefix, and "Barsoom Adventure Game: Thuvia, Maid of Mars" is not the
//     novel;
//   - an author is shared, by Hardcover's own id or by name, a joint credit
//     ("Robert Louis Stevenson and Lloyd Osbourne") counting for each of its names;
//   - it is in the catalogue's language;
//   - it is the same kind of book: an omnibus, a part or a split volume only
//     ever replaces its own kind.
//
// Most readers wins, and needs twice as many as the record held, and
// betterReadersGain more.
func betterRecord(q recordQuestion) (providers.CatalogueBook, bool) {
	var best providers.CatalogueBook
	found := false
	for _, x := range q.candidates {
		if x.ID == q.current.ID || x.CanonicalID != "" || x.Stray {
			continue
		}
		if x.Readers < 2*q.current.Readers || x.Readers < q.current.Readers+betterReadersGain {
			continue
		}
		if !sameKind(q.current, x) || !x.InLanguage(providers.CatalogueLanguage) {
			continue
		}
		if providers.TitleAgreement(q.title, x.Title) != providers.TitleStated &&
			providers.TitleAgreement(q.current.Title, x.Title) != providers.TitleStated {
			continue
		}
		if !sharesAuthor(q, x) {
			continue
		}
		if !found || x.Readers > best.Readers {
			best, found = x, true
		}
	}
	return best, found
}

// sameKind asks whether two records are the same kind of book.
func sameKind(a, b providers.CatalogueBook) bool {
	return a.Compilation == b.Compilation && a.Partial == b.Partial && a.Split == b.Split
}

// sharesAuthor asks whether the candidate credits anyone the shelf book or
// its record already does.
func sharesAuthor(q recordQuestion, x providers.CatalogueBook) bool {
	ids := map[string]bool{}
	for _, id := range q.authorIDs {
		ids[id] = true
	}
	names := append([]string(nil), q.authors...)
	for _, c := range q.current.Authors {
		ids[c.ID] = c.ID != ""
		names = append(names, c.Name)
	}
	for _, c := range x.Authors {
		if c.ID != "" && ids[c.ID] {
			return true
		}
		for _, theirs := range creditNames(c.Name) {
			for _, n := range names {
				for _, ours := range creditNames(n) {
					if grouping.SamePerson(ours, theirs) {
						return true
					}
				}
			}
		}
	}
	return false
}

// jointCredit splits a credit naming several people: Hardcover can file
// "Robert Louis Stevenson and Lloyd Osbourne" as ONE author. Only for comparing;
// grouping.SplitPeople deliberately leaves "and" alone in names it files.
var jointCredit = regexp.MustCompile(`\s+(?:and|&)\s+`)

func creditNames(name string) []string {
	var out []string
	for _, part := range grouping.SplitPeople([]string{name}) {
		out = append(out, jointCredit.Split(part, -1)...)
	}
	return out
}

// moveToRecord puts a shelf book on another record of the same book, inside
// one transaction, and reports whether it moved.
//
//   - A record nothing holds is claimed, and its facts written stale, so the
//     adoption step that follows writes it onto the book under the same field
//     locks as any other.
//   - A record another shelf book holds is left: two copies of one book are
//     adoption's question, not this one's. Re-read here, since a scan may
//     have moved it since the list was read.
//
// Then every other record the book held is taken off it and aliased to this
// one.
func moveToRecord(ctx context.Context, q *dbq.Queries, work pgtype.UUID, x providers.CatalogueBook) (bool, error) {
	ours, err := q.GetAdoptionState(ctx, dbq.GetAdoptionStateParams{WorkID: work, ProviderCode: x.Provider})
	if err != nil {
		return false, fmt.Errorf("read shelf book: %w", err)
	}
	if !ours.Owned || ours.Fragment {
		return false, nil
	}
	holder, err := q.GetWorkByProviderID(ctx, dbq.GetWorkByProviderIDParams{Scheme: x.Provider, Value: x.ID})
	switch {
	case ingest.NoRows(err):
		if _, err := q.ClaimWorkIdentifier(ctx, dbq.ClaimWorkIdentifierParams{
			WorkID: work, Scheme: x.Provider, Value: x.ID,
		}); err != nil {
			return false, fmt.Errorf("claim record: %w", err)
		}
	case err != nil:
		return false, fmt.Errorf("find the record's book: %w", err)
	case holder.WorkID != work:
		return false, nil
	}
	if err := q.UpsertCatalogueFacts(ctx, catalogueFacts(work, x, true)); err != nil {
		return false, fmt.Errorf("store facts: %w", err)
	}
	left, err := q.DropOtherWorkIdentifiers(ctx, dbq.DropOtherWorkIdentifiersParams{
		WorkID: work, Scheme: x.Provider, Kept: x.ID,
	})
	if err != nil {
		return false, fmt.Errorf("drop the records moved off: %w", err)
	}
	for _, id := range left {
		if err := q.AliasRecord(ctx, dbq.AliasRecordParams{Provider: x.Provider, RecordID: id, SameAs: x.ID}); err != nil {
			return false, fmt.Errorf("alias %s: %w", id, err)
		}
	}
	return true, nil
}

// aliasDuplicates marks each record the shelf moved off as a duplicate of the
// one it moved to, as Hardcover marks its own, so the bibliography pass folds
// it instead of making it into a catalogue entry again. A record that
// Hardcover has since marked itself keeps Hardcover's answer.
func aliasDuplicates(ctx context.Context, q *dbq.Queries, books []providers.CatalogueBook) (int, error) {
	ids := make([]string, 0, len(books))
	for _, b := range books {
		if b.CanonicalID == "" {
			ids = append(ids, b.ID)
		}
	}
	if len(ids) == 0 {
		return 0, nil
	}
	aliases, err := q.ListRecordAliases(ctx, dbq.ListRecordAliasesParams{Provider: catalogueProvider, RecordIds: ids})
	if err != nil {
		return 0, fmt.Errorf("list record aliases: %w", err)
	}
	sameAs := make(map[string]string, len(aliases))
	for _, a := range aliases {
		sameAs[a.RecordID] = a.SameAs
	}
	n := 0
	for i := range books {
		if to, ok := sameAs[books[i].ID]; ok && books[i].CanonicalID == "" {
			books[i].CanonicalID = to
			n++
		}
	}
	return n, nil
}
