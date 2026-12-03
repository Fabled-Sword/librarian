package ingest

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/scanner"
)

// JOINING A BOOK THAT WAS CATALOGUED ONE DISC AT A TIME.
//
// Before the scan folded disc folders into their book, a release of CD1…CD5
// folders was catalogued as five books. Folded now, its files resolve to five
// groupings, which existingGrouping reports as a split directory — and the
// split directory's advice, "split the folder", is exactly wrong here: the
// folder is right and the catalogue is what split it.
//
// So a folded disc set whose files sit in several books is joined into one,
// when — and only when — every one of those books lives entirely inside this
// folder. A book with a file anywhere else is something more than a disc of
// this one, and stays a question for a person. So does one a person has
// corrected: joining it would delete their correction with its edition.
//
// The book that holds the first disc is kept. Each of the others gives up its
// files and what its readers did — a place in CD4 becomes the same moment in
// the whole book, the running time of the discs before it further in — and is
// then deleted, with its work once no other edition holds it.

// discJoiner is what joining asks beyond Querier. Asserted rather than added,
// so the unit-test fakes need not grow six methods they would never call.
type discJoiner interface {
	MaxGroupingOrdinal(ctx context.Context, groupingID pgtype.UUID) (int32, error)
	AbsorbGroupingMembers(ctx context.Context, arg dbq.AbsorbGroupingMembersParams) error
	CarryOpenFlagsToEdition(ctx context.Context, arg dbq.CarryOpenFlagsToEditionParams) error
	DeleteEdition(ctx context.Context, editionID pgtype.UUID) error
	DeleteBareDiscWork(ctx context.Context, workID pgtype.UUID) error
	CarryDiscPositions(ctx context.Context, arg dbq.CarryDiscPositionsParams) error
	RescaleDiscPositions(ctx context.Context, arg dbq.RescaleDiscPositionsParams) error
	CarryDiscBookmarks(ctx context.Context, arg dbq.CarryDiscBookmarksParams) error
	CarryDiscDNF(ctx context.Context, arg dbq.CarryDiscDNFParams) error
	CarryDiscFinished(ctx context.Context, arg dbq.CarryDiscFinishedParams) error
}

var _ discJoiner = (*dbq.Queries)(nil)

// Stretch is one of the books a whole book was catalogued as: a disc, or a
// part.
type Stretch struct {
	Grouping, Edition pgtype.UUID
	// Offset is the running time of every file before this book's first.
	Offset float64
	// Last says this book holds the whole book's final file.
	Last bool
}

// StretchJoiner is what joining asks of the database.
type StretchJoiner interface {
	discJoiner
	GetPrimaryWorkForEdition(ctx context.Context, editionID pgtype.UUID) (pgtype.UUID, error)
}

// joinDiscs joins the books a folded disc set was split into, and says
// whether it did. False with no error is "not this function's to join".
func (in *Ingester) joinDiscs(ctx context.Context, d scanner.DirectoryScan, files []scanner.MediaFile) (bool, error) {
	q, ok := in.Q.(discJoiner)
	if !ok || !d.Discs || d.AbsDir == "" {
		return false, nil
	}

	// The books, in the order their files play.
	var books []*Stretch
	byGrouping := map[[16]byte]*Stretch{}
	var elapsed, total float64
	for _, f := range files {
		total += f.Probe.DurationSeconds
	}
	for i, f := range files {
		here := elapsed
		elapsed += f.Probe.DurationSeconds
		if f.ContentHash == "" {
			continue
		}
		rows, err := in.Q.ListGroupingsForContentHash(ctx, f.ContentHash)
		if err != nil {
			return false, fmt.Errorf("look up grouping for %s: %w", f.RelPath, err)
		}
		if len(rows) == 0 {
			continue
		}
		row := rows[0]
		b, seen := byGrouping[row.BookGrouping.ID.Bytes]
		if !seen {
			b = &Stretch{Grouping: row.BookGrouping.ID, Edition: row.BookGrouping.EditionID, Offset: here}
			byGrouping[row.BookGrouping.ID.Bytes] = b
			books = append(books, b)
		}
		if i == len(files)-1 {
			b.Last = true
		}
	}
	if len(books) < 2 || total <= 0 {
		return false, nil
	}

	// Every one of them wholly inside this folder, and none corrected by hand
	// but the one that is kept.
	dir := strings.TrimSuffix(d.AbsDir, "/")
	for i, b := range books {
		rows, err := in.Q.ListGroupingMemberPlacement(ctx, dbq.ListGroupingMemberPlacementParams{
			GroupingID: b.Grouping, Dir: dir,
		})
		if err != nil {
			return false, fmt.Errorf("place disc book: %w", err)
		}
		for _, r := range rows {
			if !r.FiledHere || r.FiledElsewhere {
				return false, nil
			}
		}
		if i == 0 {
			continue
		}
		edited, err := in.Q.GroupingHandEdited(ctx, b.Grouping)
		if err != nil {
			return false, fmt.Errorf("check corrections: %w", err)
		}
		if edited {
			return false, nil
		}
	}

	sj, ok := in.Q.(StretchJoiner)
	if !ok {
		return false, nil
	}
	if err := JoinStretches(ctx, sj, books, total, func(work pgtype.UUID) error {
		return q.DeleteBareDiscWork(ctx, work)
	}); err != nil {
		return false, fmt.Errorf("join discs: %w", err)
	}
	keep := books[0]
	// The kept book's "split directory" card, if an earlier scan of this
	// folder raised one, is answered now.
	in.withdrawAlertOfKind(ctx, keep.Edition, "grouping", "split_directory")
	in.log().Info("ingest: joined a book that was catalogued one disc at a time",
		"dir", d.Dir, "books", len(books), "kept", db.UUIDString(keep.Edition))
	return true, nil
}

