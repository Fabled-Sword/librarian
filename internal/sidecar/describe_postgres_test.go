package sidecar

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/db/dbtest"
)

// The projection against the real schema, because every interesting thing about
// it is a join: authorship on the work and narration on the edition, aliases a
// merge left behind, a position the source wrote as text, provenance spanning two
// entity kinds. None of that exists in a fake, and a projection that reads the
// wrong table is exactly the defect a fake would hide.

type shelf struct {
	dbtest.Fixtures
	t       *testing.T
	pool    *pgxpool.Pool
	q       *dbq.Queries
	dir     string
	library pgtype.UUID
	rootID  pgtype.UUID
	work    pgtype.UUID
	edition pgtype.UUID
}

// newShelf is one catalogued audiobook whose record exercises every branch of
// the projection at once: an author with a retired spelling, a narrator on the
// edition rather than the work, a series with a text position, identifiers on
// both sides, two content files, and provenance from a person and a provider.
//
// ONE FIXTURE RATHER THAN SIX: the sidecar is a single document and the failure worth catching is one that is
// right field by field and wrong as a whole — a narrator recorded as an author, a
// file listed twice, a folder derived from the wrong side.
func newShelf(t *testing.T) *shelf {
	t.Helper()
	pool := dbtest.Pool(t, "TRUNCATE people, works, series, libraries, users CASCADE")

	s := &shelf{Fixtures: dbtest.On(t, pool), t: t, pool: pool, q: dbq.New(pool), dir: t.TempDir()}
	s.library = s.One(`INSERT INTO libraries (name, format) VALUES ('Audio', 'audiobook') RETURNING id`)
	s.rootID = s.One(`INSERT INTO root_folders (library_id, path) VALUES ($1, $2) RETURNING id`,
		s.library, s.dir)

	s.work = s.One(`INSERT INTO works (title, sort_title, subtitle, language, original_publication_date)
	                VALUES ('Roughing It', 'roughing it', 'A Tom Sawyer Novel', 'en', '2008-12-30')
	                RETURNING id`)
	s.edition = s.One(`INSERT INTO editions (library_id, format, publisher, release_date, runtime_seconds, edition_marker)
	                   VALUES ($1, 'audiobook', 'Brilliance Audio', '2011-01-04', 43200, 'GraphicAudio')
	                   RETURNING id`, s.library)
	s.Exec(`INSERT INTO edition_works (edition_id, work_id, ordinal) VALUES ($1, $2, 0)`, s.edition, s.work)

	// The author, with the spelling a merge retired — the field this
	// sidecar exists to carry, since after a merge that name is nowhere in the tree.
	author := s.One(`INSERT INTO people (name, sort_name) VALUES ('Mark Twain', 'twainmark') RETURNING id`)
	s.Exec(`INSERT INTO person_aliases (person_id, name, sort_name)
	        VALUES ($1, 'Samuel L. Clemens', 'clemenssamuell')`, author)
	s.Exec(`INSERT INTO work_contributors (work_id, person_id, role, ordinal)
	        VALUES ($1, $2, 'author', 0)`, s.work, author)

	// The narrator, on the EDITION. A projection reading only work_contributors
	// would describe this audiobook as having nobody read it.
	narrator := s.One(`INSERT INTO people (name, sort_name) VALUES ('Drew Ellis', 'hilldick') RETURNING id`)
	s.Exec(`INSERT INTO edition_contributors (edition_id, person_id, role, ordinal)
	        VALUES ($1, $2, 'narrator', 0)`, s.edition, narrator)

	sid := s.One(`INSERT INTO series (name, sort_name) VALUES ('Tom Sawyer', 'tom sawyer') RETURNING id`)
	s.Exec(`INSERT INTO work_series (work_id, series_id, position, position_sort) VALUES ($1, $2, '5', 5)`,
		s.work, sid)

	s.Exec(`INSERT INTO work_identifiers (work_id, scheme, value) VALUES ($1, 'hardcover', 'hc-1')`, s.work)
	s.Exec(`INSERT INTO edition_identifiers (edition_id, scheme, value) VALUES ($1, 'asin', 'B00TEST')`, s.edition)

	s.Exec(`INSERT INTO field_provenance (entity_kind, entity_id, field_name, source_kind, locked)
	        VALUES ('work', $1, 'title', 'human', true)`, s.work)
	s.Exec(`INSERT INTO field_provenance (entity_kind, entity_id, field_name, source_kind)
	        VALUES ('edition', $1, 'runtime_seconds', 'provider')`, s.edition)

	group := s.One(`INSERT INTO book_groupings (edition_id, status, decided_by)
	                VALUES ($1, 'confirmed', 'auto') RETURNING id`, s.edition)
	for i, name := range []string{"Roughing It - 01.m4b", "Roughing It - 02.m4b"} {
		f := s.One(`INSERT INTO media_files (content_hash, current_path, root_folder_id, size_bytes, duration_seconds)
		            VALUES ($1, $2, $3, 1024, 4399.140875) RETURNING id`,
			"hash-"+name, s.dir+"/"+name, s.rootID)
		s.Exec(`INSERT INTO grouping_members (grouping_id, media_file_id, ordinal, role)
		        VALUES ($1, $2, $3, 'content')`, group, f, i)
	}
	return s
}

