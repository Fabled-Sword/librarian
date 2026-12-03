package api

import (
	"encoding/xml"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbtest"
)

// The OPDS catalogue against a real database: an e-reader app signed in as a
// reader sees exactly the ebooks that reader's shelf shows, and can download
// them, and nothing else.

const atomNS = "http://www.w3.org/2005/Atom"

type atomLink struct {
	Rel  string `xml:"rel,attr"`
	Href string `xml:"href,attr"`
	Type string `xml:"type,attr"`
}

type atomFeed struct {
	XMLName xml.Name   `xml:"http://www.w3.org/2005/Atom feed"`
	Links   []atomLink `xml:"http://www.w3.org/2005/Atom link"`
	Entries []struct {
		Title   string `xml:"http://www.w3.org/2005/Atom title"`
		Authors []struct {
			Name string `xml:"http://www.w3.org/2005/Atom name"`
		} `xml:"http://www.w3.org/2005/Atom author"`
		Language string     `xml:"http://purl.org/dc/terms/ language"`
		Links    []atomLink `xml:"http://www.w3.org/2005/Atom link"`
	} `xml:"http://www.w3.org/2005/Atom entry"`
}

func (f atomFeed) titles() []string {
	out := make([]string, 0, len(f.Entries))
	for _, e := range f.Entries {
		out = append(out, e.Title)
	}
	return out
}

func (f atomFeed) link(rel string) (atomLink, bool) {
	for _, l := range f.Links {
		if l.Rel == rel {
			return l, true
		}
	}
	return atomLink{}, false
}

type opdsShelf struct {
	h     *harness
	t     *testing.T
	token string
	user  pgtype.UUID
	dir   string
	// roots holds one root folder per library: a root folder's path is
	// unique, so every book in a library shares its library's.
	roots map[pgtype.UUID]pgtype.UUID
}

// newOPDSShelf is a reader who may see one ebook library and one audiobook
// library, and reads English; a second ebook library they may not see.
func newOPDSShelf(t *testing.T) (*opdsShelf, pgtype.UUID, pgtype.UUID, pgtype.UUID) {
	h := newHarness(t)
	one := dbtest.On(t, h.pool).One
	mine := one(`INSERT INTO libraries (name, format) VALUES ('Ebooks', 'ebook') RETURNING id`)
	theirs := one(`INSERT INTO libraries (name, format) VALUES ('Private', 'ebook') RETURNING id`)
	audio := one(`INSERT INTO libraries (name, format) VALUES ('Audiobooks', 'audiobook') RETURNING id`)
	uid, token := h.user(t, "reader", "read")
	h.grant(t, uid, mine, false)
	h.grant(t, uid, audio, false)
	h.exec(t, `UPDATE users SET languages = ARRAY['en'] WHERE id = $1`, uid)
	return &opdsShelf{h: h, t: t, token: token, user: uid, dir: t.TempDir(), roots: map[pgtype.UUID]pgtype.UUID{}}, mine, theirs, audio
}

// book puts one book in lib with its files (names; a name starting "sample:"
// is a publisher's sample), each a real file on disk, and returns the
// edition and its first file.
func (s *opdsShelf) book(lib pgtype.UUID, format, title, author, lang string, files ...string) (edition, firstFile pgtype.UUID) {
	s.t.Helper()
	one := dbtest.On(s.t, s.h.pool).One
	root, ok := s.roots[lib]
	if !ok {
		dir := filepath.Join(s.dir, db.UUIDString(lib))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			s.t.Fatal(err)
		}
		root = one(`INSERT INTO root_folders (library_id, path) VALUES ($1, $2) RETURNING id`, lib, dir)
		s.roots[lib] = root
	}
	work := one(`INSERT INTO works (title, sort_title) VALUES ($1, lower($1)) RETURNING id`, title)
	edition = one(`INSERT INTO editions (library_id, format, language, created_at)
	               VALUES ($1, $2, NULLIF($3, ''), clock_timestamp()) RETURNING id`, lib, format, lang)
	s.h.exec(s.t, `INSERT INTO edition_works (edition_id, work_id, ordinal) VALUES ($1, $2, 0)`, edition, work)
	if author != "" {
		person := one(`INSERT INTO people (name, sort_name) VALUES ($1, $1) RETURNING id`, author)
		s.h.exec(s.t, `INSERT INTO work_contributors (work_id, person_id, role) VALUES ($1, $2, 'author')`, work, person)
	}
	grouping := one(`INSERT INTO book_groupings (edition_id, status, decided_by) VALUES ($1, 'confirmed', 'auto') RETURNING id`, edition)
	for i, name := range files {
		role := "content"
		if rest, ok := strings.CutPrefix(name, "sample:"); ok {
			role, name = "sample", rest
		}
		path := filepath.Join(s.dir, db.UUIDString(lib), title+"-"+name)
		if err := os.WriteFile(path, []byte("book bytes"), 0o600); err != nil {
			s.t.Fatal(err)
		}
		file := one(`INSERT INTO media_files (content_hash, current_path, root_folder_id, size_bytes)
		             VALUES ($1, $2, $3, 10) RETURNING id`, path, path, root)
		s.h.exec(s.t, `INSERT INTO grouping_members (grouping_id, media_file_id, ordinal, role) VALUES ($1, $2, $3, $4)`,
			grouping, file, i, role)
		if i == 0 {
			firstFile = file
		}
	}
	return edition, firstFile
}

