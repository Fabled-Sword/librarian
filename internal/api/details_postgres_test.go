package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/db/dbtest"
	"github.com/Fabled-Sword/librarian/internal/enrich"
	"github.com/Fabled-Sword/librarian/internal/pointer"
)

// Correcting a book by hand, against a real database. What matters is not that
// the values change but that they STAY changed: every set field must carry the
// lock the scan's own guards read, or the next scan undoes the correction.

type detailsBook struct {
	lib, edition, work pgtype.UUID
}

func (h *harness) detailsBook(t *testing.T) detailsBook {
	t.Helper()
	one := dbtest.On(t, h.pool).One
	var b detailsBook
	b.lib = one(`INSERT INTO libraries (name, format) VALUES ('Audiobooks', 'audiobook') RETURNING id`)
	b.edition = one(`INSERT INTO editions (library_id, format) VALUES ($1, 'audiobook') RETURNING id`, b.lib)
	b.work = one(`INSERT INTO works (title, sort_title) VALUES ('Tanar of Pellucidar', 'tanar of pellucidar') RETURNING id`)
	h.exec(t, `INSERT INTO edition_works (edition_id, work_id, ordinal) VALUES ($1, $2, 0)`, b.edition, b.work)
	return b
}

func (h *harness) send(t *testing.T, method, path, token string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	return rec
}

