package editions

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"syscall"

	"github.com/Fabled-Sword/librarian/internal/pathx"
)

// The only code in Librarian that removes anything from a library folder, and
// it runs only when an admin deletes an edition, files included. Every removal
// takes the same guard: a REGULAR file, strictly under the library root it is
// recorded in. Never a directory, never a symlink's target, never the root.

// insideRoot is path, cleaned, once it is known to sit strictly inside root,
// so a path read from the catalogue can never name the root itself or
// anything beside it.
func insideRoot(op, path, root string) (string, error) {
	path, root = filepath.Clean(path), filepath.Clean(root)
	if root == "" || root == "." || !pathx.Under(path, root) {
		return path, fmt.Errorf("%s: %s is not inside the library root %s", op, path, root)
	}
	return path, nil
}

// removeFile deletes one regular file strictly inside root and reports its
// size. A path already gone is not an error: the person asked for it to be
// gone, and it is.
func removeFile(logger *slog.Logger, op, path, root string) (int64, error) {
	path, err := insideRoot(op, path, root)
	if err != nil {
		return 0, err
	}
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("%s: %w", op, err)
	}
	if !info.Mode().IsRegular() {
		return 0, fmt.Errorf("%s: %s is not a regular file", op, path)
	}
	if err := os.Remove(path); err != nil {
		return 0, fmt.Errorf("%s: %w", op, err)
	}
	logger.Info("editions: removed a file of a deleted edition", "path", path, "bytes", info.Size())
	return info.Size(), nil
}

// clearFolder removes a folder a deleted edition's files have left, when what
// is left in it is no book's: a cover, an OPF, Audiobookshelf's
// metadata.json. A folder holding any book file (isBook), or any folder, is
// somebody else's and stays whole. Folders above it that this empties go too,
// up to but never including root. Reports whether the folder went.
func clearFolder(logger *slog.Logger, dir, root string, isBook func(name string) bool) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if !e.Type().IsRegular() || isBook(e.Name()) {
			return false
		}
	}
	for _, e := range entries {
		if _, err := removeFile(logger, "remove leftover", filepath.Join(dir, e.Name()), root); err != nil {
			return false
		}
	}
	n, _ := dropEmptyFolders(logger, dir, root)
	return n > 0
}

// dropEmptyFolders removes dir if it is empty, then each folder above it,
// stopping at the first that still holds something and never reaching keep.
// Reports how many folders went.
func dropEmptyFolders(logger *slog.Logger, dir, keep string) (int, error) {
	n := 0
	for d := filepath.Clean(dir); ; d = filepath.Dir(d) {
		gone, err := dropEmptyFolder(logger, d, keep)
		if err != nil || !gone {
			return n, err
		}
		n++
	}
}

// dropEmptyFolder is os.Remove and nothing else, which is the whole safety
// argument: it cannot take a folder that still holds anything. keep, the
// library root, is never removed, nor is anything outside it.
func dropEmptyFolder(logger *slog.Logger, dir, keep string) (bool, error) {
	dir, keep = filepath.Clean(dir), filepath.Clean(keep)
	if dir == "" || dir == "." || dir == string(filepath.Separator) {
		return false, fmt.Errorf("drop: %q is not a folder this may remove", dir)
	}
	if dir == keep || !pathx.Under(dir, keep) {
		return false, nil
	}
	switch err := os.Remove(dir); {
	case err == nil:
		logger.Info("editions: removed a folder a deleted edition left empty", "dir", dir)
		return true, nil
	case errors.Is(err, fs.ErrNotExist):
		return false, nil
	case errors.Is(err, syscall.ENOTEMPTY), errors.Is(err, syscall.EEXIST):
		return false, nil
	default:
		return false, fmt.Errorf("drop empty folder %s: %w", dir, err)
	}
}