// get asks for path as an app does: Basic, the reader's username and token.
// path is the address the server answers at, as the feeds' own links give it;
// the harness serves the /api subtree on its own, so the prefix comes off.
func (s *opdsShelf) get(path string) *httptest.ResponseRecorder {
	s.t.Helper()
	r := httptest.NewRequest(http.MethodGet, strings.TrimPrefix(path, "/api"), nil)
	r.SetBasicAuth("reader", s.token)
	w := httptest.NewRecorder()
	s.h.handler.ServeHTTP(w, r)
	return w
}

func (s *opdsShelf) feed(path, kind string) atomFeed {
	s.t.Helper()
	w := s.get(path)
	if w.Code != http.StatusOK {
		s.t.Fatalf("%s = %d %s", path, w.Code, w.Body)
	}
	if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "profile=opds-catalog") || !strings.Contains(ct, "kind="+kind) {
		s.t.Errorf("%s Content-Type = %q, want an OPDS %s feed", path, ct, kind)
	}
	var f atomFeed
	if err := xml.Unmarshal(w.Body.Bytes(), &f); err != nil {
		s.t.Fatalf("%s is not Atom: %v\n%s", path, err, w.Body)
	}
	return f
}

func TestOPDSListsOnlyTheEbooksTheReadersShelfShowsPostgres(t *testing.T) {
	s, mine, theirs, audio := newOPDSShelf(t)
	_, epub := s.book(mine, "ebook", "Dracula", "Bram Stoker", "en", "a.epub", "b.mobi", "sample:c.epub")
	s.book(mine, "ebook", "Frankenstein", "Mary Shelley", "fr", "a.epub")
	_, hidden := s.book(theirs, "ebook", "Kept Apart", "Someone Else", "en", "a.epub")
	s.book(audio, "audiobook", "The Time Machine", "H. G. Wells", "en", "a.mp3")

	root := s.feed("/api/opds", "navigation")
	if got := root.titles(); !slices.Equal(got, []string{"New arrivals", "All books", "Authors", "Series"}) {
		t.Errorf("root = %v", got)
	}
	if l, ok := root.link("search"); !ok || l.Type != openSearchType {
		t.Errorf("root search link = %+v, want the OpenSearch description", l)
	}

	books := s.feed("/api/opds/books", "acquisition")
	// Not Frankenstein (a language the reader does not read), not Kept Apart
	// (a library they may not see), not The Time Machine (an audiobook).
	if got := books.titles(); !slices.Equal(got, []string{"Dracula"}) {
		t.Fatalf("books = %v, want only Dracula", got)
	}
	e := books.Entries[0]
	if len(e.Authors) != 1 || e.Authors[0].Name != "Bram Stoker" || e.Language != "en" {
		t.Errorf("Dracula's entry = authors %v, language %q", e.Authors, e.Language)
	}
	var types []string
	var download string
	for _, l := range e.Links {
		if l.Rel == relAcquisition {
			types = append(types, l.Type)
			if l.Type == "application/epub+zip" {
				download = l.Href
			}
		}
	}
	// The sample is not the book.
	if !slices.Equal(types, []string{"application/epub+zip", "application/x-mobipocket-ebook"}) {
		t.Errorf("Dracula's downloads = %v, want the EPUB and the MOBI only", types)
	}
	if download != "/api/opds/media/"+db.UUIDString(epub)+"/download" {
		t.Errorf("EPUB download = %q", download)
	}
	if w := s.get(download); w.Code != http.StatusOK || w.Body.String() != "book bytes" {
		t.Errorf("downloading the EPUB = %d %q, want the file", w.Code, w.Body)
	}
	if w := s.get("/api/opds/media/" + db.UUIDString(hidden) + "/download"); w.Code != http.StatusNotFound {
		t.Errorf("downloading a book from a library the reader cannot see = %d, want 404", w.Code)
	}

	if got := s.feed("/api/opds/search?q=stoker", "acquisition").titles(); !slices.Equal(got, []string{"Dracula"}) {
		t.Errorf("search by author = %v", got)
	}
	if got := s.feed("/api/opds/search?q=kept", "acquisition").titles(); len(got) != 0 {
		t.Errorf("search found %v in a library the reader cannot see", got)
	}

	authors := s.feed("/api/opds/authors", "navigation")
	if got := authors.titles(); !slices.Equal(got, []string{"Bram Stoker"}) {
		t.Errorf("authors = %v, want only the author of an ebook the reader can open", got)
	}
	var someone pgtype.UUID
	if err := s.h.pool.QueryRow(t.Context(), `SELECT id FROM people WHERE name = 'Someone Else'`).Scan(&someone); err != nil {
		t.Fatal(err)
	}
	if w := s.get("/api/opds/authors/" + db.UUIDString(someone)); w.Code != http.StatusNotFound {
		t.Errorf("an author only on a hidden shelf = %d, want 404", w.Code)
	}

	r := httptest.NewRequest(http.MethodGet, "/opds/books", nil)
	w := httptest.NewRecorder()
	s.h.handler.ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized || !strings.HasPrefix(w.Header().Get("WWW-Authenticate"), "Basic ") {
		t.Errorf("no sign-in = %d, challenge %q; want 401 asking for Basic", w.Code, w.Header().Get("WWW-Authenticate"))
	}
}