type detailsRead struct {
	Title       string   `json:"title"`
	Authors     []string `json:"authors"`
	Narrators   []string `json:"narrators"`
	AuthorLinks []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"author_links"`
	Series []struct {
		Name     string `json:"name"`
		Position string `json:"position"`
	} `json:"series"`
	Part      string                 `json:"part"`
	CanEdit   bool                   `json:"can_edit"`
	Sources   map[string]fieldSource `json:"sources"`
	MatchedTo string                 `json:"matched_to"`
}

func (h *harness) readDetails(t *testing.T, token string, b detailsBook) detailsRead {
	t.Helper()
	rec := h.send(t, http.MethodGet, "/books/"+db.UUIDString(b.edition), token, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("read book: %d %s", rec.Code, rec.Body.String())
	}
	var out detailsRead
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestACorrectionIsSavedLockedAndSurvivesTheScansGuardsPostgres(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	b := h.detailsBook(t)
	uid, token := h.user(t, "manager", "full")
	h.grant(t, uid, b.lib, true)
	path := "/books/" + db.UUIDString(b.edition) + "/details"

	before := h.readDetails(t, token, b)
	if !before.CanEdit {
		t.Fatal("a manager of the library cannot edit its book")
	}
	if src := before.Sources["series"]; src.Source != "derived" || src.Locked {
		t.Errorf("an unrecorded field reads as %+v, want derived and unlocked", src)
	}

	rec := h.send(t, http.MethodPut, path, token, map[string]any{
		"title":     "Pellucidar",
		"authors":   []string{"Edgar Rice Burroughs"},
		"narrators": []string{"Ramiro de Ávila"},
		"series":    []map[string]string{{"name": "At the Earth's Core", "position": "6"}},
	})
	if rec.Code != http.StatusNoContent {
		t.Fatalf("save: %d %s", rec.Code, rec.Body.String())
	}

	after := h.readDetails(t, token, b)
	if after.Title != "Pellucidar" || len(after.Authors) != 1 || len(after.Narrators) != 1 ||
		len(after.Series) != 1 || after.Series[0].Position != "6" {
		t.Errorf("read back %+v", after)
	}
	for _, f := range []string{"title", "authors", "narrators", "series"} {
		if src := after.Sources[f]; src.Source != "human" || !src.Locked {
			t.Errorf("%s reads as %+v, want human and locked", f, src)
		}
	}
	if src := after.Sources["subtitle"]; src.Locked {
		t.Error("a field nobody touched was locked")
	}

	// THE SCAN'S OWN GUARDS, fed the folder's old answer. If a correction
	// stopped carrying its lock, these are the statements that would undo it.
	n, err := h.q.RefreshWorkTitleIfUnlocked(ctx, dbq.RefreshWorkTitleIfUnlockedParams{
		WorkID: b.work, Title: "Tanar of Pellucidar", SortTitle: "tanar of pellucidar"})
	if err != nil || n != 0 {
		t.Errorf("the scan rewrote a corrected title: %d rows, %v", n, err)
	}
	if n, err := h.q.ClearDerivedWorkAuthorsIfUnlocked(ctx, b.work); err != nil || n != 0 {
		t.Errorf("the scan cleared corrected authors: %d rows, %v", n, err)
	}
	if n, err := h.q.ClearDerivedEditionNarratorsIfUnlocked(ctx, b.edition); err != nil || n != 0 {
		t.Errorf("the scan cleared corrected narrators: %d rows, %v", n, err)
	}

	// Taking the book out of every series is an answer too, and the provider
	// lookup must not refill it.
	if rec := h.send(t, http.MethodPut, path, token, map[string]any{"series": []any{}}); rec.Code != http.StatusNoContent {
		t.Fatalf("clear series: %d %s", rec.Code, rec.Body.String())
	}
	wanting, err := h.q.ListWorksWantingSeries(ctx, b.work)
	if err != nil || len(wanting) != 0 {
		t.Errorf("a book a person took out of every series is on the lookup's worklist: %d, %v", len(wanting), err)
	}

	// Confirm locks a value where it stands; unlock hands it back.
	if rec := h.send(t, http.MethodPut, path, token, map[string]any{"confirm": []string{"subtitle"}}); rec.Code != http.StatusNoContent {
		t.Fatalf("confirm: %d %s", rec.Code, rec.Body.String())
	}
	if src := h.readDetails(t, token, b).Sources["subtitle"]; src.Source != "derived" || !src.Locked {
		t.Errorf("a confirmed field reads as %+v, want derived and locked", src)
	}
	if rec := h.send(t, http.MethodPut, path, token, map[string]any{"unlock": []string{"title"}}); rec.Code != http.StatusNoContent {
		t.Fatalf("unlock: %d %s", rec.Code, rec.Body.String())
	}
	if src := h.readDetails(t, token, b).Sources["title"]; src.Locked {
		t.Error("an unlocked title still reads locked")
	}
}

// A person saying which part of a book sold in parts a copy is. The answer
// must outlast the scan, which otherwise reads the part off the folder name
// again: a copy filed under the whole book's name would lose it and pass for
// the book.
func TestAPartSetByHandOutlastsTheFolderNamePostgres(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	b := h.detailsBook(t)
	uid, token := h.user(t, "manager", "full")
	h.grant(t, uid, b.lib, true)
	path := "/books/" + db.UUIDString(b.edition) + "/details"

	if rec := h.send(t, http.MethodPut, path, token, map[string]any{
		"part": map[string]int{"index": 2, "count": 3},
	}); rec.Code != http.StatusNoContent {
		t.Fatalf("save: %d %s", rec.Code, rec.Body.String())
	}
	got := h.readDetails(t, token, b)
	if got.Part != "2 of 3" {
		t.Errorf("part reads %q, want 2 of 3", got.Part)
	}
	if src := got.Sources["naming"]; src.Source != "human" || !src.Locked {
		t.Errorf("the part reads as %+v, want human and locked", src)
	}

	// The scan's own refresh, fed a folder name that names no part.
	if n, err := h.q.RefreshEditionNamingIfUnlocked(ctx, dbq.RefreshEditionNamingIfUnlockedParams{
		EditionID: b.edition,
	}); err != nil || n != 0 {
		t.Errorf("the scan erased a part set by hand: %d rows, %v", n, err)
	}

	for _, bad := range []map[string]int{
		{"index": 4, "count": 3}, {"index": 1, "count": 1}, {"index": 0, "count": 3},
	} {
		if rec := h.send(t, http.MethodPut, path, token, map[string]any{"part": bad}); rec.Code != http.StatusBadRequest {
			t.Errorf("part %v: %d, want 400", bad, rec.Code)
		}
	}
	if got := h.readDetails(t, token, b); got.Part != "2 of 3" {
		t.Errorf("a refused part changed the book: %q", got.Part)
	}

	// Blank both: a whole book.
	if rec := h.send(t, http.MethodPut, path, token, map[string]any{
		"part": map[string]int{"index": 0, "count": 0},
	}); rec.Code != http.StatusNoContent {
		t.Fatalf("whole: %d %s", rec.Code, rec.Body.String())
	}
	if got := h.readDetails(t, token, b); got.Part != "" {
		t.Errorf("a whole book reads as part %q", got.Part)
	}
}

// Saying which part a copy is answers the card asking whether a short copy is
// one part, and closes it under the person's name. Correcting anything else
// leaves the question open.
func TestSettingAPartAnswersTheShortCopyCardPostgres(t *testing.T) {
	h := newHarness(t)
	b := h.detailsBook(t)
	uid, token := h.user(t, "manager", "full")
	h.grant(t, uid, b.lib, true)
	path := "/books/" + db.UUIDString(b.edition) + "/details"
	card := h.one(t, `INSERT INTO metadata_alerts (library_id, entity_kind, entity_id, field_name, kind, severity, detail)
	                  VALUES ($1, 'edition', $2, $3, $4, 'warning', '{}') RETURNING id`,
		b.lib, b.edition, enrich.ShortCopyField, enrich.ShortCopyKind)
	resolution := func() string {
		var got *string
		if err := h.pool.QueryRow(context.Background(),
			`SELECT resolution FROM metadata_alerts WHERE id = $1`, card).Scan(&got); err != nil {
			t.Fatal(err)
		}
		return pointer.Val(got)
	}

	// The falsifier first: a title is not an answer to the card.
	if rec := h.send(t, http.MethodPut, path, token, map[string]any{"title": "Tanar"}); rec.Code != http.StatusNoContent {
		t.Fatalf("save title: %d %s", rec.Code, rec.Body.String())
	}
	if got := resolution(); got != "" {
		t.Fatalf("a title correction closed the card as %q", got)
	}

	if rec := h.send(t, http.MethodPut, path, token, map[string]any{
		"part": map[string]int{"index": 2, "count": 3},
	}); rec.Code != http.StatusNoContent {
		t.Fatalf("save part: %d %s", rec.Code, rec.Body.String())
	}
	if got := resolution(); got != "edited" {
		t.Errorf("the card closed as %q, want edited", got)
	}
	if n := h.count(t, `SELECT count(*) FROM metadata_alerts WHERE id = $1 AND resolved_by_user_id = $2`, card, uid); n != 1 {
		t.Error("the card does not say who answered it")
	}
}

func TestOnlyAManagerCorrectsAndABadCorrectionChangesNothingPostgres(t *testing.T) {
	h := newHarness(t)
	b := h.detailsBook(t)
	path := "/books/" + db.UUIDString(b.edition) + "/details"

	readerID, reader := h.user(t, "reader", "full")
	h.grant(t, readerID, b.lib, false)
	if h.readDetails(t, reader, b).CanEdit {
		t.Error("a reader is offered the edit dialog")
	}
	if rec := h.send(t, http.MethodPut, path, reader, map[string]any{"title": "Mine now"}); rec.Code != http.StatusNotFound {
		t.Errorf("a reader's correction: %d, want 404", rec.Code)
	}

	managerID, manager := h.user(t, "manager", "full")
	h.grant(t, managerID, b.lib, true)
	for _, body := range []map[string]any{
		{"title": "   "},
		{"authors": []string{" "}},
		{"confirm": []string{"description"}},
	} {
		if rec := h.send(t, http.MethodPut, path, manager, body); rec.Code != http.StatusBadRequest {
			t.Errorf("%v: %d, want 400", body, rec.Code)
		}
	}
	// Nothing half-saved: the refused requests left the title and its lock alone.
	got := h.readDetails(t, manager, b)
	if got.Title != "Tanar of Pellucidar" || got.Sources["title"].Locked {
		t.Errorf("a refused correction changed the book: %+v", got)
	}
}

// The edit dialog's series autofill offers what is already on the shelf — and
// only series holding a book the caller can see, because a series name is a
// title.
func TestSeriesAutofillOffersExistingSeriesTheCallerCanSeePostgres(t *testing.T) {
	h := newHarness(t)
	b := h.detailsBook(t)
	one := dbtest.On(t, h.pool).One
	pellucidar := one(`INSERT INTO series (name, sort_name) VALUES ('Pellucidar', 'pellucidar-autofill') RETURNING id`)
	h.exec(t, `INSERT INTO work_series (work_id, series_id, position) VALUES ($1, $2, '6')`, b.work, pellucidar)
	// A series in a library the reader cannot see.
	hidden := h.detailsBook(t)
	secret := one(`INSERT INTO series (name, sort_name) VALUES ('Pellucidar Secret Files', 'pellucidar secret-autofill') RETURNING id`)
	h.exec(t, `INSERT INTO work_series (work_id, series_id, position) VALUES ($1, $2, '1')`, hidden.work, secret)

	uid, token := h.user(t, "reader", "read")
	h.grant(t, uid, b.lib, false)

	rec := h.send(t, http.MethodGet, "/series?q=pell", token, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("search: %d %s", rec.Code, rec.Body.String())
	}
	var page struct {
		Items []seriesMatch `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].Name != "Pellucidar" || page.Items[0].Books != 1 {
		t.Errorf("suggestions = %+v, want only Pellucidar with 1 book", page.Items)
	}

	if rec := h.send(t, http.MethodGet, "/series?q=", token, nil); rec.Code != http.StatusOK ||
		!bytes.Contains(rec.Body.Bytes(), []byte(`"items":[]`)) {
		t.Errorf("an empty query: %d %s, want an empty list", rec.Code, rec.Body.String())
	}
}

