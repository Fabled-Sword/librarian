package enrich

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/grouping"
	"github.com/Fabled-Sword/librarian/internal/providers"
)

// EVERY BOOK'S HARDCOVER BOOK AND EDITION.
//
// A reader's status is sent against a Hardcover book and their progress
// against a Hardcover edition, so before anything can sync each edition on
// the shelf has to know both. This pass works them out and stores the answer
// in hardcover_links — or why there is none. It never guesses:
//
//   - The BOOK comes from the edition's own ASIN or ISBN, when Hardcover holds
//     one, and otherwise from the catalogue's match for its work (adoption,
//     which already matches title and author strictly — not repeated here).
//     When those two disagree, or the identifiers name two books, the edition
//     is AMBIGUOUS and a person picks.
//   - The EDITION is the identifier's own edition when its format fits ours,
//     and otherwise the book's default audio or ebook edition.
//   - Nothing naming a book is UNMATCHED, with the reason, shown on the book.
//
// A person's pick is stored with chosen_by and never re-derived over.

// HardcoverLinker is what the pass asks Hardcover. Nil skips the pass.
type HardcoverLinker interface {
	EditionsByIdentifiers(ctx context.Context, asin, isbn13, isbn10 string) ([]providers.HardcoverEdition, error)
	BookDefaults(ctx context.Context, bookID int) (audio, ebook int, found bool, err error)
}

// linksPerRun bounds one pass. Up to two calls an edition, paced with every
// other Hardcover call; the rest are picked up next run.
const linksPerRun = 150

// HardcoverReport is what one linking pass did.
type HardcoverReport struct {
	Started     time.Time `json:"started"`
	Finished    time.Time `json:"finished"`
	Considered  int       `json:"considered"`
	Linked      int       `json:"linked"`
	WithEdition int       `json:"with_edition"`
	Unmatched   int       `json:"unmatched"`
	Ambiguous   int       `json:"ambiguous"`
	// Settled counts ambiguous editions linked to the book their own
	// identifier names, once it proved the catalogue's book by title and
	// author.
	Settled int `json:"settled"`
	Reach
}

// hardcoverLink is one edition's answer.
type hardcoverLink struct {
	State   string // linked | unmatched | ambiguous
	Book    int
	Edition int
	How     string // asin | isbn | default | book
	Reason  string
	// Named is the one book the identifiers name when it is not the
	// catalogue's: what settleNamed asks Hardcover about.
	Named int
}

// pickHardcoverBook decides the book, and the edition when an identifier
// named one in our format, from what Hardcover said about the identifiers and
// the catalogue's match. The default-edition fallback is the caller's, since
// it needs the chosen book.
func pickHardcoverBook(format string, workBook int, hits []providers.HardcoverEdition, hadIdentifiers bool) hardcoverLink {
	books := map[int]bool{}
	for _, h := range hits {
		books[h.BookID] = true
	}
	book := 0
	switch {
	case len(books) > 1 && books[workBook]:
		// The identifiers name several books; the catalogue says which.
		book = workBook
	case len(books) > 1:
		return hardcoverLink{State: "ambiguous",
			Reason: fmt.Sprintf("Its ISBN and ASIN name %d different Hardcover books.", len(books))}
	case len(books) == 1:
		for b := range books {
			book = b
		}
		if workBook != 0 && book != workBook {
			return hardcoverLink{State: "ambiguous", Named: book, Reason: fmt.Sprintf(
				"Its ISBN or ASIN names Hardcover book %d, but the catalogue matched it to book %d.", book, workBook)}
		}
	default:
		book = workBook
	}
	if book == 0 {
		reason := "It has no ISBN or ASIN, and the catalogue has not matched it to a Hardcover book."
		if hadIdentifiers {
			reason = "Hardcover holds none of its ISBNs or ASINs, and the catalogue has not matched it to a Hardcover book."
		}
		return hardcoverLink{State: "unmatched", Reason: reason}
	}

	out := hardcoverLink{State: "linked", Book: book, How: "book"}
	best := -1
	for _, h := range hits {
		if h.BookID != book {
			continue
		}
		if r := formatRank(format, h.ReadingFormat); r > best && r > 0 {
			best, out.Edition, out.How = r, h.ID, h.Via
		}
	}
	return out
}

