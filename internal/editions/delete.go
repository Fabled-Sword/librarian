// Package editions removes an edition a person has chosen to delete, files
// included, and lists the books the library holds twice without acting on them
// (HeldTwice, CopiesWithin).
//
// Deleting is the one thing in Librarian that removes files from a library
// folder, and it happens only when an admin presses "Delete this edition" and
// confirms it.
//
// THE DISK FIRST, THE CATALOGUE AFTER, and nothing on disk inside a
// transaction. Every path is checked before any is touched: one outside a
// library folder refuses the whole delete. Then the files go; if one will not,
// the catalogue is left exactly as it was — a book whose rows vanished while a
// file stayed would come back on the next scan as a stranger. Only when every
// file is gone do the rows go, in one transaction.
//
// A FILE ANOTHER BOOK HOLDS STAYS: its bytes are that book's too.
//
// A READER'S PLACE STAYS TOO: set aside before the edition is deleted,
// and put back on the next copy of the book of the same format by the next
// enrichment run.
package editions

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/pathx"
	"github.com/Fabled-Sword/librarian/internal/scanner"
)

// Deleted is what one delete did.
type Deleted struct {
	Removed int
	Bytes   int64
	// Kept is the files left on disk because another book holds them.
	Kept     int
	SetAside bool
}

// ErrOutsideLibrary refuses a delete whose files are not all inside a library
// folder: a file there is not this app's to remove. Nothing was touched.
var ErrOutsideLibrary = errors.New("a file is not inside any library folder")

// ErrNotRemoved is a file that would not go. The files removed before it are
// gone; the catalogue is exactly as it was.
var ErrNotRemoved = errors.New("a file could not be removed")

// Delete removes one edition.
func Delete(ctx context.Context, pool *pgxpool.Pool, logger *slog.Logger, editionID pgtype.UUID) (Deleted, error) {
	var res Deleted
	q := dbq.New(pool)
	files, err := q.ListEditionFilesForDelete(ctx, editionID)
	if err != nil {
		return res, fmt.Errorf("list the files of the edition: %w", err)
	}
	roots, err := q.ListAllRootFolders(ctx)
	if err != nil {
		return res, fmt.Errorf("list library folders: %w", err)
	}

	doomed := make([]doomedFile, len(files))
	for i, f := range files {
		doomed[i] = doomedFile{ID: f.MediaFileID, Paths: f.Paths, HeldElsewhere: f.HeldElsewhere}
	}
	gone, folders, err := removeFiles(logger, doomed, roots, &res)
	if err != nil {
		return res, err
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		return res, fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tq := dbq.New(tx)
	readers, err := tq.SetAsideReading(ctx, editionID)
	if err != nil {
		return res, fmt.Errorf("keep what readers had: %w", err)
	}
	res.SetAside = readers > 0
	work, err := tq.GetPrimaryWorkForEdition(ctx, editionID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return res, fmt.Errorf("load the work: %w", err)
	}
	if err := tq.DeleteEdition(ctx, editionID); err != nil {
		return res, fmt.Errorf("delete edition: %w", err)
	}
	if work.Valid {
		// Guarded inside the query: a work another edition still names stays.
		if err := tq.DeleteOrphanedWork(ctx, work); err != nil {
			return res, fmt.Errorf("drop a work no edition names: %w", err)
		}
	}
	if _, err := tq.DeleteUnheldMediaFiles(ctx, gone); err != nil {
		return res, fmt.Errorf("drop the file rows: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return res, fmt.Errorf("commit: %w", err)
	}

	// The folders the files left, when nothing of any book is left in them.
	for dir, root := range folders {
		clearFolder(logger, dir, root, scanner.IsBookFile)
	}
	return res, nil
}

// doomedFile is one file a delete removes: every path it is filed at, and whether
// another book holds it too — in which case it stays.
type doomedFile struct {
	ID            pgtype.UUID
	Paths         []string
	HeldElsewhere bool
}

// removeFiles takes files off disk, every path checked before any is touched:
// one outside a library folder refuses the lot with nothing removed. A file
// another book holds is counted as kept and left. It returns the rows whose
// files are gone, for the caller to drop in its own transaction, and the
// folders they left, for clearFolder once that has committed.
func removeFiles(logger *slog.Logger, files []doomedFile, roots []dbq.ListAllRootFoldersRow, res *Deleted) ([]pgtype.UUID, map[string]string, error) {
	type doomed struct{ path, root string }
	var (
		plan []doomed
		gone []pgtype.UUID
	)
	for _, f := range files {
		if f.HeldElsewhere {
			res.Kept++
			continue
		}
		gone = append(gone, f.ID)
		for _, p := range f.Paths {
			root := RootOf(p, roots)
			if root == "" {
				return nil, nil, fmt.Errorf("%s: %w", p, ErrOutsideLibrary)
			}
			plan = append(plan, doomed{p, root})
		}
	}

	folders := map[string]string{}
	for _, d := range plan {
		n, err := removeFile(logger, "remove book file", d.path, d.root)
		if err != nil {
			return nil, nil, fmt.Errorf("removed %d of %d files, then %s: %v: %w",
				res.Removed, len(plan), d.path, err, ErrNotRemoved)
		}
		res.Removed++
		res.Bytes += n
		folders[filepath.Dir(d.path)] = d.root
	}
	return gone, folders, nil
}

// RootOf is the library folder a path is recorded under, the deepest one when
// folders nest, or "" when it is under none.
func RootOf(path string, roots []dbq.ListAllRootFoldersRow) string {
	best := ""
	for _, r := range roots {
		if pathx.Under(path, r.Path) && len(r.Path) > len(best) {
			best = r.Path
		}
	}
	return best
}