func TestDescribingABookStatesEverythingARestoreNeedsPostgres(t *testing.T) {
	s := newShelf(t)
	got, err := Describe(context.Background(), s.q, s.edition)
	if err != nil {
		t.Fatalf("describe: %v", err)
	}
	if got.Dir != s.dir {
		t.Errorf("dir = %q, want the folder the files are in (%q)", got.Dir, s.dir)
	}
	b := got.Book

	if b.Writer != Writer || b.Schema != Schema {
		t.Errorf("writer/schema = %q/%d, want %q/%d", b.Writer, b.Schema, Writer, Schema)
	}
	if b.Title != "Roughing It" || b.Subtitle != "A Tom Sawyer Novel" {
		t.Errorf("title/subtitle = %q / %q", b.Title, b.Subtitle)
	}
	if b.EditionMarker != "GraphicAudio" {
		t.Errorf("edition_marker = %q, want the marker whether or not the folder states it", b.EditionMarker)
	}
	// BOTH DATES, and not one. A 2011 audiobook of a 2008 novel is two facts.
	if b.Released != "2011-01-04" || b.FirstPublished != "2008-12-30" {
		t.Errorf("released/first_published = %q / %q", b.Released, b.FirstPublished)
	}

	// THE TWO SIDES OF THE CREDIT SPLIT, each on its own side.
	byRole := map[string]Person{}
	for _, p := range b.People {
		byRole[p.Role] = p
	}
	if len(b.People) != 2 {
		t.Fatalf("people = %+v, want the author and the narrator", b.People)
	}
	if a := byRole["author"]; a.Scope != "work" || a.Name != "Mark Twain" {
		t.Errorf("author = %+v, want a work-scoped Mark Twain", a)
	} else if len(a.AlsoKnownAs) != 1 || a.AlsoKnownAs[0] != "Samuel L. Clemens" {
		// THE POINT OF THIS FIELD. Without it a reimport meets the retired
		// spelling and rebuilds the duplicate the merge removed.
		t.Errorf("also_known_as = %v, want the spelling the merge retired", a.AlsoKnownAs)
	}
	if n := byRole["narrator"]; n.Scope != "edition" || n.Name != "Drew Ellis" {
		t.Errorf("narrator = %+v, want an edition-scoped Drew Ellis", n)
	}

	if len(b.Series) != 1 || b.Series[0].Name != "Tom Sawyer" || b.Series[0].Position != "5" {
		t.Errorf("series = %+v", b.Series)
	}
	if len(b.Identifiers) != 2 {
		t.Errorf("identifiers = %+v, want one from each side", b.Identifiers)
	}

	// THE FILE LIST IS THE CLAIM "these files are this book". Names rather than
	// paths, hashes rather than names, and the grouping's ordinals.
	if len(b.Files) != 2 {
		t.Fatalf("files = %+v, want both content files", b.Files)
	}
	for i, f := range b.Files {
		if strings.Contains(f.Name, "/") {
			t.Errorf("file %d names a path (%q); a path is wrong the moment the tree moves", i, f.Name)
		}
		if f.ContentHash == "" {
			t.Errorf("file %d has no hash, so nothing can match it after a rename", i)
		}
		if f.Ordinal != i {
			t.Errorf("file %d carries ordinal %d", i, f.Ordinal)
		}
		// Exact decimal text, not a float: a float round-trip would rewrite the
		// file forever.
		if f.DurationSeconds != "4399.140875" {
			t.Errorf("duration = %q, want the stored decimal exactly", f.DurationSeconds)
		}
	}

	// PROVENANCE FROM BOTH ENTITY KINDS, with the lock. This is what lets a
	// restore tell a person's correction from a provider's guess.
	var human, provider bool
	for _, f := range b.Provenance {
		if f.Entity == "work" && f.Field == "title" && f.Source == "human" && f.Locked {
			human = true
		}
		if f.Entity == "edition" && f.Field == "runtime_seconds" && f.Source == "provider" {
			provider = true
		}
	}
	if !human || !provider {
		t.Errorf("provenance = %+v, want the locked human title and the provider runtime", b.Provenance)
	}

	// AND IT ROUND-TRIPS. A projection of a real record that cannot be read back
	// is not a migration path.
	data, err := Render(b)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	if _, err := Parse(data); err != nil {
		t.Fatalf("a described book does not parse: %v", err)
	}
}

