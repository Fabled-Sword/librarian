// Package forget lets go of the copies whose files are gone.
//
// A scan never removes anything on its own walk: a file it did not come
// across is counted, not deleted, because an NFS share that did not come back
// looks exactly like a folder somebody deleted. This is the step after a scan
// that finished and saw files — and the Integrity press, which runs the same
// code — that checks every candidate on disk and lets go of what is really
// gone.
//
// FORGETTING IS ABOUT THE COPY, NOT THE BOOK: it records that the copy is not
// where it was. So the copy's rows go — its edition and its file rows — and
// the work stays, with its title, authors and series and any correction made
// to them, so a copy put back files under the same book. A work no copy names
// any more is removed later by the daily tidy (TidyStrayWorks), unless a
// person locked one of its fields.
//
// A READER'S PLACE IS NEVER LOST. Their position, bookmarks, highlights,
// finished dates and did-not-finish are copied into reading_set_aside in the
// same transaction as the delete, and the enrichment run puts them back on
// the book when a copy is catalogued again, so nothing is kept on the shelf
// just because someone was reading it.
package forget

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
)

// DiskState is what a stat of a catalogued path found.
type DiskState int

const (
	Present DiskState = iota
	Gone
	// Unknown is a stat that failed for a reason other than absence — a
	// permission error, an unmounted share. Reported as such rather than
	// folded into "gone": calling a file deleted on the strength of an error
	// that says nothing of the kind is how an operator ends up restoring a
	// backup they did not need.
	Unknown
)

// OnDisk stats a path from the server's own point of view, which is the one
// that matters: the scan walked this filesystem, so it is the filesystem that
// can say whether the file is really gone.
func OnDisk(path string) DiskState {
	_, err := os.Stat(path)
	switch {
	case err == nil:
		return Present
	case errors.Is(err, fs.ErrNotExist):
		return Gone
	default:
		return Unknown
	}
}

// GoneState is what the disk says about one copy's files.
type GoneState int

const (
	AllGone GoneState = iota
	SomeOnDisk
	SomeUnchecked
)

// CopyFiles reads a copy's files off the disk. One present file keeps the
// copy; one that cannot be read keeps it too, and says so apart — calling a
// copy deleted on the strength of a permission error is how a catalogue loses
// books that were never gone.
func CopyFiles(paths []string, stat func(string) DiskState) GoneState {
	unknown := false
	for _, p := range paths {
		switch stat(p) {
		case Present:
			return SomeOnDisk
		case Unknown:
			unknown = true
		}
	}
	if unknown || len(paths) == 0 {
		return SomeUnchecked
	}
	return AllGone
}

// Result is what one run did.
type Result struct {
	// Forgotten is the copies let go, their books kept.
	Forgotten int
	// SetAside is the forgotten copies someone had a place, bookmark,
	// highlight or finished date in. Theirs was kept, and goes back on the
	// book when a copy of it is catalogued again.
	SetAside int
	// StillOnDisk is the copies the scan missed whose files are in fact there.
	StillOnDisk int
	// Unchecked is the copies with a file that could not be stat'd, or that
	// would not go.
	Unchecked int
	// FilesForgotten is the file rows of no book whose files are gone.
	FilesForgotten int
	// Refused is a run that forgot nothing because a library folder looked
	// unmounted. Why names the folder.
	Refused bool
	Why     string
}

// Run lets go of every copy whose files are all gone, and every file of no
// book that is gone. Nothing on disk is touched.
func Run(ctx context.Context, pool *pgxpool.Pool, logger *slog.Logger) (Result, error) {
	var res Result
	q := dbq.New(pool)

	rows, err := q.ListBooksMissedByLatestScan(ctx)
	if err != nil {
		return res, fmt.Errorf("list books the last scan missed: %w", err)
	}
	// Copies holding no file at all. They have nothing on disk to
	// check, so they skip the stat below. Every other guard still applies.
	empty, err := q.ListBooksWithNoFiles(ctx)
	if err != nil {
		return res, fmt.Errorf("list books with no files: %w", err)
	}
	for _, e := range empty {
		rows = append(rows, dbq.ListBooksMissedByLatestScanRow{
			GroupingID: e.GroupingID, EditionID: e.EditionID, HandEdited: e.HandEdited,
		})
	}
	missed, err := q.ListFilesMissedByLatestScan(ctx)
	if err != nil {
		return res, fmt.Errorf("list files the last scan missed: %w", err)
	}

	roots := map[pgtype.UUID]bool{}
	for _, row := range rows {
		for _, id := range row.RootFolderIds {
			roots[id] = true
		}
	}
	// A file of no book — chapters left behind when a carry is undone — is
	// missed by every scan and offered to
	// nobody, so it goes here under the same guards.
	var loose []dbq.ListFilesMissedByLatestScanRow
	for _, f := range missed {
		if !f.InABook {
			loose = append(loose, f)
			roots[f.RootFolderID] = true
		}
	}

	why, err := unmountedRoot(ctx, q, roots)
	if err != nil {
		return res, fmt.Errorf("check the library folders are mounted: %w", err)
	}
	if why != "" {
		res.Refused, res.Why = true, why
		logger.Warn("forget: refused while a library folder looks unmounted", "why", why)
		return res, nil
	}

	for _, row := range rows {
		// A copy with no file has nothing to stat. CopyFiles calls an empty
		// list unchecked, which is right for a list it was handed; the copy
		// with no files was asked for by name above.
		state := AllGone
		if len(row.MediaFileIds) > 0 {
			state = CopyFiles(row.Paths, OnDisk)
		}
		switch state {
		case SomeOnDisk:
			res.StillOnDisk++
			continue
		case SomeUnchecked:
			res.Unchecked++
			continue
		}
		setAside, err := forgetCopy(ctx, pool, row)
		if err != nil {
			// One copy that would not go does not stop the rest; the count
			// says what happened and the log says why.
			logger.Error("forget: could not let go of a copy whose files are gone",
				"edition", db.UUIDString(row.EditionID), "err", err)
			res.Unchecked++
			continue
		}
		res.Forgotten++
		if setAside {
			res.SetAside++
		}
	}
	res.FilesForgotten = forgetLooseFiles(ctx, q, logger, loose)
	return res, nil
}