// JoinStretches joins books that are stretches of one book into the first of
// them, in the order given: each of the others gives up its files, appended in
// turn, and what its readers did — a place in a later stretch becomes the same
// moment in the whole book, the running time of the stretches before it
// further in — and its edition is then deleted. leave is told each departed
// edition's work, which is the caller's to keep, remove or fold.
//
// total is the whole book's running time and must be known: a place cannot be
// carried into a book of unknown length.
func JoinStretches(ctx context.Context, q StretchJoiner, books []*Stretch, total float64, leave func(work pgtype.UUID) error) error {
	if len(books) < 2 || total <= 0 {
		return fmt.Errorf("nothing to join: %d book(s), %.0fs in all", len(books), total)
	}
	keep := books[0]
	for _, b := range books[1:] {
		carry := func(what string, err error) error {
			if err != nil {
				return fmt.Errorf("carry %s: %w", what, err)
			}
			return nil
		}
		if err := carry("places", q.CarryDiscPositions(ctx, dbq.CarryDiscPositionsParams{
			ToEdition: keep.Edition, FromEdition: b.Edition, OffsetSeconds: b.Offset, TotalSeconds: total,
		})); err != nil {
			return err
		}
		if err := carry("bookmarks", q.CarryDiscBookmarks(ctx, dbq.CarryDiscBookmarksParams{
			ToEdition: keep.Edition, FromEdition: b.Edition, OffsetSeconds: b.Offset,
		})); err != nil {
			return err
		}
		if err := carry("did-not-finish", q.CarryDiscDNF(ctx, dbq.CarryDiscDNFParams{
			ToEdition: keep.Edition, FromEdition: b.Edition,
		})); err != nil {
			return err
		}
		if b.Last {
			if err := carry("finished", q.CarryDiscFinished(ctx, dbq.CarryDiscFinishedParams{
				ToEdition: keep.Edition, FromEdition: b.Edition,
			})); err != nil {
				return err
			}
		}

		max, err := q.MaxGroupingOrdinal(ctx, keep.Grouping)
		if err != nil {
			return err
		}
		if err := q.AbsorbGroupingMembers(ctx, dbq.AbsorbGroupingMembersParams{
			TargetID: keep.Grouping, SourceID: b.Grouping, OrdinalOffset: max + 1,
		}); err != nil {
			return fmt.Errorf("move files: %w", err)
		}

		work, err := q.GetPrimaryWorkForEdition(ctx, b.Edition)
		if err != nil && !NoRows(err) {
			return err
		}
		// The joined disc's flags were about the book it is now part of.
		if err := q.CarryOpenFlagsToEdition(ctx, dbq.CarryOpenFlagsToEditionParams{
			ToEdition: keep.Edition, FromEdition: b.Edition,
		}); err != nil {
			return fmt.Errorf("carry the joined book's flags: %w", err)
		}
		if err := q.DeleteEdition(ctx, b.Edition); err != nil {
			return fmt.Errorf("remove the joined book: %w", err)
		}
		if work.Valid {
			if err := leave(work); err != nil {
				return err
			}
		}
	}
	return q.RescaleDiscPositions(ctx, dbq.RescaleDiscPositionsParams{
		EditionID: keep.Edition, TotalSeconds: total,
	})
}
