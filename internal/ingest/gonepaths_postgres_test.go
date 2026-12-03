package ingest

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbtest"
)

// Paths the disk no longer has, against a real database and a real
// directory. The shape is a real one, after one of three
// folders holding the same audiobook tracks: every track still on record at
// all three, one of which is gone.

type goneLib struct {
	*rewriteLib
	dir string
}

func newGoneLib(t *testing.T) *goneLib {
	t.Helper()
	pool := placementPool(t)
	l := &goneLib{rewriteLib: &rewriteLib{Fixtures: dbtest.On(t, pool), t: t, pool: pool}, dir: t.TempDir()}
	l.lib = l.One(`INSERT INTO libraries (name, format) VALUES ('Audiobooks', 'audiobook') RETURNING id`)
	l.root = l.One(`INSERT INTO root_folders (library_id, path) VALUES ($1, $2) RETURNING id`, l.lib, l.dir)
	if err := l.pool.QueryRow(context.Background(), `SELECT now() - interval '1 hour'`).Scan(&l.since); err != nil {
		t.Fatalf("since: %v", err)
	}
	return l
}

// onDisk writes a file under the root and returns its absolute path.
func (l *goneLib) onDisk(rel string) string {
	l.t.Helper()
	p := filepath.Join(l.dir, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		l.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("track"), 0o644); err != nil {
		l.t.Fatal(err)
	}
	return p
}

// payload records one file at each of paths, the first as its current_path,
// every path last seen `seen` ago.
func (l *goneLib) payload(hash, seen string, paths ...string) pgtype.UUID {
	l.t.Helper()
	id := l.One(`INSERT INTO media_files (content_hash, current_path, root_folder_id, size_bytes, last_seen)
	             VALUES ($1, $2, $3, 1, now()) RETURNING id`, l.t.Name()+hash, paths[0], l.root)
	for _, p := range paths {
		l.Exec(`INSERT INTO media_file_paths (media_file_id, root_folder_id, path, last_seen)
		        VALUES ($1, $2, $3, now() - $4::interval)`, id, l.root, p, seen)
	}
	return id
}

func (l *goneLib) paths(id pgtype.UUID) []string {
	l.t.Helper()
	rows, err := l.pool.Query(context.Background(),
		`SELECT path FROM media_file_paths WHERE media_file_id = $1 ORDER BY path`, id)
	if err != nil {
		l.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			l.t.Fatal(err)
		}
		out = append(out, p)
	}
	return out
}

func (l *goneLib) currentPath(id pgtype.UUID) string {
	l.t.Helper()
	var p string
	if err := l.pool.QueryRow(context.Background(),
		`SELECT current_path FROM media_files WHERE id = $1`, id).Scan(&p); err != nil {
		l.t.Fatal(err)
	}
	return p
}

func (l *goneLib) forget() (int, []DirectoryError) {
	l.t.Helper()
	r := Runner{Pool: l.pool, Target: Target{LibraryID: l.lib, RootFolderID: l.root, Format: "audiobook"}, SeenSince: l.since}
	return r.forgetGonePaths(context.Background(), l.dir)
}

// The case: a deleted folder's copy is forgotten, the surviving
// copy stays, and the catalogue stops showing the path that is gone.
func TestAPathTheDiskNoLongerHasIsForgottenPostgres(t *testing.T) {
	l := newGoneLib(t)
	kept := l.onDisk("Stanley Weyman/24 - Under the Red Robe (1894)/06 Track 6.mp3")
	gone := filepath.Join(l.dir, "Adventure Classics/Disc 2/06 Track 6.mp3")
	id := l.payload("track6", "2 days", gone, kept)

	n, errs := l.forget()
	if len(errs) != 0 {
		t.Fatalf("errors: %v", errs)
	}
	if n != 1 {
		t.Errorf("forgot %d paths, want 1", n)
	}
	if got := l.paths(id); len(got) != 1 || got[0] != kept {
		t.Errorf("paths = %v, want only %s", got, kept)
	}
	if got := l.currentPath(id); got != kept {
		t.Errorf("current_path = %s, want it moved to %s", got, kept)
	}
}

// Falsifiers. A pass that dropped every unseen path would pass the
// test above; each of these is a path it must keep.
func TestAPathIsKeptUnlessTheDiskSaysItIsGonePostgres(t *testing.T) {
	t.Run("unseen by the scan but still on disk", func(t *testing.T) {
		// A file still settling, or one the scan could not read, is passed
		// over without being refreshed. It is still there.
		l := newGoneLib(t)
		a := l.onDisk("A/one.mp3")
		b := l.onDisk("B/one.mp3")
		id := l.payload("settling", "2 days", a, b)
		if n, _ := l.forget(); n != 0 {
			t.Errorf("forgot %d paths of files on disk", n)
		}
		if got := l.paths(id); len(got) != 2 {
			t.Errorf("paths = %v, want both kept", got)
		}
	})
	t.Run("the payload's last path", func(t *testing.T) {
		// Gone from everywhere is a vanished book, which Forget decides.
		l := newGoneLib(t)
		l.onDisk("keeps the root non-empty.txt")
		gone := filepath.Join(l.dir, "Gone/only.mp3")
		id := l.payload("last", "2 days", gone)
		if n, _ := l.forget(); n != 0 {
			t.Errorf("forgot the last path of a payload")
		}
		if got := l.paths(id); len(got) != 1 {
			t.Errorf("paths = %v, want the last one kept", got)
		}
	})
	t.Run("gone from disk but seen by this scan", func(t *testing.T) {
		l := newGoneLib(t)
		kept := l.onDisk("A/two.mp3")
		gone := filepath.Join(l.dir, "B/two.mp3")
		id := l.payload("fresh", "1 minute", gone, kept)
		if n, _ := l.forget(); n != 0 {
			t.Errorf("forgot a path this scan saw")
		}
		if got := l.paths(id); len(got) != 2 {
			t.Errorf("paths = %v, want both kept", got)
		}
	})
	t.Run("a root with nothing in it", func(t *testing.T) {
		// An unmounted share is an empty directory, and every path under it
		// answers "does not exist". That proves nothing.
		l := newGoneLib(t)
		a := filepath.Join(l.dir, "A/three.mp3")
		b := filepath.Join(l.dir, "B/three.mp3")
		id := l.payload("unmounted", "2 days", a, b)
		n, errs := l.forget()
		if n != 0 {
			t.Errorf("forgot %d paths under an empty root", n)
		}
		if len(errs) != 1 || !strings.Contains(errs[0].Err.Error(), "empty") {
			t.Errorf("errors = %v, want the empty root reported", errs)
		}
		if got := l.paths(id); len(got) != 2 {
			t.Errorf("paths = %v, want both kept", got)
		}
	})
}
