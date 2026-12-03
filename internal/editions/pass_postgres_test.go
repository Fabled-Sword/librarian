package editions

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/db/dbtest"
)

// One copy per book per format, against a real database and a
// real directory.

type shelf struct {
	dbtest.Fixtures
	t    *testing.T
	pool *pgxpool.Pool
	lib  pgtype.UUID
	root string
}

func newShelf(t *testing.T) *shelf {
	t.Helper()
	pool := dbtest.Pool(t, "TRUNCATE libraries, works, people CASCADE")
	s := &shelf{Fixtures: dbtest.On(t, pool), t: t, pool: pool, root: t.TempDir()}
	s.lib = s.One(`INSERT INTO libraries (name, format) VALUES ('Books', 'ebook') RETURNING id`)
	s.One(`INSERT INTO root_folders (library_id, path) VALUES ($1, $2) RETURNING id`, s.lib, s.root)
	return s
}

type copyOnShelf struct {
	edition pgtype.UUID
	file    string
}

// put catalogues one copy: a file on disk, its media row, an edition of its
// own work credited to author, a grouping holding the file. age orders them:
// the copy put with the larger age was catalogued first.
func (s *shelf) put(rel, title, author, age string) copyOnShelf {
	s.t.Helper()
	file := filepath.Join(s.root, rel)
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		s.t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(rel), 0o600); err != nil {
		s.t.Fatal(err)
	}
	work := s.One(`INSERT INTO works (title, sort_title) VALUES ($1, lower($1)) RETURNING id`, title)
	person := s.One(`INSERT INTO people (name, sort_name) VALUES ($1, $1) RETURNING id`, author)
	s.Exec(`INSERT INTO work_contributors (work_id, person_id, role) VALUES ($1, $2, 'author')`, work, person)
	ed := s.One(`INSERT INTO editions (library_id, format, created_at) VALUES ($1, 'ebook', now() - $2::interval) RETURNING id`,
		s.lib, age)
	s.Exec(`INSERT INTO edition_works (edition_id, work_id, ordinal) VALUES ($1, $2, 0)`, ed, work)
	root := s.One(`SELECT id FROM root_folders WHERE library_id = $1`, s.lib)
	mf := s.One(`INSERT INTO media_files (content_hash, current_path, size_bytes, root_folder_id)
	             VALUES ($1, $2, $3, $4) RETURNING id`, s.t.Name()+rel, file, len(rel), root)
	s.Exec(`INSERT INTO media_file_paths (media_file_id, root_folder_id, path) VALUES ($1, $2, $3)`, mf, root, file)
	g := s.One(`INSERT INTO book_groupings (edition_id, status, decided_by) VALUES ($1, 'confirmed', 'auto') RETURNING id`, ed)
	s.Exec(`INSERT INTO grouping_members (grouping_id, media_file_id, ordinal) VALUES ($1, $2, 0)`, g, mf)
	return copyOnShelf{edition: ed, file: file}
}

func (s *shelf) held() []Twice {
	s.t.Helper()
	got, err := HeldTwice(context.Background(), dbq.New(s.pool), s.lib)
	if err != nil {
		s.t.Fatalf("held twice: %v", err)
	}
	return got
}

func (s *shelf) there(c copyOnShelf) (onDisk, catalogued bool) {
	_, err := os.Stat(c.file)
	return err == nil, s.Count(`SELECT count(*) FROM editions WHERE id = $1`, c.edition) == 1
}

// The Warlord of Mars and its "(Edition 2)" copy: one book held twice, the
// first catalogued named as the copy usually kept. Both copies stay, on disk and in the
// catalogue: the finding is for a person to act on in the program that filed
// them.
func TestABookHeldTwiceIsListedAndBothCopiesStayPostgres(t *testing.T) {
	s := newShelf(t)
	first := s.put("Edgar Rice Burroughs/The Warlord of Mars/The Warlord of Mars.epub", "The Warlord of Mars", "Edgar Rice Burroughs", "20 days")
	second := s.put("Edgar Rice Burroughs/The Warlord of Mars (Edition 2)/The Warlord of Mars.epub", "The Warlord of Mars", "Edgar Rice Burroughs", "1 hour")

	got := s.held()
	if len(got) != 1 || got[0].Unsure || got[0].Keep != first.edition || got[0].Other != second.edition {
		t.Fatalf("held twice = %+v, want one sure pair, the first copy kept", got)
	}
	for name, c := range map[string]copyOnShelf{"first": first, "later": second} {
		if disk, cat := s.there(c); !disk || !cat {
			t.Errorf("the %s copy: on disk %v, catalogued %v — both stay", name, disk, cat)
		}
	}
}

// Falsifiers: a pair the metadata cannot settle is at most unsure, never
// named as one book held twice.
func TestAPairThatMayBeTwoEditionsIsNotSurePostgres(t *testing.T) {
	for _, c := range []struct {
		name  string
		setup func(s *shelf, first, second copyOnShelf)
	}{
		{"the later copy names an edition the metadata cannot confirm", func(s *shelf, first, second copyOnShelf) {
			s.Exec(`UPDATE editions SET edition_marker = 'GraphicAudio' WHERE id = $1`, second.edition)
		}},
		{"they are parts of one book", func(s *shelf, first, second copyOnShelf) {
			s.Exec(`UPDATE editions SET part_index = 1, part_count = 2 WHERE id = $1`, first.edition)
			s.Exec(`UPDATE editions SET part_index = 2, part_count = 2 WHERE id = $1`, second.edition)
		}},
		{"Hardcover names two editions from their own ISBNs", func(s *shelf, first, second copyOnShelf) {
			s.Exec(`INSERT INTO hardcover_links (edition_id, state, book_id, edition_hc_id, how)
			        VALUES ($1, 'linked', 103241, 1, 'isbn'), ($2, 'linked', 103241, 2, 'isbn')`,
				first.edition, second.edition)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newShelf(t)
			first := s.put("B/The Warlord of Mars/The Warlord of Mars.epub", "The Warlord of Mars", "Edgar Rice Burroughs", "20 days")
			second := s.put("B/The Warlord of Mars (Edition 2)/The Warlord of Mars.epub", "The Warlord of Mars", "Edgar Rice Burroughs", "1 hour")
			c.setup(s, first, second)

			for _, tw := range s.held() {
				if !tw.Unsure {
					t.Errorf("held twice = %+v, want no sure pair", tw)
				}
			}
		})
	}
}

// Two different books are never a pair, whatever else they share.
func TestTwoBooksByOneAuthorAreNotAPairPostgres(t *testing.T) {
	s := newShelf(t)
	s.put("B/The Warlord of Mars/The Warlord of Mars.epub", "The Warlord of Mars", "Edgar Rice Burroughs", "20 days")
	s.put("B/The Gods of Mars/The Gods of Mars.epub", "The Gods of Mars", "Edgar Rice Burroughs", "1 hour")
	if got := s.held(); len(got) != 0 {
		t.Errorf("held twice = %+v, want none", got)
	}
}
