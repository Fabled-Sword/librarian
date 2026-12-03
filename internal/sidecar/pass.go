package sidecar

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
)

// Lister is the pass's own read: which books to describe.
type Lister interface {
	Querier
	ListEditionsNeedingSidecar(context.Context) ([]pgtype.UUID, error)
}

// Summary is what a pass over the library did.
type Summary struct {
	// Books considered — every edition with a confirmed grouping.
	Books int `json:"books"`
	// Wrote is how many sidecars were created or changed. On a settled library
	// this is 0, and that is the number worth watching: it says the tree already
	// describes itself.
	Wrote int `json:"wrote"`
	// Unchanged is how many already said exactly the right thing.
	Unchanged int `json:"unchanged"`
	// Skipped is how many could not be described — no decided file set, or files
	// in more than one folder. Not failures: they are books the catalogue does
	// not yet know enough about, and each names its reason.
	Skipped int `json:"skipped"`
	// Failed is how many hit disk or database trouble. Any number above zero is
	// worth a person's attention, which is why it is counted apart from Skipped.
	Failed int `json:"failed"`
	// Refusals names them, so the operator gets a list rather than a count: a
	// report that says "27 refused" without saying which is a report you
	// cannot act on.
	Refusals []Refusal `json:"refusals,omitempty"`
}

// Refusal is one book the pass did not describe, and why.
type Refusal struct {
	EditionID string `json:"edition_id"`
	Why       string `json:"why"`
	// Failed separates "this book is not ready" from "something went wrong".
	Failed bool `json:"failed"`
}

// maxRefusals caps the list so one badly-configured library cannot return a
// response the size of the catalogue. The counts stay exact; only the naming is
// capped, and the summary says so by the counts exceeding the list.
const maxRefusals = 200

// Refresh describes every book the catalogue knows enough about, writing only
// what has changed.
//
// ONE BOOK'S TROUBLE IS NOT THE PASS'S. A book with files in two folders, or a
// folder that cannot be written, is recorded and the pass continues — because
// the alternative is that the first bad book stops the other 300 from being
// described, which is the opposite of what an export is for. Only a failure to
// LIST the books ends it, since then there is nothing to iterate.
func Refresh(ctx context.Context, q Lister, logger *slog.Logger) (Summary, error) {
	if logger == nil {
		logger = slog.Default()
	}
	ids, err := q.ListEditionsNeedingSidecar(ctx)
	if err != nil {
		return Summary{}, fmt.Errorf("sidecar: list books: %w", err)
	}

	var sum Summary
	for _, id := range ids {
		// Checked every iteration rather than only at the top: a pass over the
		// whole library is long enough for the request behind it to be gone, and
		// continuing to write files for a caller that has left is work nobody
		// asked for any more.
		if err := ctx.Err(); err != nil {
			return sum, err
		}
		sum.Books++

		d, err := Describe(ctx, q, id)
		if err != nil {
			// ErrNothingDecided is the ordinary shape of a library mid-catalogue,
			// not a fault. The list already filters to confirmed groupings, so
			// reaching it here means the grouping has no members at all.
			sum.note(&sum.Skipped, id, err, false)
			continue
		}
		switch out, err := Write(d.Dir, d.Book); {
		case errors.Is(err, ErrNotMergeable):
			// Another program's file, left as it is on purpose: not a fault.
			sum.note(&sum.Skipped, id, err, false)
		case err != nil:
			logger.Error("sidecar: could not describe a book",
				"edition", db.UUIDString(id), "dir", d.Dir, "err", err)
			sum.note(&sum.Failed, id, err, true)
		case out == Wrote:
			sum.Wrote++
		default:
			sum.Unchanged++
		}
	}
	logger.Info("sidecar: described the library",
		"books", sum.Books, "wrote", sum.Wrote, "unchanged", sum.Unchanged,
		"skipped", sum.Skipped, "failed", sum.Failed)
	return sum, nil
}

func (s *Summary) note(counter *int, id pgtype.UUID, err error, failed bool) {
	*counter++
	if len(s.Refusals) >= maxRefusals {
		return
	}
	s.Refusals = append(s.Refusals, Refusal{
		EditionID: db.UUIDString(id),
		Why:       reason(err),
		Failed:    failed,
	})
}

// reason is the sentence an operator reads. ErrNothingDecided gets its own
// wording because it is the one they will see most and "nothing has decided
// which files are this book" is the actual state of affairs.
func reason(err error) string {
	if errors.Is(err, ErrNothingDecided) {
		return "Nothing has decided which files are this book yet."
	}
	if errors.Is(err, ErrSharedFolder) {
		return "Another book shares this book's folder, so one metadata.opf there would speak for both."
	}
	if errors.Is(err, ErrNotMergeable) {
		return "Another program's metadata.opf is here, in a shape nothing can be added to safely, so it is left as it is."
	}
	return err.Error()
}