// The byline opens the author's page. The detail read names each author with
// the id their page opens by, in the order the work credits them.
func TestTheBookNamesItsAuthorsWithTheirIDsPostgres(t *testing.T) {
	h := newHarness(t)
	b := h.detailsBook(t)
	uid, token := h.user(t, "reader", "read")
	h.grant(t, uid, b.lib, false)
	var burroughs, ward pgtype.UUID
	for name, id := range map[string]*pgtype.UUID{"Edgar Rice Burroughs": &burroughs, "Agnes Ward": &ward} {
		if err := h.pool.QueryRow(context.Background(),
			`INSERT INTO people (name, sort_name) VALUES ($1, lower($1)) RETURNING id`, name).Scan(id); err != nil {
			t.Fatal(err)
		}
	}
	h.exec(t, `INSERT INTO work_contributors (work_id, person_id, role, ordinal) VALUES ($1, $2, 'author', 0), ($1, $3, 'author', 1)`,
		b.work, burroughs, ward)

	got := h.readDetails(t, token, b)
	if len(got.AuthorLinks) != 2 ||
		got.AuthorLinks[0].ID != db.UUIDString(burroughs) || got.AuthorLinks[0].Name != "Edgar Rice Burroughs" ||
		got.AuthorLinks[1].ID != db.UUIDString(ward) || got.AuthorLinks[1].Name != "Agnes Ward" {
		t.Errorf("author links = %+v, want Burroughs then Ward with their ids", got.AuthorLinks)
	}
}