// formatRank is how well a Hardcover reading format fits our edition's; 0 is
// not at all. An audiobook wants Listened; an ebook wants Ebook, then a
// Read-or-Both edition, which is the same text.
func formatRank(format string, rf int) int {
	if format == "audiobook" {
		switch rf {
		case providers.HardcoverFormatListened:
			return 2
		case providers.HardcoverFormatBoth:
			return 1
		}
		return 0
	}
	switch rf {
	case providers.HardcoverFormatEbook:
		return 3
	case providers.HardcoverFormatBoth:
		return 2
	case providers.HardcoverFormatRead:
		return 1
	}
	return 0
}

// LinkHardcover works out the Hardcover book and edition of every edition due
// a look.
func (s *Service) LinkHardcover(ctx context.Context) (rep HardcoverReport) {
	rep.Started = time.Now()
	defer func() { rep.Finished = time.Now() }()
	if s.Hardcover == nil {
		rep.Unconfigured = true
		return rep
	}

	rows, err := s.Q.ListEditionsToLinkHardcover(ctx, linksPerRun)
	if err != nil {
		rep.Error = fmt.Sprintf("list editions: %v", err)
		return rep
	}
	rep.Considered = len(rows)

	for _, r := range rows {
		if ctx.Err() != nil {
			rep.Error = ctx.Err().Error()
			return rep
		}
		workBook, _ := strconv.Atoi(r.WorkBook)
		hadIdentifiers := r.Asin != "" || r.Isbn13 != "" || r.Isbn10 != ""

		var hits []providers.HardcoverEdition
		if hadIdentifiers {
			hits, err = s.Hardcover.EditionsByIdentifiers(ctx, r.Asin, r.Isbn13, r.Isbn10)
			if err != nil {
				if rep.failed(err) {
					return rep
				}
				continue
			}
			rep.answered()
		}

		link := pickHardcoverBook(r.Format, workBook, hits, hadIdentifiers)
		if link.State == "ambiguous" && link.Named != 0 {
			settled, ok, err := s.settleNamed(ctx, r, workBook, link.Named, hits)
			if err != nil {
				if rep.failed(err) {
					return rep
				}
				continue
			}
			if ok {
				link = settled
				rep.Settled++
			}
		}
		if link.State == "linked" && link.Edition == 0 {
			audio, ebook, found, err := s.Hardcover.BookDefaults(ctx, link.Book)
			if err != nil {
				if rep.failed(err) {
					return rep
				}
				continue
			}
			rep.answered()
			def := ebook
			if r.Format == "audiobook" {
				def = audio
			}
			if found && def != 0 {
				link.Edition, link.How = def, "default"
			}
		}

		if err := s.Q.UpsertHardcoverLink(ctx, linkParams(r.EditionID, link)); err != nil {
			s.log().Warn("enrich: could not store a hardcover link", "edition", r.EditionID, "err", err)
			continue
		}
		switch link.State {
		case "linked":
			rep.Linked++
			if link.Edition != 0 {
				rep.WithEdition++
			}
		case "ambiguous":
			rep.Ambiguous++
		default:
			rep.Unmatched++
		}
	}
	return rep
}

// ONE BOOK, TWO RECORDS. Waterloo's own ISBN names Hardcover
// 434434 — "Waterloo", Erckmann-Chatrian, 3,663 readers — while the
// catalogue matched it to 2780484, a record of the same book with 2 readers and
// no date. Seven books on the shelf sat "ambiguous" like this, synced nowhere,
// each with a card asking a person a question the records answer.
//
// So the book the identifiers name is asked about, and when it IS the
// catalogue's book — the title agreeing as stated, and an author in common —
// the edition is linked by its own identifier. Hardcover's own duplicate
// pointer settles it the same way, toward whichever record Hardcover calls
// the book. A different title stays ambiguous: Tarzan of the Apes Prime carries
// Tarzan of the Apes' ISBN, and there the catalogue is right and the file wrong.
// Settled automatically rather than by a person picking each one.

