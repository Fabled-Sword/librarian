package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbtest"
)

// The shelf's count, against a real database. It is correct only relative to
// the cards the list can show, so the fixture holds the case where the two
// could disagree: an edition with no work, which is never listed and so must
// not be counted.

type shelfFile struct{ path, role string }

func (h *harness) shelfBook(t *testing.T, lib, root pgtype.UUID, format, title string, withWork bool, files ...shelfFile) {
	t.Helper()
	one := dbtest.On(t, h.pool).One
	edition := one(`INSERT INTO editions (library_id, format) VALUES ($1, $2) RETURNING id`, lib, format)
	if withWork {
		work := one(`INSERT INTO works (title, sort_title) VALUES ($1, lower($1)) RETURNING id`, title)
		h.exec(t, `INSERT INTO edition_works (edition_id, work_id, ordinal) VALUES ($1, $2, 0)`, edition, work)
	}
	grouping := one(`INSERT INTO book_groupings (edition_id, status, decided_by) VALUES ($1, 'confirmed', 'auto') RETURNING id`, edition)
	for i, f := range files {
		file := one(`INSERT INTO media_files (content_hash, current_path, root_folder_id, size_bytes)
		             VALUES ($1, $2, $3, 1) RETURNING id`, title+f.path, f.path, root)
		h.exec(t, `INSERT INTO grouping_members (grouping_id, media_file_id, ordinal, role) VALUES ($1, $2, $3, $4)`,
			grouping, file, i, f.role)
	}
}

type shelfPage struct {
	Items []struct {
		Title string `json:"title"`
	} `json:"items"`
	Total *int64 `json:"total"`
}

func (h *harness) shelf(t *testing.T, token, query string) (*httptest.ResponseRecorder, shelfPage) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/books?"+query, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	var page shelfPage
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
			t.Fatalf("decode: %v", err)
		}
	}
	return rec, page
}

func titles(p shelfPage) []string {
	out := make([]string, 0, len(p.Items))
	for _, b := range p.Items {
		out = append(out, b.Title)
	}
	slices.Sort(out)
	return out
}

func TestTheShelfCountsWhatItShowsPostgres(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	var lib, root pgtype.UUID
	if err := h.pool.QueryRow(ctx, `INSERT INTO libraries (name, format) VALUES ('Books', 'ebook') RETURNING id`).Scan(&lib); err != nil {
		t.Fatalf("library: %v", err)
	}
	if err := h.pool.QueryRow(ctx,
		`INSERT INTO root_folders (library_id, path) VALUES ($1, '/media/books') RETURNING id`, lib,
	).Scan(&root); err != nil {
		t.Fatalf("root: %v", err)
	}
	uid, token := h.user(t, "reader", "read")
	h.grant(t, uid, lib, false)

	const dir = "/media/books/Author/"
	h.shelfBook(t, lib, root, "ebook", "Alpha", true, shelfFile{dir + "Alpha/Alpha.epub", "content"})
	h.shelfBook(t, lib, root, "ebook", "Bravo", true, shelfFile{dir + "Bravo/Bravo.mobi", "content"})
	h.shelfBook(t, lib, root, "audiobook", "Echo", true, shelfFile{dir + "Echo/01.mp3", "content"})
	// No work: the list cannot show it, so the count must not include it.
	h.shelfBook(t, lib, root, "ebook", "Foxtrot", false, shelfFile{dir + "Foxtrot/Foxtrot.mobi", "content"})

	libQuery := "library_id=" + db.UUIDString(lib)

	rec, all := h.shelf(t, token, libQuery)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
	}
	if got, want := titles(all), []string{"Alpha", "Bravo", "Echo"}; !slices.Equal(got, want) {
		t.Fatalf("shelf = %v, want %v", got, want)
	}
	if all.Total == nil || *all.Total != int64(len(all.Items)) {
		t.Errorf("total = %v beside %d cards; the number and the shelf disagree", all.Total, len(all.Items))
	}
}
