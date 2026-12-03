package editions

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

// A book held twice INSIDE one edition, against a real database and a
// real directory.

type heldTwiceBook struct {
	grouping pgtype.UUID
	first    []string
	second   []string
}

// putHeldTwice catalogues one audiobook edition whose grouping holds two copies
// of n tracks, one in each folder, every position one recording. The first
// folder was seen a day before the second.
func (s *shelf) putHeldTwice(firstDir, secondDir string, n int) heldTwiceBook {
	s.t.Helper()
	return s.putMergedTwice(firstDir, secondDir, n, -1)
}

// putMergedTwice is putHeldTwice with one folder's copy held the way a `same`
// merge leaves it: role 'duplicate', numbered after the other copy's
// positions. dup is that folder's index (0 the first seen, 1 the second), or
// -1 for neither.
func (s *shelf) putMergedTwice(firstDir, secondDir string, n, dup int) heldTwiceBook {
	s.t.Helper()
	s.Exec(`UPDATE libraries SET format = 'audiobook' WHERE id = $1`, s.lib)
	root := s.One(`SELECT id FROM root_folders WHERE library_id = $1`, s.lib)
	work := s.One(`INSERT INTO works (title, sort_title) VALUES ('The Moon Maid', 'moon maid') RETURNING id`)
	ed := s.One(`INSERT INTO editions (library_id, format) VALUES ($1, 'audiobook') RETURNING id`, s.lib)
	s.Exec(`INSERT INTO edition_works (edition_id, work_id, ordinal) VALUES ($1, $2, 0)`, ed, work)
	g := s.One(`INSERT INTO book_groupings (edition_id, status, decided_by) VALUES ($1, 'confirmed', 'auto') RETURNING id`, ed)

	b := heldTwiceBook{grouping: g}
	for i, dir := range []string{firstDir, secondDir} {
		for ord := range n {
			file := filepath.Join(s.root, dir, fmt.Sprintf("track (%d).mp3", ord+1))
			if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
				s.t.Fatal(err)
			}
			if err := os.WriteFile(file, []byte(file), 0o600); err != nil {
				s.t.Fatal(err)
			}
			mf := s.One(`INSERT INTO media_files (content_hash, current_path, size_bytes, root_folder_id, first_seen)
			             VALUES ($1, $2, 10, $3, now() - $4::interval) RETURNING id`,
				s.t.Name()+file, file, root, fmt.Sprintf("%d days", 2-i))
			s.Exec(`INSERT INTO media_file_paths (media_file_id, root_folder_id, path) VALUES ($1, $2, $3)`, mf, root, file)
			s.Exec(`INSERT INTO file_fingerprints (media_file_id, kind, value) VALUES ($1, 'audio_stream_sha256', $2)`,
				mf, fmt.Sprintf("recording-%d", ord))
			role, at := "content", ord
			if i == dup {
				role, at = "duplicate", n+ord
			}
			s.Exec(`INSERT INTO grouping_members (grouping_id, media_file_id, ordinal, role) VALUES ($1, $2, $3, $4)`,
				g, mf, at, role)
			if i == 0 {
				b.first = append(b.first, file)
			} else {
				b.second = append(b.second, file)
			}
		}
	}
	return b
}

func countOnDisk(files []string) int {
	n := 0
	for _, f := range files {
		if _, err := os.Stat(f); err == nil {
			n++
		}
	}
	return n
}

func (s *shelf) settle() Pass {
	s.t.Helper()
	got, err := SettleCopiesWithin(context.Background(), s.pool, slog.New(slog.NewTextHandler(io.Discard, nil)), s.lib)
	if err != nil {
		s.t.Fatalf("settle: %v", err)
	}
	return got
}

// roles is every member's role in the book, in a fixed order, so a test can
// tell whether a settle changed anything.
func (s *shelf) roles(grouping pgtype.UUID) string {
	s.t.Helper()
	var out string
	if err := s.pool.QueryRow(context.Background(),
		`SELECT coalesce(string_agg(role, ',' ORDER BY media_file_id), '') FROM grouping_members WHERE grouping_id = $1`,
		grouping).Scan(&out); err != nil {
		s.t.Fatal(err)
	}
	return out
}

