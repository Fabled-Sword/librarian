package enrich

import (
	"context"
	"fmt"
	"regexp"
	"slices"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/grouping"
	"github.com/Fabled-Sword/librarian/internal/ingest"
)

// AN AUDIOBOOK SOLD IN PARTS IS ONE BOOK.
//
// GraphicAudio publishes a long novel as separate volumes — `1, part 1 - The
// Princess of Mars (1 of 3)` to `(3 of 3)` — and each is catalogued as a book of
// its own, so the shelf would hold three thirds of Barsoom and no Barsoom.
// Joining them belongs in one book entry, and is not something most people
// should ever be asked to do by hand.
//
// So a FULL SET of an audiobook is joined without asking: every part from 1 to
// N on the shelf, once each, by one author, under one edition marker, in one
// library, sharing a title once the part is taken out or a place in a series
// (partSets). Part 1 is kept and the others
// are appended to it in order, with what their listeners did carried across —
// the join the disc folders already make (ingest.JoinStretches). Each departed
// part's work folds into part 1's, so what was recorded against a part becomes
// the whole book's rather than belonging to a part that no longer exists.
//
// AN INCOMPLETE SET IS NOT JOINED, because the parts that are missing would
// arrive after the ones that are here and play in the wrong order. Nothing
// asks a person about it either: the book is incomplete, and when the last
// part is shelved the set is full and joins. A person sees a card only when a full set could
// not be joined, and the card says why.

// partSet is one book's parts, in order.
type partSet []dbq.ListShelfPartsRow

// partMarks is what names a part in a title: "part 3", "(3 of 3)".
var partMarks = regexp.MustCompile(`(?i)\bpart\s*0*\d+\b|\(\s*\d+\s+of\s+\d+\s*\)`)

// partSets gathers the shelf's parts into the books they are parts of, and
// keeps only the sets holding every part exactly once.
//
// Two parts are of one book when they agree on library, format, first author,
// marker and part count, and also share a TITLE or a PLACE IN A SERIES. Either
// one is enough. A part the catalogue has matched carries the catalogue's
// title ("Barsoom: A Princess of Mars"), while its sibling still carries its
// folder's ("A Princess of Mars"). Both sit at the same position in the same
// series. Parts linked through either key, directly or by way of another part,
// are one set. A set that ends up holding two copies of one part is not whole,
// and is left alone.
func partSets(rows []dbq.ListShelfPartsRow) []partSet {
	// Union-find over row indexes: each key names the first row that held it.
	parent := make([]int, len(rows))
	var root func(i int) int
	root = func(i int) int {
		for parent[i] != i {
			parent[i] = parent[parent[i]]
			i = parent[i]
		}
		return i
	}
	firstWith := map[string]int{}
	usable := make([]bool, len(rows))
	for i, r := range rows {
		parent[i] = i
		stem := grouping.NormalizeTitle(partMarks.ReplaceAllString(grouping.StripFiling(r.Title), ""))
		// An unknown author is not an agreement, here as in Reconcile.
		if r.AuthorID == "" || stem == "" || r.PartIndex < 1 || r.PartIndex > r.PartCount {
			continue
		}
		usable[i] = true
		book := fmt.Sprintf("%s|%s|%s|%d|%s", db.UUIDString(r.LibraryID), r.Format, r.AuthorID, r.PartCount,
			grouping.NormalizeTitle(r.Marker))
		keys := []string{book + "|title|" + stem}
		for _, place := range r.SeriesPlaces {
			keys = append(keys, book+"|series|"+place)
		}
		for _, k := range keys {
			if j, ok := firstWith[k]; ok {
				parent[root(i)] = root(j)
			} else {
				firstWith[k] = i
			}
		}
	}
	byBook := map[int]partSet{}
	var order []int
	for i, r := range rows {
		if !usable[i] {
			continue
		}
		top := root(i)
		if _, ok := byBook[top]; !ok {
			order = append(order, top)
		}
		byBook[top] = append(byBook[top], r)
	}
	var out []partSet
	for _, top := range order {
		set := byBook[top]
		slices.SortFunc(set, func(a, b dbq.ListShelfPartsRow) int { return int(a.PartIndex - b.PartIndex) })
		whole := int(set[0].PartCount) == len(set)
		for i, r := range set {
			if int(r.PartIndex) != i+1 {
				whole = false
			}
		}
		if whole {
			out = append(out, set)
		}
	}
	return out
}

