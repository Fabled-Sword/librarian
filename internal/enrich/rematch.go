package enrich

import (
	"context"
	"fmt"
	"path"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/filing"
	"github.com/Fabled-Sword/librarian/internal/grouping"
	"github.com/Fabled-Sword/librarian/internal/ingest"
	"github.com/Fabled-Sword/librarian/internal/pathx"
	"github.com/Fabled-Sword/librarian/internal/providers"
)

// Rematch is what one book's "look it up again" did.
//
// Reported field by field rather than as a sentence, because the interesting
// answer is usually the combination: a book whose title was restored but which
// still matched nothing has told the person something quite different from one
// where neither happened.
type Rematch struct {
	// TitleRestored says the folder's name was written back over a title a
	// provider had left. False when the title already agreed with the folder,
	// when a person has locked it, or when the files could not say.
	TitleRestored bool   `json:"title_restored"`
	Title         string `json:"title"`
	// Outcome is one of: matched, joined, held, nothing, already_matched.
	Outcome string `json:"outcome"`
	// Why explains a hold — the same reasons the adoption pass cards.
	Why string `json:"why,omitempty"`
	// LockedFields names the fields holding a `locked` hold up, so the dialog
	// can say which padlock to open rather than "a field".
	LockedFields []string `json:"locked_fields,omitempty"`
	// AuthorsDue is how many of this book's authors were made due for a fresh
	// bibliography read, which is what happens when nothing local could match.
	AuthorsDue int `json:"authors_due"`
	// SetAside is the ISBNs and ASINs a person's "Read it again" took off the
	// copy because they named the record it left, so the person is
	// told why it did not go straight back.
	SetAside []string `json:"set_aside,omitempty"`
}

// Rematch outcomes, as the API and the dialog spell them.
const (
	RematchMatched        = "matched"
	RematchJoined         = "joined"
	RematchHeld           = "held"
	RematchNothing        = "nothing"
	RematchAlreadyMatched = "already_matched"
)

// RematchBook does, for one book and on demand, the two steps that book needs
// after its provider match was taken back.
//
// Detaching alone reverses a match and leaves the person with no way to ask
// for a new one: `reverify`/`planOwned` only reach an author whose bibliography is
// DUE, and for a book whose title the wrong match overwrote nothing can match
// it until a scan has written the folder's name back. Detach → scan → lookup,
// all three on a schedule, and none of it visible from the book.
//
// SO THIS IS NOT A PROVIDER CALL, which is the thing that makes it a button
// rather than a job. Every record the provider had for this author is already
// stored — that is what the bibliography pass did — so the "lookup" a single
// book needs is entirely local: restate the title from the folder, then run the
// SAME match and adoption the scheduled pass runs, for this one work. It is
// therefore fast, it cannot be rate-limited, and it works with the provider
// unreachable.
//
// The one thing it cannot do is invent a record nobody has fetched. A book
// whose author has never been read has nothing local to match, and rather than
// reporting a bare failure it marks those authors due, so the next lookup
// reaches them instead of waiting their turn. That is the honest answer to
// "nothing happened": something will, and here is what.
func (s *Service) RematchBook(ctx context.Context, editionID pgtype.UUID) (Rematch, error) {
	return s.rematchBook(ctx, editionID, true)
}