// unmountedRoot is why nothing may be forgotten right now, or "" when the run
// may go ahead. roots is the folders the candidates live under.
//
// A SHARE THAT IS NOT MOUNTED IS AN EMPTY DIRECTORY, and every path under it
// answers "does not exist" — the one answer CopyFiles takes as gone. So the
// per-file check that keeps a copy on an unreadable file cannot see this case:
// with the share down, every copy in it reads as deleted. Two tells, asked of
// each folder the candidates live under, and either one refuses the WHOLE run
// rather than the copies in that folder: a person looking at a half-done
// result would not know the rest had been held back for a reason.
//
//  1. The folder is empty or cannot be read right now.
//  2. Its latest scan finished and found no files at all — which is how a
//     scan of an unmounted share ends, and what put these copies on the list.
func unmountedRoot(ctx context.Context, q *dbq.Queries, wanted map[pgtype.UUID]bool) (string, error) {
	if len(wanted) == 0 {
		return "", nil
	}
	roots, err := q.ListAllRootFolders(ctx)
	if err != nil {
		return "", fmt.Errorf("list library folders: %w", err)
	}
	latest, err := q.ListLatestScanPerRoot(ctx)
	if err != nil {
		return "", fmt.Errorf("list latest scans: %w", err)
	}
	emptyScan := map[pgtype.UUID]bool{}
	for _, sc := range latest {
		emptyScan[sc.RootFolderID] = sc.State == "succeeded" && sc.FilesSeen == 0
	}
	for _, root := range roots {
		if !wanted[root.ID] {
			continue
		}
		if entries, err := os.ReadDir(root.Path); err != nil || len(entries) == 0 {
			return "Nothing was forgotten. The library folder " + root.Path + " is empty or cannot be read, " +
				"and a share that is not mounted looks exactly like every book in it being deleted. " +
				"Check it is mounted, scan it, and press again.", nil
		}
		if emptyScan[root.ID] {
			return "Nothing was forgotten. The last scan of " + root.Path + " found no files at all, " +
				"which is what a scan of a share that was not mounted looks like. " +
				"Scan it again now that it is there, and press again.", nil
		}
	}
	return "", nil
}

// forgetCopy lets go of one copy, in one transaction: a reader's rows on it
// set aside, then its edition and the file rows only it held. Its work stays.
// setAside says a reader's rows were kept apart.
func forgetCopy(ctx context.Context, pool *pgxpool.Pool, row dbq.ListBooksMissedByLatestScanRow) (setAside bool, err error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := dbq.New(tx)

	// Counted inside the transaction, not taken from the list: somebody may
	// have opened the book since.
	n, err := q.CountUserDataForEdition(ctx, row.EditionID)
	if err != nil {
		return false, fmt.Errorf("count what people have on it: %w", err)
	}
	if n > 0 {
		readers, err := q.SetAsideReading(ctx, row.EditionID)
		if err != nil {
			return false, fmt.Errorf("keep what people had in it: %w", err)
		}
		setAside = readers > 0
	}
	if err := q.DeleteEdition(ctx, row.EditionID); err != nil {
		return false, fmt.Errorf("delete the copy: %w", err)
	}
	if _, err := q.DeleteUnheldMediaFiles(ctx, row.MediaFileIds); err != nil {
		return false, fmt.Errorf("drop its file rows: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	return setAside, nil
}

// forgetLooseFiles drops the rows of the files of no book that a stat says are
// gone, and is how many went. One present or unreadable keeps its row. The
// delete is guarded in the query: a file a book took up since stays.
func forgetLooseFiles(ctx context.Context, q *dbq.Queries, logger *slog.Logger, loose []dbq.ListFilesMissedByLatestScanRow) int {
	var gone []pgtype.UUID
	for _, f := range loose {
		if OnDisk(f.CurrentPath) == Gone {
			gone = append(gone, f.MediaFileID)
		}
	}
	if len(gone) == 0 {
		return 0
	}
	n, err := q.DeleteUnheldMediaFiles(ctx, gone)
	if err != nil {
		logger.Error("forget: could not let go of files of no book that are gone", "files", len(gone), "err", err)
		return 0
	}
	return int(n)
}