func TestOPDSSeriesAreInOrderAndFeedsPagePostgres(t *testing.T) {
	s, mine, _, _ := newOPDSShelf(t)
	one := dbtest.On(t, s.h.pool).One
	series := one(`INSERT INTO series (name, sort_name) VALUES ('Sherlock Holmes', 'sherlock holmes') RETURNING id`)
	for _, b := range []struct {
		title string
		pos   int
	}{{"The Sign of the Four", 2}, {"A Study in Scarlet", 1}, {"The Hound of the Baskervilles", 3}} {
		ed, _ := s.book(mine, "ebook", b.title, "Arthur Conan Doyle", "en", "a.epub")
		s.h.exec(t, `INSERT INTO work_series (work_id, series_id, position, position_sort)
		             SELECT work_id, $2, $3::text, $3::numeric FROM edition_works WHERE edition_id = $1`, ed, series, strconv.Itoa(b.pos))
	}

	if got := s.feed("/api/opds/series", "navigation").titles(); !slices.Equal(got, []string{"Sherlock Holmes"}) {
		t.Errorf("series = %v", got)
	}
	got := s.feed("/api/opds/series/"+db.UUIDString(series), "acquisition").titles()
	want := []string{"1. A Study in Scarlet", "2. The Sign of the Four", "3. The Hound of the Baskervilles"}
	if !slices.Equal(got, want) {
		t.Errorf("the series' books = %v, want %v", got, want)
	}

	// Enough books for a second page of All books.
	for i := range opdsPageSize {
		s.book(mine, "ebook", fmt.Sprintf("Filler %02d", i), "", "en", "a.epub")
	}
	first := s.feed("/api/opds/books", "acquisition")
	next, ok := first.link("next")
	if len(first.Entries) != opdsPageSize || !ok {
		t.Fatalf("first page = %d entries, next %v; want %d and a next link", len(first.Entries), ok, opdsPageSize)
	}
	if _, ok := first.link("previous"); ok {
		t.Error("the first page has a previous link")
	}
	second := s.feed(next.Href, "acquisition")
	if len(second.Entries) != 3 {
		t.Errorf("second page = %d entries, want the 3 left", len(second.Entries))
	}
	if _, ok := second.link("next"); ok {
		t.Error("the last page has a next link")
	}
	if _, ok := second.link("previous"); !ok {
		t.Error("the second page has no previous link")
	}
}
