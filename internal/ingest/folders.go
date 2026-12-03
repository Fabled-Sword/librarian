package ingest

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/scanner"
)

// fieldFolders is the claim that a folder shares files with a book without
// being that book's folder. Its own slot, so it can be withdrawn
// without closing any other claim about the same book.
const fieldFolders = "folders"

// placement is what a scan learns about one folder and the book its files
// resolved to.
type placement struct {
	// owns says this folder IS the book's folder, and so may restate it.
	owns bool
	// vanished are members filed in this folder that the scan no longer found
	// there.
	vanished []pgtype.UUID
}

// placeFolder decides whether a folder is the book its files resolved to.
//
// existingGrouping matches on ANY shared payload. That is right for finding a
// renamed or moved book and wrong as proof of what a folder is, because one
// payload is one media_files row however many folders hold it. For example, a
// mislabeled copy of The Phoenix and the Carpet inside Five Children and It'
// folder made the two folders one book, and every full rescan let each folder
// rewrite it in turn — the title of whichever sorted last, and both folders'
// files at ordinal 0. A legitimate part_of merge was exposed to the same thing:
// its parts live in two folders, and each was restating the whole.
//
// A folder is NOT the book's when
//
//   - the book has a member filed only in other folders. The book spans
//     folders, by a merge or by a join through shared bytes, and no single
//     folder can restate all of it; or
//   - the folder brings payloads the book does not hold while the book is
//     already filed somewhere else. That is the mirror order — the copy-only
//     folder sorted first — where the folder with a book of its own would
//     otherwise be joined into the copy's.
//
// It IS the book's in every case that has to keep working: a rescan in place, a
// file gained or deleted in place, a moved folder (its old paths lie outside,
// but it brings nothing new), and two folders holding the same bytes, which stay
// one book — reported by the maintenance check contents_in_several_folders
// rather than by an alert, since one payload under two names is a fact about the
// disk with no answer a person can give.
//
// Known edge, accepted: paths are never pruned, so a folder moved AND changed in
// the same scan reads as not the book's until someone looks. It then changes
// nothing and says why, which is the safe direction to be wrong in.
func (in *Ingester) placeFolder(
	ctx context.Context, d scanner.DirectoryScan, known *knownGrouping, files []scanner.MediaFile,
) (placement, error) {
	// No absolute folder, no question to ask, and the answer a scan gave before
	// this existed. Only a hand-built DirectoryScan lacks one; the scanner sets
	// it for every directory it walks.
	if d.AbsDir == "" {
		return placement{owns: true}, nil
	}
	rows, err := in.Q.ListGroupingMemberPlacement(ctx, dbq.ListGroupingMemberPlacementParams{
		GroupingID: known.BookGrouping.ID,
		Dir:        strings.TrimSuffix(d.AbsDir, "/"),
	})
	if err != nil {
		return placement{}, fmt.Errorf("place folder %s: %w", d.Dir, err)
	}

	held := map[string]bool{}
	for _, f := range files {
		if f.ContentHash != "" {
			held[f.ContentHash] = true
		}
	}
	p := placement{owns: true}
	filedElsewhere := false
	for _, r := range rows {
		if r.FiledElsewhere {
			filedElsewhere = true
		}
		switch {
		case held[r.ContentHash]:
		case r.FiledHere:
			p.vanished = append(p.vanished, r.MediaFileID)
		default:
			p.owns = false
		}
	}
	if filedElsewhere && countNewPayloads(files, known.members) > 0 {
		p.owns = false
	}
	return p, nil
}

// dropVanishedMembers takes out of a book the files its own folder no longer
// holds.
//
// Called only from the book's own folder, only on a full rescan that re-decided
// it — never for a book a person answered — which are the bounds everything else
// rederive writes already keeps. Membership is derived from the folder, and a
// member the folder no longer holds is a derivation that has stopped being true.
//
// This is what lets a shared folder heal. Once the mislabeled copy is deleted from
// Five Children and It's folder, that folder drops it from its book, and The
// Phoenix and the Carpet's folder then finds its file in no book and founds its own.
// Without this the copy stays a member for ever, and the second folder can never
// be anything but a folder that shares a file.
//
// The media_files row stays, as the vanished-file sweep intends. Only the claim
// that this book contains the file goes.
func (in *Ingester) dropVanishedMembers(
	ctx context.Context, known *knownGrouping, p placement, files []scanner.MediaFile,
) error {
	for _, f := range files {
		if f.ContentHash == "" {
			// The scan did not see this folder whole. A file it could not hash
			// may be the very member about to be dropped, so drop nothing.
			return nil
		}
	}
	for _, id := range p.vanished {
		if err := in.Q.RemoveGroupingMember(ctx, dbq.RemoveGroupingMemberParams{
			GroupingID: known.BookGrouping.ID, MediaFileID: id,
		}); err != nil {
			return fmt.Errorf("drop vanished member: %w", err)
		}
	}
	return nil
}

// raiseFolderAlert says a folder shares files with a book without being its
// folder.
//
// Only raised when those files are byte-shared with another folder. One part of
// a merged book shares nothing with anybody — it just is not the whole book — and
// there is nothing for a person to do about a merge they asked for.
func (in *Ingester) raiseFolderAlert(
	ctx context.Context, editionID pgtype.UUID, d scanner.DirectoryScan,
	files []scanner.MediaFile, known *knownGrouping, elsewhere map[string]bool,
) error {
	var shared []string
	named := map[string]bool{}
	for _, f := range files {
		name := filepath.Base(f.Path)
		if known.members[f.ContentHash] && !named[name] {
			named[name] = true
			shared = append(shared, fmt.Sprintf("%q", name))
		}
	}
	sort.Strings(shared)
	others := make([]string, 0, len(elsewhere))
	for dir := range elsewhere {
		others = append(others, dir)
	}
	// Sorted, so rescanning does not rewrite the same alert in another order.
	sort.Strings(others)

	return in.raiseScanAlert(ctx, editionID, fieldFolders, fmt.Sprintf(
		"%q holds %s, byte-identical to a file already filed under this book, but not the "+
			"same set of files — so it was not read as this book's folder and changed nothing "+
			"here. The same bytes are also in %s. If these are different books, one of those "+
			"copies is mislabeled: remove it, then run a Full rescan.",
		d.Dir, strings.Join(shared, ", "), strings.Join(others, ", ")))
}