// The later copy stays on disk and in the book, marked 'duplicate', so the
// book plays one whole copy at every position.
func TestABookHoldingItsRecordingTwicePlaysOneCopyPostgres(t *testing.T) {
	s := newShelf(t)
	b := s.putHeldTwice("Edgar Rice Burroughs/The Moon Maid/3 - The Moon Maid (2016)",
		"Edgar Rice Burroughs/The Moon Maid/10 - The Moon Maid (2016)", 3)

	if got := s.settle(); got.Settled != 1 {
		t.Fatalf("settle = %+v, want one book settled", got)
	}
	if n := countOnDisk(b.first) + countOnDisk(b.second); n != 6 {
		t.Errorf("%d of both copies' 6 files are on disk — nothing on disk changes", n)
	}
	if n := s.Count(`SELECT count(*) FROM grouping_members WHERE grouping_id = $1`, b.grouping); n != 6 {
		t.Errorf("the book holds %d files, want both copies' 6", n)
	}
	if n := s.Count(`SELECT count(DISTINCT ordinal) FROM grouping_members WHERE grouping_id = $1 AND role = 'content'`,
		b.grouping); n != 3 {
		t.Errorf("the book plays %d positions, want 3", n)
	}
	if n := s.Count(`SELECT count(*) FROM grouping_members gm JOIN media_files mf ON mf.id = gm.media_file_id
	                 WHERE gm.grouping_id = $1 AND gm.role = 'content' AND mf.current_path LIKE '%/10 - %'`, b.grouping); n != 0 {
		t.Errorf("%d files of the later copy still play", n)
	}
	// A second settle changes nothing.
	before := s.roles(b.grouping)
	if got := s.settle(); got.Settled != 0 || s.roles(b.grouping) != before {
		t.Errorf("a second settle = %+v and changed the book", got)
	}
}

// A COPY A MERGE MARKED 'duplicate': the copy that stays plays, either way
// round — when it is the one the merge called the duplicate, it becomes the
// book's content.
func TestTheCopyThatStaysPlaysWhicheverAMergeMarkedPostgres(t *testing.T) {
	for _, c := range []struct {
		name string
		dup  int
	}{
		{"the later copy is the duplicate", 1},
		{"the copy that stays is the duplicate", 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newShelf(t)
			b := s.putMergedTwice("Edward Bulwer-Lytton/The Coming Race",
				"Edward Bulwer-Lytton/Edward Bulwer-Lytton - The Coming Race [Unabridged] 32k", 2, c.dup)

			s.settle()
			if n := countOnDisk(b.first) + countOnDisk(b.second); n != 4 {
				t.Errorf("%d of both copies' 4 files are on disk — nothing on disk changes", n)
			}
			if n := s.Count(`SELECT count(*) FROM grouping_members gm JOIN media_files mf ON mf.id = gm.media_file_id
			                 WHERE gm.grouping_id = $1 AND gm.role = 'content' AND mf.current_path LIKE '%/The Coming Race/%'`,
				b.grouping); n != 2 {
				t.Errorf("the book plays %d files of the copy that stays, want its 2", n)
			}
			if n := s.Count(`SELECT count(*) FROM grouping_members WHERE grouping_id = $1 AND role = 'content'`,
				b.grouping); n != 2 {
				t.Errorf("the book plays %d files, want 2", n)
			}
		})
	}
}

// Falsifiers: each is a book the settle must leave exactly as it is.
func TestABookHeldTwiceIsLeftAsItIsWhenItShouldBePostgres(t *testing.T) {
	for _, c := range []struct {
		name  string
		spoil func(s *shelf, b heldTwiceBook)
	}{
		{"one position is a different recording", func(s *shelf, b heldTwiceBook) {
			s.Exec(`UPDATE file_fingerprints SET value = 'another recording'
			         WHERE media_file_id = (SELECT id FROM media_files WHERE current_path = $1)`, b.second[1])
		}},
		{"a merged duplicate is a different recording", func(s *shelf, b heldTwiceBook) {
			s.Exec(`UPDATE grouping_members SET role = 'duplicate', ordinal = ordinal + 3
			         WHERE media_file_id IN (SELECT id FROM media_files WHERE current_path LIKE '%/second/%')`)
			s.Exec(`UPDATE file_fingerprints SET value = 'another recording'
			         WHERE media_file_id = (SELECT id FROM media_files WHERE current_path = $1)`, b.second[0])
		}},
		{"the copy that would play is not on disk", func(s *shelf, b heldTwiceBook) {
			if err := os.Remove(b.first[2]); err != nil {
				s.t.Fatal(err)
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newShelf(t)
			b := s.putHeldTwice("A/Book/first", "A/Book/second", 3)
			c.spoil(s, b)
			before := s.roles(b.grouping)

			if got := s.settle(); got.Settled != 0 || got.Left != 1 {
				t.Errorf("settle = %+v, want the book left as it is", got)
			}
			if after := s.roles(b.grouping); after != before {
				t.Errorf("roles %q became %q", before, after)
			}
		})
	}
}