// whyNotJoined is what stops a full set being joined, or "".
func (set partSet) whyNotJoined() string {
	// Only an audiobook's parts are joined: an ebook's parts are files a
	// reader opens one at a time, and one book of three files is not a
	// better ebook.
	if set[0].Format != "audiobook" {
		return "they are parts of an ebook, and only an audiobook's parts are joined on their own"
	}
	for _, r := range set {
		if r.RuntimeSeconds <= 0 {
			return fmt.Sprintf("part %d has no running time yet, so a place in it cannot be carried into the whole book", r.PartIndex)
		}
		// Part 1 is kept, so a person's correction there survives the join.
		if r.PartIndex > 1 && r.HandEdited {
			return fmt.Sprintf("a person corrected part %d, and joining would remove that correction with it", r.PartIndex)
		}
	}
	return ""
}

// joinPartSets joins every full set of parts on the shelf into one book, and
// says which parts belong to a full set that could not be joined, and why.
func (s *Service) joinPartSets(ctx context.Context) (joined int, stuck map[[16]byte]string) {
	stuck = map[[16]byte]string{}
	rows, err := s.Q.ListShelfParts(ctx)
	if err != nil {
		s.log().Warn("enrich: could not list the shelf's parts", "err", err)
		return 0, stuck
	}
	for _, set := range partSets(rows) {
		why := set.whyNotJoined()
		if why == "" {
			if err := s.inTx(ctx, func(q *dbq.Queries) error { return joinParts(ctx, q, set) }); err != nil {
				why = "joining them failed: " + err.Error()
			}
		}
		if why != "" {
			for _, r := range set {
				stuck[r.EditionID.Bytes] = why
			}
			s.log().Warn("enrich: a book's parts are all here and were not joined",
				"title", set[0].Title, "why", why)
			continue
		}
		joined++
		s.log().Info("enrich: joined a book's parts into one book",
			"title", set[0].Title, "parts", len(set), "kept", db.UUIDString(set[0].EditionID))
	}
	return joined, stuck
}

// joinParts joins one full set into its first part.
func joinParts(ctx context.Context, q *dbq.Queries, set partSet) error {
	books := make([]*ingest.Stretch, len(set))
	var total float64
	for i, r := range set {
		books[i] = &ingest.Stretch{Grouping: r.GroupingID, Edition: r.EditionID, Offset: total, Last: i == len(set)-1}
		total += float64(r.RuntimeSeconds)
	}
	// The parts' own cards go with them: a deleted edition's card would
	// otherwise stay open, about a book that no longer exists.
	for _, r := range set {
		if _, err := q.WithdrawScanAlert(ctx, dbq.WithdrawScanAlertParams{
			EntityKind: "edition", EntityID: r.EditionID, FieldName: fieldParts, Kind: heldKind,
		}); err != nil {
			return fmt.Errorf("withdraw a part's card: %w", err)
		}
	}
	into := set[0].WorkID
	var shared []pgtype.UUID
	if err := ingest.JoinStretches(ctx, q, books, total, func(work pgtype.UUID) error {
		if work == into || slices.Contains(shared, work) {
			return nil
		}
		if err := removeWork(ctx, q, work); err != nil {
			return err
		}
		others, err := q.ListPrimaryEditionsOfWork(ctx, work)
		if err != nil {
			return err
		}
		if len(others) > 0 {
			shared = append(shared, work)
		}
		return nil
	}); err != nil {
		return err
	}
	return joinSharedWork(ctx, q, set[0], shared)
}

// joinSharedWork moves the joined book into the work a departed part shared
// with another copy, its ebook most often, so the two formats stay one book.
// Part 1's own work is left in place when it already holds another copy, when
// a person corrected it, or when more than one departed part's work was shared
// and which to join is not clear.
func joinSharedWork(ctx context.Context, q *dbq.Queries, kept dbq.ListShelfPartsRow, shared []pgtype.UUID) error {
	if len(shared) != 1 || kept.HandEdited {
		return nil
	}
	mine, err := q.ListPrimaryEditionsOfWork(ctx, kept.WorkID)
	if err != nil {
		return err
	}
	if len(mine) > 1 {
		return nil
	}
	if err := q.RepointEditionWork(ctx, dbq.RepointEditionWorkParams{EditionID: kept.EditionID, WorkID: shared[0]}); err != nil {
		return fmt.Errorf("join the book to its other format: %w", err)
	}
	return removeWork(ctx, q, kept.WorkID)
}
