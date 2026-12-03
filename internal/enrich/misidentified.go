package enrich

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/grouping"
	"github.com/Fabled-Sword/librarian/internal/ingest"
)

// RematchMisidentified takes one book off a record that describes a different
// book, credits it to the authors its own file names, and looks it up again.
//
// CheckFileTitles finds these: a book whose own file and folder both name
// another author and another book than its record (matchedTheWrongBook). For
// example an EPUB whose OPF says Twenty Years After by Alexandre Dumas, sharing
// a work with The Hunting of the Snark audiobook.
//
// A NEW WORK, NOT A DETACH. The record is usually right for somebody: here it
// is the audiobook's, and detaching the work would take The Hunting of the
// Snark away from the one edition it describes. So the edition leaves the work, and the
// work is removed only if nothing else holds it — the same RepointEditionWork
// and removeWork an adoption's join uses, in reverse.
//
// THE NEW WORK SAYS ONLY WHAT IS KNOWN. Its title is the folder's, with no
// provenance, so it reads as derived; its authors are the file's, stamped
// `filetag`. Then RematchBook runs the same local match the book's own button
// does: a match gives the book its real record, and no match makes those
// authors due for a bibliography read, so the next lookup can. Nothing on disk
// is touched: the book's files stay where the program that filed them put them.
func (s *Service) RematchMisidentified(ctx context.Context, editionID pgtype.UUID, fileAuthors []string) error {
	var names []string
	for _, a := range fileAuthors {
		if a = strings.TrimSpace(a); a != "" {
			names = append(names, a)
		}
	}
	if len(names) == 0 {
		// The check only sends a book whose file names somebody. Refused here
		// too, because a work with no author is one nothing can match.
		return fmt.Errorf("no authors to credit the book to")
	}
	title, ok := s.filedTitle(ctx, editionID)
	if !ok {
		return fmt.Errorf("the book's folder does not give it a title")
	}

	if err := s.inTx(ctx, func(q *dbq.Queries) error {
		old, err := ownWork(ctx, q, editionID, title, names)
		if err != nil {
			return err
		}
		return removeWork(ctx, q, old)
	}); err != nil {
		return err
	}

	r, err := s.RematchBook(ctx, editionID)
	if err != nil {
		// The book is off the wrong record, which was the harm; the lookup is
		// what the next automatic pass does anyway. Reported, not undone.
		return fmt.Errorf("taken off the wrong record, but looking it up again failed: %w", err)
	}
	s.log().Info("enrich: a book was taken off a record describing another book",
		"edition", editionID, "title", r.Title, "outcome", r.Outcome, "authors_due", r.AuthorsDue)
	return nil
}

// ownWork moves an edition off its work onto a new one titled from its own
// folder and credited to the authors its own file names, with those authors
// stamped as the file's. The old work is returned for the caller to decide
// about: whether it may go is not the same question for every caller.
func ownWork(ctx context.Context, q *dbq.Queries, editionID pgtype.UUID, title string, names []string) (pgtype.UUID, error) {
	old, err := q.GetPrimaryWorkForEdition(ctx, editionID)
	if err != nil {
		return old, fmt.Errorf("find work: %w", err)
	}
	work, err := q.CreateWork(ctx, dbq.CreateWorkParams{
		Title: title, SortTitle: grouping.NormalizeTitle(title),
	})
	if err != nil {
		return old, fmt.Errorf("create work: %w", err)
	}
	if err := q.RepointEditionWork(ctx, dbq.RepointEditionWorkParams{EditionID: editionID, WorkID: work.ID}); err != nil {
		return old, fmt.Errorf("repoint edition: %w", err)
	}
	if err := ingest.AddAuthors(ctx, q, work.ID, names); err != nil {
		return old, err
	}
	ref := "content-file"
	if _, err := q.UpsertFieldProvenance(ctx, dbq.UpsertFieldProvenanceParams{
		EntityKind: "work", EntityID: work.ID, FieldName: "authors",
		SourceKind: "filetag", SourceRef: &ref,
	}); err != nil {
		return old, fmt.Errorf("record where the authors came from: %w", err)
	}
	return old, nil
}
