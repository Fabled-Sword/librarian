package ingest

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/pathx"
)

// gonePathsDir names this pass in a scan's error list, as rewrittenDir does.
const gonePathsDir = "(paths no longer on disk)"

// forgetGonePaths drops the path rows of this root that the disk no longer
// has, and reports how many went.
//
// A payload is ONE media_files row however many folders hold it, and each
// folder is a media_file_paths row. A scan adds and refreshes those rows; this
// takes away the ones naming a folder that is no longer there, so a folder
// deleted outside the app does not stay on record, and the maintenance check
// for one file under several folder names counts only folders that exist.
//
// AFTER THE WALK, for the reason supersedeRewritten gives: only once every
// folder has been scanned is "unseen by this scan" true of a row.
//
// UNSEEN NOMINATES, THE DISK DECIDES. A scan passes over files that are still
// there — one still settling, one it could not read, a folder whose
// transaction failed — so a path is forgotten only when the disk answers that
// it does not exist. Any other answer, a permission error or a timeout from
// the share, is not a measurement, and the row stays.
//
// NEVER THE LAST PATH. A payload gone from every folder is a vanished book,
// and forgetting one is Forget's decision, made with a person watching and
// with what someone has in the book weighed first. This pass only
// forgets a copy while another copy of the same bytes is still on record.
//
// AN EMPTY ROOT PROVES NOTHING. A share that is not mounted is an empty
// directory, and every path under it answers "does not exist". A root with
// nothing in it forgets nothing.
func (r Runner) forgetGonePaths(ctx context.Context, root string) (int, []DirectoryError) {
	if !r.SeenSince.Valid {
		// No "unseen by this scan" without the scan's start; see
		// supersedeRewritten. A hand-built Runner forgets nothing.
		return 0, nil
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) == 0 {
		return 0, []DirectoryError{{Dir: gonePathsDir,
			Err: fmt.Errorf("%s is empty or cannot be read, so no path was taken as gone", root)}}
	}

	var rows []dbq.ListPathsUnseenSinceRow
	if err := r.inTx(ctx, func(q *dbq.Queries) error {
		var err error
		rows, err = q.ListPathsUnseenSince(ctx, dbq.ListPathsUnseenSinceParams{
			RootFolderID: r.Target.RootFolderID, SeenSince: r.SeenSince,
		})
		return err
	}); err != nil {
		return 0, []DirectoryError{{Dir: gonePathsDir, Err: fmt.Errorf("find unseen paths: %w", err)}}
	}
	// A walk of some folders has seen nothing of the rest, so only
	// what is under them can be concluded gone.
	if len(r.ScanOptions.Only) > 0 {
		kept := rows[:0]
		for _, row := range rows {
			if r.ScanOptions.Takes(row.Path) {
				kept = append(kept, row)
			}
		}
		rows = kept
	}

	// The rows arrive ordered by payload, so one payload's paths are adjacent.
	var (
		forgot int
		errs   []DirectoryError
	)
	for start := 0; start < len(rows); {
		end := start + 1
		for end < len(rows) && rows[end].MediaFileID == rows[start].MediaFileID {
			end++
		}
		n, err := r.forgetGoneCopies(ctx, root, rows[start:end])
		forgot += n
		if err != nil {
			errs = append(errs, DirectoryError{Dir: gonePathsDir, Err: err})
		}
		start = end
	}
	if forgot > 0 {
		r.log().Info("scan: forgot paths no longer on disk", "root", root, "paths", forgot)
	}
	return forgot, errs
}

// forgetGoneCopies forgets one payload's paths that are gone from disk, in one
// transaction, keeping at least one path on record.
func (r Runner) forgetGoneCopies(ctx context.Context, root string, rows []dbq.ListPathsUnseenSinceRow) (int, error) {
	gone := map[string]bool{}
	for _, row := range rows {
		if isGone(root, row.Path) {
			gone[row.Path] = true
		}
	}
	keep := ""
	for _, p := range rows[0].AllPaths {
		if !gone[p] {
			keep = p
			break
		}
	}
	if len(gone) == 0 || keep == "" {
		return 0, nil
	}

	hash, current := rows[0].ContentHash, rows[0].CurrentPath
	err := r.inTx(ctx, func(q *dbq.Queries) error {
		for p := range gone {
			if _, err := q.ForgetMediaFilePath(ctx, dbq.ForgetMediaFilePathParams{ContentHash: hash, Path: p}); err != nil {
				return err
			}
		}
		// current_path is what the catalogue shows; a path just forgotten
		// must not stay on screen.
		if gone[current] {
			if _, err := q.RepointCurrentPath(ctx, dbq.RepointCurrentPathParams{
				ContentHash: hash, Gone: current, Keep: keep,
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("forget the gone paths of %s: %w", "media file "+db.UUIDString(rows[0].MediaFileID), err)
	}
	return len(gone), nil
}

// isGone reports whether the disk says path does not exist. Only that answer
// counts: any other error leaves the path on record. A path outside the root
// being scanned is never this pass's to judge.
func isGone(root, path string) bool {
	if !pathx.Under(path, root) {
		return false
	}
	_, err := os.Lstat(path)
	return errors.Is(err, fs.ErrNotExist)
}