// hardcoverBooks is the part of the provider client that reads one book.
// Asked by assertion, so a test linker need not grow it.
type hardcoverBooks interface {
	BookByID(ctx context.Context, provider, id string) (providers.CatalogueBook, bool, error)
}

// settleNamed answers an edition whose identifiers name one Hardcover book
// and the catalogue another, when the two are the same book.
func (s *Service) settleNamed(ctx context.Context, r dbq.ListEditionsToLinkHardcoverRow,
	workBook, named int, hits []providers.HardcoverEdition) (hardcoverLink, bool, error) {
	books, ok := s.Hardcover.(hardcoverBooks)
	if !ok {
		return hardcoverLink{}, false, nil
	}
	book, found, err := books.BookByID(ctx, "hardcover", strconv.Itoa(named))
	if err != nil || !found {
		return hardcoverLink{}, false, err
	}
	switch {
	case book.CanonicalID == strconv.Itoa(workBook):
		// Hardcover itself calls the catalogue's record the book, and the
		// identifier's a copy of it: the catalogue's book, its default edition
		// in our format.
		link := hardcoverLink{State: "linked", Book: workBook, How: "book"}
		audio, ebook, found, err := s.Hardcover.BookDefaults(ctx, workBook)
		if err != nil {
			return hardcoverLink{}, false, err
		}
		def := ebook
		if r.Format == "audiobook" {
			def = audio
		}
		if found && def != 0 {
			link.Edition, link.How = def, "default"
		}
		return link, true, nil
	case sameBookAsWork(book, r.WorkTitle, r.WorkAuthors):
		return pickHardcoverBook(r.Format, named, hits, true), true, nil
	}
	return hardcoverLink{}, false, nil
}

// sameBookAsWork says a provider book is the catalogue work's book by what
// both say of themselves: the title as stated, and an author in common.
func sameBookAsWork(book providers.CatalogueBook, title string, authors []string) bool {
	if providers.TitleAgreement(title, book.Title) != providers.TitleStated {
		return false
	}
	for _, c := range book.Authors {
		for _, a := range authors {
			if grouping.SamePerson(c.Name, a) {
				return true
			}
		}
	}
	return false
}

func linkParams(edition pgtype.UUID, l hardcoverLink) dbq.UpsertHardcoverLinkParams {
	p := dbq.UpsertHardcoverLinkParams{EditionID: edition, State: l.State, How: l.How, Reason: l.Reason}
	if l.Book != 0 {
		b := int32(l.Book)
		p.BookID = &b
	}
	if l.Edition != 0 {
		e := int32(l.Edition)
		p.EditionHcID = &e
	}
	return p
}

// HardcoverDefaultEdition is the edition of a Hardcover book that fits a
// format — its default audio or ebook edition — for a person's pick, which
// names only the book. 0, nil when Hardcover names none or no linker is set.
func (s *Service) HardcoverDefaultEdition(ctx context.Context, bookID int, format string) (int, error) {
	if s.Hardcover == nil {
		return 0, nil
	}
	audio, ebook, found, err := s.Hardcover.BookDefaults(ctx, bookID)
	if err != nil || !found {
		return 0, err
	}
	if format == "audiobook" {
		return audio, nil
	}
	return ebook, nil
}

// hardcoverAccounts is the part of the provider client that talks to
// Hardcover as a reader. Asked of the linker by assertion, so a test
// linker need not grow it.
type hardcoverAccounts interface {
	HardcoverMe(ctx context.Context, token string) (providers.HardcoverUser, error)
}

// HardcoverMe is who a reader's own Hardcover token belongs to. The API
// reaches the provider client through this service, as it does for picks.
func (s *Service) HardcoverMe(ctx context.Context, token string) (providers.HardcoverUser, error) {
	a, ok := s.Hardcover.(hardcoverAccounts)
	if !ok {
		return providers.HardcoverUser{}, providers.ErrUnconfigured
	}
	return a.HardcoverMe(ctx, token)
}