// An edition nobody has decided the files of is REFUSED, not described with an
// empty file list. The sidecar's central claim is which files are this book, and
// a guess in the one format meant to be trustworthy is worse than no file.
func TestABookNothingHasDecidedIsNotDescribedPostgres(t *testing.T) {
	s := newShelf(t)
	loose := s.One(`INSERT INTO editions (library_id, format) VALUES ($1, 'audiobook') RETURNING id`, s.library)

	if _, err := Describe(context.Background(), s.q, loose); !errors.Is(err, ErrNothingDecided) {
		t.Errorf("describing an undecided edition = %v, want ErrNothingDecided", err)
	}
	// And the pass counts it as skipped rather than failing over it — one book's
	// trouble is not the pass's.
	sum, err := Refresh(context.Background(), s.q, nil)
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if sum.Books != 1 || sum.Wrote != 1 {
		t.Errorf("summary = %+v, want the one confirmed book written", sum)
	}
	if sum.Failed != 0 {
		t.Errorf("failed = %d, want none: %+v", sum.Failed, sum.Refusals)
	}
}

// THE IDEMPOTENCE, through the pass, against a real record. A second run on a
// library nothing has changed must write nothing at all — that is what makes the
// control safe to press and what keeps 300 mtimes still.
func TestASecondPassOverAnUnchangedLibraryWritesNothingPostgres(t *testing.T) {
	s := newShelf(t)
	ctx := context.Background()

	first, err := Refresh(ctx, s.q, nil)
	if err != nil {
		t.Fatalf("first pass: %v", err)
	}
	if first.Wrote != 1 || first.Unchanged != 0 {
		t.Fatalf("first pass = %+v, want one written", first)
	}

	second, err := Refresh(ctx, s.q, nil)
	if err != nil {
		t.Fatalf("second pass: %v", err)
	}
	if second.Wrote != 0 || second.Unchanged != 1 {
		t.Errorf("second pass = %+v, want nothing written and one unchanged", second)
	}

	// A change to the record DOES produce a write, or "unchanged" would just mean
	// "never updated".
	s.Exec(`UPDATE works SET subtitle = 'A Novel' WHERE id = $1`, s.work)
	third, err := Refresh(ctx, s.q, nil)
	if err != nil {
		t.Fatalf("third pass: %v", err)
	}
	if third.Wrote != 1 {
		t.Errorf("third pass = %+v, want the changed book rewritten", third)
	}
	on, err := Read(s.dir)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if on.Subtitle != "A Novel" {
		t.Errorf("subtitle on disk = %q, want the corrected one", on.Subtitle)
	}
}

// A folder two books share is described by neither: one metadata.opf there
// would speak for both. The book alone in its folder is described as before.
func TestABookSharingItsFolderIsNotDescribedPostgres(t *testing.T) {
	s := newShelf(t)
	if _, err := Describe(context.Background(), s.q, s.edition); err != nil {
		t.Fatalf("describing the book alone in its folder: %v", err)
	}

	other := s.One(`INSERT INTO editions (library_id, format) VALUES ($1, 'audiobook') RETURNING id`, s.library)
	group := s.One(`INSERT INTO book_groupings (edition_id, status, decided_by)
	                VALUES ($1, 'confirmed', 'auto') RETURNING id`, other)
	f := s.One(`INSERT INTO media_files (content_hash, current_path, root_folder_id, size_bytes)
	            VALUES ('another book', $1, $2, 1) RETURNING id`, s.dir+"/Another Book.m4b", s.rootID)
	s.Exec(`INSERT INTO grouping_members (grouping_id, media_file_id, ordinal, role) VALUES ($1, $2, 0, 'content')`, group, f)

	if _, err := Describe(context.Background(), s.q, s.edition); !errors.Is(err, ErrSharedFolder) {
		t.Errorf("describing a book that shares its folder = %v, want ErrSharedFolder", err)
	}
	if _, err := os.Stat(filepath.Join(s.dir, Name)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a metadata.opf was written into the shared folder: %v", err)
	}
}