// rematchBook is RematchBook, with the folder's title restated first or not.
// Not, for a book just read again from its own files: its title is
// what the file says, and the folder is where the mislabel lives.
func (s *Service) rematchBook(ctx context.Context, editionID pgtype.UUID, restateTitle bool) (Rematch, error) {
	var out Rematch

	workID, err := s.Q.GetPrimaryWorkForEdition(ctx, editionID)
	if err != nil {
		return out, fmt.Errorf("find work: %w", err)
	}
	row, err := s.Q.GetWorkAwaitingCatalogue(ctx, dbq.GetWorkAwaitingCatalogueParams{
		WorkID: workID, ProviderCode: catalogueProvider,
	})
	if err != nil {
		return out, fmt.Errorf("read work: %w", err)
	}
	out.Title = row.Title
	if row.Matched {
		// Already linked. Not an error and not a no-op reported as success:
		// the caller is told, and the dialog offers the detach instead.
		out.Outcome = RematchAlreadyMatched
		return out, nil
	}

	// THE TITLE FIRST, because it is what the match pairs on. A work still
	// wearing the title its wrong match wrote has nothing for the right record
	// to pair with, which is the The Time Machine case and the reason the
	// automatic repair takes three passes.
	if title, ok := s.filedTitle(ctx, editionID); ok && restateTitle {
		n, err := s.Q.RefreshWorkTitleIfUnlocked(ctx, dbq.RefreshWorkTitleIfUnlockedParams{
			WorkID: workID, Title: title, SortTitle: grouping.NormalizeTitle(title),
		})
		if err != nil {
			return out, fmt.Errorf("restore title: %w", err)
		}
		// The lock is honoured by the statement, so a title a person set is
		// left alone — and then THEIR title is what the match pairs on, which
		// is right: they know what the book is.
		if n > 0 {
			out.TitleRestored, out.Title = true, title
		}
	}

	candidates, err := s.matchCandidates(ctx, row.AuthorIds)
	if err != nil {
		return out, err
	}
	identifiedAs, candidates, err := s.withoutRefused(ctx, workID, out.Title, row.IdentifiedAs, candidates)
	if err != nil {
		return out, err
	}
	target, ok := matchCatalogue(out.Title, identifiedAs, candidates)
	if !ok {
		out.Outcome = RematchNothing
		out.AuthorsDue = s.markAuthorsDue(ctx, workID)
		return out, nil
	}

	var outcome adoption
	var hold holdup
	if err := s.inTx(ctx, func(q *dbq.Queries) error {
		var err error
		outcome, hold, err = adopt(ctx, q, workID, target)
		return err
	}); err != nil {
		return out, fmt.Errorf("adopt: %w", err)
	}

	switch outcome {
	case adopted:
		out.Outcome = RematchMatched
	case joined:
		out.Outcome = RematchJoined
	case held:
		out.Outcome, out.Why, out.LockedFields = RematchHeld, string(hold.why), hold.fields
		if hold.why != heldFragment {
			s.cardHeld(ctx, workID, hold)
		}
		// A held book has no link, so the local catalogue had nothing it could
		// give this book. Its authors are worth re-reading for the same reason
		// as the no-match case above.
		out.AuthorsDue = s.markAuthorsDue(ctx, workID)
		return out, nil
	}
	s.withdrawCard(ctx, workID)

	// THE VALUES, NOW. The adoption above wrote the link; this writes what the
	// link entitles the book to. Leaving it for the scheduled pass would mean
	// the person presses the button, is told it matched, and sees the old title
	// until some later hour.
	if err := s.applyOne(ctx, workID); err != nil {
		// The link is the decision and it is already made. A record that could
		// not be written now is still marked unapplied, so the next adoption
		// pass writes it; the button reports success because the match — the
		// thing the person asked for — happened.
		s.log().Warn("enrich: matched a book but could not write its record yet",
			"work", workID, "err", err)
	}
	if fresh, err := s.Q.GetWorkAwaitingCatalogue(ctx, dbq.GetWorkAwaitingCatalogueParams{
		WorkID: workID, ProviderCode: catalogueProvider,
	}); err == nil {
		out.Title = fresh.Title
	}
	return out, nil
}

// applyOne writes one work's stored provider record onto it.
//
// applyStored's body for a single work. Not a call into applyStored with a
// filter, because that one pages the whole shelf by cursor and a button must
// not: one work, one transaction, and a book whose record is missing is not an
// error here — a match with nothing to apply is a match.
func (s *Service) applyOne(ctx context.Context, workID pgtype.UUID) error {
	r, err := s.Q.GetCatalogueUnappliedForWork(ctx, workID)
	if err != nil {
		if ingest.NoRows(err) {
			return nil
		}
		return fmt.Errorf("read stored record: %w", err)
	}
	b, err := providers.CatalogueBookFromRecord(r.ProviderCode, r.Payload)
	if err != nil {
		return fmt.Errorf("read stored record: %w", err)
	}
	return s.inTx(ctx, func(q *dbq.Queries) error {
		if err := applyBook(ctx, q, r.WorkID, b); err != nil {
			return fmt.Errorf("apply %q: %w", b.Title, err)
		}
		return q.MarkCatalogueApplied(ctx, r.WorkID)
	})
}

// markAuthorsDue makes a book's authors due for a fresh bibliography read,
// reporting how many. Best-effort: it improves the next automatic pass and
// nothing the caller did depends on it.
func (s *Service) markAuthorsDue(ctx context.Context, workID pgtype.UUID) int {
	n, err := s.Q.MarkAuthorsOfWorkBibliographyDue(ctx, workID)
	if err != nil {
		s.log().Warn("enrich: could not make a book's authors due", "work", workID, "err", err)
		return 0
	}
	return int(n)
}

// filedTitle is what the FOLDER calls this book, from the paths already
// recorded — no disk access.
//
// Through grouping.ParseName, which is the same function the scanner's
// BookTitle uses on the same string, so the button and a scan cannot derive
// different titles from one folder. (That divergence is a defect this codebase
// has had twice: once when ingest and the grouping engine each parsed the name,
// and once when a title kept its series position and year.)
func (s *Service) filedTitle(ctx context.Context, editionID pgtype.UUID) (string, bool) {
	rows, err := s.Q.ListEditionFiledDirs(ctx, editionID)
	if err != nil {
		s.log().Warn("enrich: could not read where a book is filed", "edition", editionID, "err", err)
		return "", false
	}
	dirs := make([]string, 0, len(rows))
	roots := map[string]bool{}
	for _, r := range rows {
		dirs = append(dirs, r.Dir)
		roots[r.Root] = true
	}
	folder := filing.CommonDir(dirs)
	if folder == "" {
		return "", false
	}
	// REFUSED when the answer is the library root or above it. Files that
	// disagree about which folder they are in — a mislabeled copy inside
	// another book's directory — have a common prefix that walks up past the
	// book, and a title taken from there would name the shelf, not the book.
	// One root, too: a book whose files span two roots cannot be placed.
	if len(roots) != 1 {
		return "", false
	}
	for root := range roots {
		if !pathx.Under(folder, root) {
			return "", false
		}
	}
	leaf := path.Base(folder)
	title := grouping.ParseName(leaf).Title
	if title == "" {
		title = strings.TrimSpace(leaf)
	}
	if title == "" {
		return "", false
	}
	return title, true
}
