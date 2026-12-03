package api

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/db/dbtest"
)

// One book in two formats. A series strip listing the ebook and the audiobook
// side by side reads as a duplicate, and an audiobook with no art beside the
// ebook's jacket reads as a missing book.
//
// The fixture is the shape that goes wrong: an ebook with a cover and an
// audiobook without one, both editions of one work in one series, in two
// libraries — plus an omnibus audiobook holding that work and another, which
// must neither lend nor borrow a picture.
func TestOneBookInTwoFormatsWearsOneCoverAndKeepsToItsFormatPostgres(t *testing.T) {
	h := newHarness(t)
	one := dbtest.On(t, h.pool).One
	books := one(`INSERT INTO libraries (name, format) VALUES ('Books', 'ebook') RETURNING id`)
	audio := one(`INSERT INTO libraries (name, format) VALUES ('Audiobooks', 'audiobook') RETURNING id`)
	series := one(`INSERT INTO series (name, sort_name) VALUES ('Sherlock Holmes', 'sherlock holmes') RETURNING id`)
	ghost := one(`INSERT INTO works (title, sort_title) VALUES ('The Valley of Fear', 'the valley of fear') RETURNING id`)
	cold := one(`INSERT INTO works (title, sort_title) VALUES ('Cold Days', 'cold days') RETURNING id`)
	h.exec(t, `INSERT INTO work_series (work_id, series_id, position, position_sort) VALUES ($1, $2, '13', 13)`, ghost, series)
	h.exec(t, `INSERT INTO work_series (work_id, series_id, position, position_sort) VALUES ($1, $2, '14', 14)`, cold, series)

	jacket := one(`INSERT INTO assets (content_hash, media_type, byte_size)
	               VALUES (repeat('b', 64), 'image/jpeg', 10) RETURNING id`)
	ebook := one(`INSERT INTO editions (library_id, format, cover_asset_id) VALUES ($1, 'ebook', $2) RETURNING id`, books, jacket)
	listen := one(`INSERT INTO editions (library_id, format) VALUES ($1, 'audiobook') RETURNING id`, audio)
	omnibus := one(`INSERT INTO editions (library_id, format, title) VALUES ($1, 'audiobook', 'Sherlock Holmes Omnibus') RETURNING id`, audio)
	h.exec(t, `INSERT INTO edition_works (edition_id, work_id, ordinal) VALUES ($1, $2, 0)`, ebook, ghost)
	h.exec(t, `INSERT INTO edition_works (edition_id, work_id, ordinal) VALUES ($1, $2, 0)`, listen, ghost)
	h.exec(t, `INSERT INTO edition_works (edition_id, work_id, ordinal) VALUES ($1, $2, 0), ($1, $3, 1)`, omnibus, cold, ghost)

	both, bothToken := h.user(t, "both-formats", "read")
	h.grant(t, both, books, false)
	h.grant(t, both, audio, false)
	listener, listenerToken := h.user(t, "audio-only", "read")
	h.grant(t, listener, audio, false)

	type card struct {
		ID       string `json:"id"`
		Title    string `json:"title"`
		Format   string `json:"format"`
		CoverURL string `json:"cover_url"`
	}
	strip := func(token, query string) []card {
		t.Helper()
		rec := h.send(t, http.MethodGet, "/series/"+db.UUIDString(series)+"/books"+query, token, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("series books%s: %d %s", query, rec.Code, rec.Body.String())
		}
		var page struct {
			Items []card `json:"items"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
			t.Fatalf("decode: %v", err)
		}
		return page.Items
	}
	formats := func(cards []card) []string {
		out := make([]string, 0, len(cards))
		for _, c := range cards {
			out = append(out, c.Format)
		}
		slices.Sort(out)
		return slices.Compact(out)
	}
	wantJacket := "/api/assets/" + db.UUIDString(jacket)

	// THE STRIP KEEPS TO ITS FORMAT. Without the filter The Valley of Fear is on it
	// twice; with it, once, in the format asked for.
	if got := formats(strip(bothToken, "?format=audiobook")); !slices.Equal(got, []string{"audiobook"}) {
		t.Errorf("the audiobook strip holds %v, want audiobooks only", got)
	}
	if got := strip(bothToken, "?format=ebook"); len(got) != 1 || got[0].Format != "ebook" {
		t.Errorf("the ebook strip = %+v, want the one ebook", got)
	}
	if got := formats(strip(bothToken, "")); !slices.Equal(got, []string{"audiobook", "ebook"}) {
		t.Errorf("with no format the strip holds %v, want both", got)
	}

	// THE AUDIOBOOK WEARS ITS EBOOK'S JACKET, on the strip and on its page.
	for _, c := range strip(bothToken, "?format=audiobook") {
		switch c.ID {
		case db.UUIDString(listen):
			if c.CoverURL != wantJacket {
				t.Errorf("the audiobook of The Valley of Fear has cover %q, want the ebook's %q", c.CoverURL, wantJacket)
			}
		case db.UUIDString(omnibus):
			// An omnibus is not any one of its novels: it borrows nothing.
			if c.CoverURL != "" {
				t.Errorf("the omnibus borrowed a cover: %q", c.CoverURL)
			}
		}
	}
	bookCover := func(token string, edition pgtype.UUID) string {
		t.Helper()
		rec := h.send(t, http.MethodGet, "/books/"+db.UUIDString(edition), token, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("book: %d %s", rec.Code, rec.Body.String())
		}
		var b card
		if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
			t.Fatalf("decode: %v", err)
		}
		return b.CoverURL
	}
	if got := bookCover(bothToken, listen); got != wantJacket {
		t.Errorf("the audiobook's own page has cover %q, want the ebook's %q", got, wantJacket)
	}

	// ONLY FROM A LIBRARY THE READER CAN SEE. The listener has no grant on
	// Books, so the jacket is somebody else's and the audiobook has none.
	if got := bookCover(listenerToken, listen); got != "" {
		t.Errorf("a reader without the ebook library was lent its cover: %q", got)
	}
}

// A work's cover by its Hardcover id, for a book whose facts name no cover:
// kept once fetched, and a book Hardcover had no picture of is not asked
// about again within the hour.
func TestAWorksHardcoverCoverIsServedByItsIDPostgres(t *testing.T) {
	h := newHarness(t)
	_, token := h.user(t, "hc-cover-reader", "read")
	var asset string
	if err := h.pool.QueryRow(t.Context(), `INSERT INTO assets (content_hash, media_type, byte_size)
	           VALUES (repeat('c', 64), 'image/jpeg', 10) RETURNING id::text`).Scan(&asset); err != nil {
		t.Fatal(err)
	}
	h.exec(t, `INSERT INTO provider_covers (provider_code, external_id, cover_url, asset_id)
	           VALUES ('hardcover', '88700001', 'https://assets.hardcover.app/a.jpeg', $1)`, asset)
	h.exec(t, `INSERT INTO provider_covers (provider_code, external_id) VALUES ('hardcover', '88700002')`)
	work := h.one(t, `INSERT INTO works (title, sort_title) VALUES ('The Diary of a Nobody', 'diary of a nobody') RETURNING id`)
	h.exec(t, `INSERT INTO work_identifiers (work_id, scheme, value) VALUES ($1, 'hardcover', '88700001')`, work)
	bare := h.one(t, `INSERT INTO works (title, sort_title) VALUES ('Unpictured', 'unpictured') RETURNING id`)
	h.exec(t, `INSERT INTO work_identifiers (work_id, scheme, value) VALUES ($1, 'hardcover', '88700002')`, bare)

	stored, _ := db.ParseUUID(asset)
	path := "/works/" + db.UUIDString(work) + "/cover"
	rec := h.send(t, http.MethodGet, path, token, nil)
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != assetURL(stored) {
		t.Errorf("%s = %d to %q, want the stored asset", path, rec.Code, rec.Header().Get("Location"))
	}
	// No picture, asked recently.
	path = "/works/" + db.UUIDString(bare) + "/cover"
	if rec := h.send(t, http.MethodGet, path, token, nil); rec.Code != http.StatusNotFound {
		t.Errorf("%s = %d, want 404", path, rec.Code)
	}
}

// Two novels held only in one omnibus. Both wore the collection's jacket,
// which is no one novel's. Now a novel the catalogue has a cover for shows
// that, one with none known keeps the jacket rather than nothing, and a copy
// of just the one novel beats both — in whichever format it is.
func TestANovelHeldInAnOmnibusWearsItsOwnCoverPostgres(t *testing.T) {
	h := newHarness(t)
	one := dbtest.On(t, h.pool).One
	// provider_covers survives a test's truncate.
	h.exec(t, `DELETE FROM provider_covers WHERE provider_code = 'hardcover' AND external_id = '88700010'`)
	books := one(`INSERT INTO libraries (name, format) VALUES ('Books', 'ebook') RETURNING id`)
	audio := one(`INSERT INTO libraries (name, format) VALUES ('Audiobooks', 'audiobook') RETURNING id`)
	fairyGarden := one(`INSERT INTO works (title, sort_title) VALUES ('Sylvie and Bruno''s Fairy Garden', 'sylvie and bruno') RETURNING id`)
	manEaters := one(`INSERT INTO works (title, sort_title) VALUES ('The Man-Eaters of Tsavo', 'man-eaters of tsavo') RETURNING id`)

	jacket := one(`INSERT INTO assets (content_hash, media_type, byte_size)
	               VALUES (repeat('d', 64), 'image/jpeg', 10) RETURNING id`)
	novel := one(`INSERT INTO assets (content_hash, media_type, byte_size)
	              VALUES (repeat('e', 64), 'image/jpeg', 10) RETURNING id`)
	square := one(`INSERT INTO assets (content_hash, media_type, byte_size)
	               VALUES (repeat('f', 64), 'image/jpeg', 10) RETURNING id`)
	omnibus := one(`INSERT INTO editions (library_id, format, title, cover_asset_id)
	                VALUES ($1, 'ebook', 'Sylvie and Bruno Omnibus', $2) RETURNING id`, books, jacket)
	h.exec(t, `INSERT INTO edition_works (edition_id, work_id, ordinal) VALUES ($1, $2, 0), ($1, $3, 1)`, omnibus, fairyGarden, manEaters)
	h.exec(t, `INSERT INTO provider_covers (provider_code, external_id, cover_url, asset_id)
	           VALUES ('hardcover', '88700010', 'https://assets.hardcover.app/fairy.jpeg', $1)`, novel)
	h.exec(t, `INSERT INTO work_identifiers (work_id, scheme, value) VALUES ($1, 'hardcover', '88700010')`, fairyGarden)

	reader, token := h.user(t, "omnibus-reader", "read")
	h.grant(t, reader, books, false)
	h.grant(t, reader, audio, false)

	coverOf := func(work pgtype.UUID) string {
		t.Helper()
		rec := h.send(t, http.MethodGet, "/works/"+db.UUIDString(work)+"/cover?medium=ebook", token, nil)
		if rec.Code != http.StatusFound {
			t.Fatalf("cover of %s: %d %s", db.UUIDString(work), rec.Code, rec.Body.String())
		}
		return rec.Header().Get("Location")
	}
	if got := coverOf(fairyGarden); got != assetURL(novel) {
		t.Errorf("Fairy Garden wears %q, want its own catalogue cover %q", got, assetURL(novel))
	}
	if got := coverOf(manEaters); got != assetURL(jacket) {
		t.Errorf("Man-Eaters, with no cover of its own known, wears %q, want the omnibus's %q", got, assetURL(jacket))
	}

	// A copy of just the one novel beats the catalogue and the omnibus, even
	// in the other format: it is this book's picture, from the owned files.
	alone := one(`INSERT INTO editions (library_id, format, cover_asset_id) VALUES ($1, 'audiobook', $2) RETURNING id`, audio, square)
	h.exec(t, `INSERT INTO edition_works (edition_id, work_id, ordinal) VALUES ($1, $2, 0)`, alone, fairyGarden)
	if got := coverOf(fairyGarden); got != assetURL(square) {
		t.Errorf("with a copy of its own, Fairy Garden wears %q, want that copy's %q", got, assetURL(square))
	}
}

// A book whose only picture is wrong is offered the catalogue's cover beside
// it, so there is a choice to make — and making it locks it like any other.
// Offered once however often the page is opened, and to nobody who cannot see
// the book.
func TestTheCatalogueCoverIsOfferedBesideTheFilesPostgres(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	one := dbtest.On(t, h.pool).One
	lib := one(`INSERT INTO libraries (name, format) VALUES ('Audiobooks', 'audiobook') RETURNING id`)
	work := one(`INSERT INTO works (title, sort_title) VALUES ('The Sign of the Four', 'the sign of the four') RETURNING id`)
	russian := one(`INSERT INTO assets (content_hash, media_type, byte_size)
	                VALUES (md5(random()::text) || md5(random()::text), 'image/webp', 10) RETURNING id`)
	english := one(`INSERT INTO assets (content_hash, media_type, byte_size)
	                VALUES (md5(random()::text) || md5(random()::text), 'image/jpeg', 10) RETURNING id`)
	edition := one(`INSERT INTO editions (library_id, format, cover_asset_id) VALUES ($1, 'audiobook', $2) RETURNING id`, lib, russian)
	h.exec(t, `INSERT INTO edition_works (edition_id, work_id, ordinal) VALUES ($1, $2, 0)`, edition, work)
	h.exec(t, `INSERT INTO field_candidates (entity_kind, entity_id, field_name, source_kind, source_ref, value)
	           VALUES ('edition', $1, 'cover', 'filetag', 'cover.webp', $2::text)`, edition, russian)
	// Already fetched, so the test asks no provider anything.
	h.exec(t, `INSERT INTO catalogue_facts (work_id, provider_code, readers, compilation, author_credit, cover_url, cover_asset_id)
	           VALUES ($1, 'hardcover', 900, false, true, 'https://example.invalid/the-sign-of-the-four.jpg', $2)`, work, english)

	managerID, manager := h.user(t, "cover-manager", "full")
	h.grant(t, managerID, lib, true)
	readerID, reader := h.user(t, "cover-reader", "full")
	h.grant(t, readerID, lib, false)
	_, stranger := h.user(t, "cover-stranger", "full")

	path := "/books/" + db.UUIDString(edition) + "/covers"
	covers := func(token string) []coverOption {
		t.Helper()
		rec := h.send(t, http.MethodGet, path, token, nil)
		var out struct{ Items []coverOption }
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
			t.Fatalf("covers: %d %s", rec.Code, rec.Body.String())
		}
		return out.Items
	}

	got := covers(reader)
	if len(got) != 2 || got[0].Source != "cover.webp" || !got[0].Current ||
		got[1].Source != catalogueCoverSource || got[1].ID != db.UUIDString(english) || got[1].Current {
		t.Fatalf("offered %+v, want cover.webp (current) then the catalogue's", got)
	}
	if again := covers(manager); len(again) != 2 {
		t.Errorf("a second visit offers %d covers, want the same 2", len(again))
	}

	choose := func(token string) int {
		t.Helper()
		return h.send(t, http.MethodPut, "/books/"+db.UUIDString(edition)+"/cover", token,
			map[string]any{"asset_id": db.UUIDString(english)}).Code
	}
	if code := choose(reader); code != http.StatusNotFound {
		t.Errorf("a reader who cannot manage the library chose a cover: %d", code)
	}
	if code := choose(manager); code != http.StatusNoContent {
		t.Fatalf("the manager's choice = %d, want 204", code)
	}
	got = covers(manager)
	if len(got) != 2 || !got[0].Current || got[0].ID != db.UUIDString(english) {
		t.Errorf("after choosing, offered %+v, want the catalogue's first and current", got)
	}
	var locked bool
	if err := h.pool.QueryRow(ctx, `SELECT locked FROM field_provenance
	        WHERE entity_kind = 'edition' AND entity_id = $1 AND field_name = 'cover'`, edition).Scan(&locked); err != nil || !locked {
		t.Errorf("the chosen cover is not locked against the next scan (%v, %v)", locked, err)
	}

	if n := len(covers(stranger)); n != 0 {
		t.Errorf("a reader without the library was offered %d covers", n)
	}
}

// A catalogue cover is a picture the reader may load, not only a redirect
// that ends in "No such image.": an author's page full of covers must not
// redirect to pictures the asset route then refuses. One
// by the book's facts, one by its Hardcover id; a picture nothing points at
// stays unreadable.
func TestACatalogueCoverIsAPictureTheReaderMayLoadPostgres(t *testing.T) {
	h := newHarness(t)
	one := dbtest.On(t, h.pool).One
	readerID, _ := h.user(t, "catalogue-cover-reader", "read")
	picture := func() pgtype.UUID {
		return one(`INSERT INTO assets (content_hash, media_type, byte_size)
		            VALUES (md5(random()::text) || md5(random()::text), 'image/jpeg', 10) RETURNING id`)
	}
	byFacts, byID, loose := picture(), picture(), picture()
	work := one(`INSERT INTO works (title, sort_title) VALUES ('The Hunting of the Snark', 'the hunting of the snark') RETURNING id`)
	h.exec(t, `INSERT INTO catalogue_facts (work_id, provider_code, cover_url, cover_asset_id)
	           VALUES ($1, 'hardcover', 'https://example.invalid/mh.jpg', $2)`, work, byFacts)
	h.exec(t, `DELETE FROM provider_covers WHERE provider_code = 'hardcover' AND external_id = '88700003'`)
	h.exec(t, `INSERT INTO provider_covers (provider_code, external_id, cover_url, asset_id)
	           VALUES ('hardcover', '88700003', 'https://example.invalid/fish.jpg', $1)`, byID)

	for name, c := range map[string]struct {
		asset    pgtype.UUID
		readable bool
	}{
		"the cover the book's facts name":     {byFacts, true},
		"the cover fetched by Hardcover's id": {byID, true},
		"a picture nothing points at":         {loose, false},
	} {
		_, err := h.q.GetAssetForUser(context.Background(), dbq.GetAssetForUserParams{AssetID: c.asset, UserID: readerID})
		if got := err == nil; got != c.readable {
			t.Errorf("%s: readable = %v (err %v), want %v", name, got, err, c.readable)
		}
	}
}
