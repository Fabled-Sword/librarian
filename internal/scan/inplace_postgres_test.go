package scan

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/assets"
	"github.com/Fabled-Sword/librarian/internal/epubtest"
	"github.com/Fabled-Sword/librarian/internal/settings"
)

// snapshot is every file and folder under root as the disk has it: its kind,
// size, modification time, inode and, for a file, its bytes' hash. Two equal
// snapshots mean nothing under root was created, removed, moved, renamed or
// rewritten in between.
func snapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		ino := uint64(0)
		if st, ok := info.Sys().(*syscall.Stat_t); ok {
			ino = st.Ino
		}
		line := fmt.Sprintf("%v %d %s %d", info.Mode(), info.Size(), info.ModTime().UTC().Format(time.RFC3339Nano), ino)
		if info.Mode().IsRegular() {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			sum := sha256.Sum256(data)
			line += " " + hex.EncodeToString(sum[:])
		}
		rel, _ := filepath.Rel(root, path)
		out[rel] = line
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// A full scan, with every pass that follows it, leaves the library exactly as
// it found it — a book with another book in its folder, a copy of it filed
// twice, another program's metadata.opf and cover, and a file that is no book
// — and catalogues the books all the same. Twice, because the second scan of
// a known library takes the other road through ingest.
func TestAScanLeavesTheLibraryExactlyAsItFoundItPostgres(t *testing.T) {
	ctx := context.Background()
	pool, q := testPool(t)
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))

	dir := t.TempDir()
	book := filepath.Join(dir, "Mary Shelley", "Frankenstein")
	if err := os.MkdirAll(book, 0o755); err != nil {
		t.Fatal(err)
	}
	epubtest.WriteTitled(t, filepath.Join(book, "Frankenstein.epub"), "Frankenstein", "Mary Shelley")
	epubtest.WriteTitled(t, filepath.Join(book, "The Last Man.epub"), "The Last Man", "Mary Shelley")
	for name, body := range map[string]string{
		"metadata.opf": `<?xml version="1.0" encoding="utf-8"?>
<package xmlns="http://www.idpf.org/2007/opf" version="2.0">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:opf="http://www.idpf.org/2007/opf">
    <dc:title>Frankenstein</dc:title>
    <dc:creator opf:role="aut">Mary Shelley</dc:creator>
    <dc:identifier opf:scheme="ISBN">9780000000071</dc:identifier>
  </metadata>
</package>
`,
		"cover.jpg": "\xff\xd8\xff\xe0 not really a jpeg",
	} {
		if err := os.WriteFile(filepath.Join(book, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	copied, err := os.ReadFile(filepath.Join(book, "Frankenstein.epub"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "Unsorted"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{
		"Unsorted/Frankenstein.epub": copied,
		"Unsorted/notes.txt":         []byte("read these next"),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Settled: a scan passes over files written in the last few seconds.
	settled := time.Now().Add(-time.Hour)
	if err := filepath.WalkDir(dir, func(path string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Chtimes(path, settled, settled)
	}); err != nil {
		t.Fatal(err)
	}
	before := snapshot(t, dir)

	var library, root pgtype.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO libraries (name, format) VALUES ('Books', 'ebook') RETURNING id`).Scan(&library); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO root_folders (library_id, path) VALUES ($1, $2) RETURNING id`,
		library, dir).Scan(&root); err != nil {
		t.Fatal(err)
	}

	svc := New(pool, settings.New(q, quiet), assets.New(t.TempDir(), q, quiet), quiet)
	svc.mu.Lock()
	svc.base = ctx
	svc.mu.Unlock()

	for pass := 1; pass <= 2; pass++ {
		row, err := svc.Begin(ctx, root, pgtype.UUID{}, ModeFull)
		if err != nil {
			t.Fatalf("scan %d: begin: %v", pass, err)
		}
		waitCtx, stop := context.WithTimeout(ctx, time.Minute)
		svc.Wait(waitCtx)
		stop()

		var state string
		if err := pool.QueryRow(ctx, `SELECT state FROM scans WHERE id = $1`, row.ID).Scan(&state); err != nil {
			t.Fatal(err)
		}
		if state != StateSucceeded {
			t.Fatalf("scan %d ended %s", pass, state)
		}
		after := snapshot(t, dir)
		for path, was := range before {
			if now, ok := after[path]; !ok {
				t.Errorf("scan %d: %s is gone", pass, path)
			} else if now != was {
				t.Errorf("scan %d: %s changed:\n was %s\n now %s", pass, path, was, now)
			}
		}
		for path := range after {
			if _, ok := before[path]; !ok {
				t.Errorf("scan %d: %s appeared", pass, path)
			}
		}
	}

	var books int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM book_groupings`).Scan(&books); err != nil {
		t.Fatal(err)
	}
	if books < 2 {
		t.Errorf("%d books catalogued, want Frankenstein and The Last Man", books)
	}
}
