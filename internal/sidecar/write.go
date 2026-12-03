package sidecar

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// Outcome is what one write did.
type Outcome string

const (
	// Wrote — the file was created or its content changed.
	Wrote Outcome = "wrote"
	// Unchanged — what is on disk already says exactly this.
	Unchanged Outcome = "unchanged"
)

// Write puts the sidecar beside the book, and ONLY when the content differs.
//
// THE COMPARISON IS THE FEATURE. Without it every pass rewrites three hundred
// files, and the mtime churn is not cosmetic: the scanner's settling window skips
// a file modified in the last few seconds, backup and sync tools copy whatever
// changed, and a directory whose contents appear to change hourly is one nobody
// can reason about. A sidecar that says the same thing as the one already there
// is not a write.
//
// Atomic, via a temp file in the same directory and a rename. A sidecar is the
// thing to be read when nothing else is running, so the one state it must never
// be found in is half-written — and a plain create-and-truncate leaves exactly
// that window. Same directory because rename across filesystems is not atomic,
// and a library is often a different filesystem from anywhere a default temp
// dir would put it.
//
// A metadata.opf another program wrote is NEVER replaced: what the catalogue
// knows and it lacks is added to it, and nothing in it changes (mergeOPF). One
// whose shape nothing can be added to safely is left as it is, and reported.
// Only a file of Fabled Librarian's own — one carrying scanner.OwnRecordMeta —
// is rewritten whole when the record changes. Once the OPF is in place, a
// LegacyName sidecar of ours in the same folder is removed, since the OPF
// carries everything it did.
func Write(dir string, b Book) (Outcome, error) {
	out, err := write(dir, b)
	if err != nil {
		return "", err
	}
	if err := removeLegacy(dir); err != nil {
		return "", err
	}
	return out, nil
}

func write(dir string, b Book) (Outcome, error) {
	data, err := Render(b)
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, Name)

	switch existing, err := os.ReadFile(path); {
	case err == nil:
		if string(existing) == string(data) {
			return Unchanged, nil
		}
		// Anything without Fabled Librarian's record is another program's,
		// including a file that does not parse: merging refuses that one.
		if _, err := recordOf(existing); err != nil {
			merged, changed, err := mergeOPF(existing, b)
			if err != nil {
				return "", fmt.Errorf("%s: %w", path, err)
			}
			if !changed {
				return Unchanged, nil
			}
			data = merged
		}
	case errors.Is(err, fs.ErrNotExist):
		// The ordinary first write.
	default:
		// An unreadable file is NOT treated as absent. Overwriting it would
		// destroy something on a permission or IO error rather than reporting
		// one, and a media mount's permissions can be wrong.
		return "", fmt.Errorf("sidecar: read existing %s: %w", path, err)
	}

	tmp, err := os.CreateTemp(dir, "."+Name+".*")
	if err != nil {
		return "", fmt.Errorf("sidecar: create temp in %s: %w", dir, err)
	}
	tmpName := tmp.Name()
	// Removed on every failure below, so a failed write leaves the folder as it
	// was rather than accumulating a dot-file per attempt. Harmless after a
	// successful rename, where the name no longer exists.
	defer os.Remove(tmpName)

	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return "", fmt.Errorf("sidecar: write %s: %w", tmpName, err)
	}
	// 0o644 rather than CreateTemp's 0o600: this file exists to be read by
	// whatever comes next, including a person and a tool running as somebody
	// else. A sidecar only its writer can read is not a migration path.
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		return "", fmt.Errorf("sidecar: chmod %s: %w", tmpName, err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("sidecar: close %s: %w", tmpName, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return "", fmt.Errorf("sidecar: place %s: %w", path, err)
	}
	return Wrote, nil
}

// removeLegacy deletes the folder's LegacyName file when it is ours. Somebody
// else's file of that name is left where it is.
func removeLegacy(dir string) error {
	path := filepath.Join(dir, LegacyName)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("sidecar: read %s: %w", path, err)
	}
	if _, err := parseRecord(data); err != nil {
		return nil
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("sidecar: remove %s: %w", path, err)
	}
	return nil
}

// Read loads the sidecar from a folder, if there is one of ours there.
//
// For adopting a tree with no database behind it — the migration case. Returns
// ErrNotOurs for somebody else's file and fs.ErrNotExist when there is none, so
// a caller walking a tree can tell "not described" from "described by another
// program" without guessing.
func Read(dir string) (Book, error) {
	data, err := os.ReadFile(filepath.Join(dir, Name))
	if err != nil {
		return Book{}, err
	}
	return Parse(data)
}
