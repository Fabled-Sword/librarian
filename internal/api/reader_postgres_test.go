package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// The ebook reader keeps its place as a CFI: saved through the route
// the player uses, read back as it was sent, and refused when it is not one.
func TestAReadersPlaceIsKeptAsACFIPostgres(t *testing.T) {
	h := newHarness(t)
	lib, _ := h.shelfLibrary(t)
	readerID, reader := h.user(t, "cfi-reader", "full")
	h.grant(t, readerID, lib, false)

	work := h.filed(t, lib, "The Lad and the Lion")
	var edition string
	if err := h.pool.QueryRow(t.Context(),
		`SELECT edition_id::text FROM edition_works WHERE work_id = $1`, work).Scan(&edition); err != nil {
		t.Fatalf("edition: %v", err)
	}
	path := "/books/" + edition + "/position"

	const at = "epubcfi(/6/14[chap05]!/4/2/1:0)"
	if rec := h.send(t, http.MethodPut, path, reader, map[string]any{
		"kind": "cfi", "value": at, "progress_pct": 41.5,
	}); rec.Code != http.StatusOK {
		t.Fatalf("save a CFI: %d %s", rec.Code, rec.Body.String())
	}
	rec := h.send(t, http.MethodGet, path, reader, nil)
	var got position
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("read back: %d %s", rec.Code, rec.Body.String())
	}
	if got.Kind != "cfi" || got.Value != at || got.ProgressPct != 41.5 {
		t.Errorf("read back %+v, want the CFI as sent at 41.5%%", got)
	}

	for _, bad := range []map[string]any{
		{"kind": "cfi", "value": "/6/14!/4"},
		{"kind": "page", "value": "0"},
		{"kind": "chapter", "value": "3"},
	} {
		if rec := h.send(t, http.MethodPut, path, reader, bad); rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("%v = %d, want 422", bad, rec.Code)
		}
	}

	// A PDF's place: its page and how far down it.
	if rec := h.send(t, http.MethodPut, path, reader, map[string]any{
		"kind": "page", "value": "12.35", "progress_pct": 50,
	}); rec.Code != http.StatusOK {
		t.Fatalf("save a page: %d %s", rec.Code, rec.Body.String())
	}
	rec = h.send(t, http.MethodGet, path, reader, nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.Kind != "page" || got.Value != "12.35" {
		t.Errorf("page place read back %+v", got)
	}
}

func TestEbookFormatNamesWhatTheReaderOpens(t *testing.T) {
	for path, want := range map[string]string{
		"/b/The Monster Men.epub":  "epub",
		"/b/The Time Machine.AZW3": "azw3",
		"/b/Drive.mobi":            "mobi",
		"/b/Old.azw":               "mobi",
		"/b/Blood Bowl.pdf":        "pdf",
		"/a/Part 01.m4b":           "",
	} {
		if got := ebookFormat(path); got != want {
			t.Errorf("ebookFormat(%q) = %q, want %q", path, got, want)
		}
	}
}

// How a reader likes a book drawn is theirs, kept on the server:
// the defaults before they choose, what they chose after, and a choice the
// reader does not offer refused.
func TestAReadersLookIsKeptPostgres(t *testing.T) {
	h := newHarness(t)
	_, reader := h.user(t, "look-reader", "full")
	_, other := h.user(t, "look-other", "full")

	get := func(token string) readerSettings {
		t.Helper()
		rec := h.send(t, http.MethodGet, "/account/reader", token, nil)
		var out readerSettings
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
			t.Fatalf("read: %d %s", rec.Code, rec.Body.String())
		}
		return out
	}
	if got := get(reader); got != defaultReaderSettings {
		t.Errorf("before choosing = %+v, want the defaults", got)
	}

	chosen := readerSettings{
		Theme: "contrast", Font: "literata", Size: 120, LineHeight: 1.8,
		LetterSpacing: "more", WordSpacing: "wider", Align: "justify", Margins: "wide", Flow: "scrolled",
	}
	if rec := h.send(t, http.MethodPut, "/account/reader", reader, chosen); rec.Code != http.StatusOK {
		t.Fatalf("save: %d %s", rec.Code, rec.Body.String())
	}
	if got := get(reader); got != chosen {
		t.Errorf("after choosing = %+v, want %+v", got, chosen)
	}
	if got := get(other); got != defaultReaderSettings {
		t.Errorf("one reader's look moved another's: %+v", got)
	}

	bad := chosen
	bad.Theme, bad.Size, bad.Align = "neon", 400, "center"
	rec := h.send(t, http.MethodPut, "/account/reader", reader, bad)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("a look the reader does not offer = %d %s, want 422", rec.Code, rec.Body.String())
	}
	for _, field := range []string{"theme", "size", "align"} {
		if !strings.Contains(rec.Body.String(), `"`+field+`"`) {
			t.Errorf("the refusal does not name %s: %s", field, rec.Body.String())
		}
	}

	// A stored row from before a setting existed, or holding one since
	// withdrawn, reads complete.
	h.exec(t, `UPDATE users SET reader_settings = '{"theme":"sepia","font":"serif","size":130}' WHERE username = 'look-reader'`)
	if got := get(reader); got.Theme != "auto" || got.Font != "atkinson" || got.Size != 130 ||
		got.LetterSpacing != "little" || got.Align != "left" || got.Flow != "paginated" {
		t.Errorf("an old row reads as %+v", got)
	}
}

// A reader's bookmarks: theirs alone, in book order, one per
// place — and a book they cannot see takes none and shows none.
func TestAReadersBookmarksAreTheirsInBookOrderPostgres(t *testing.T) {
	h := newHarness(t)
	lib, _ := h.shelfLibrary(t)
	readerID, reader := h.user(t, "mark-reader", "full")
	h.grant(t, readerID, lib, false)
	otherID, other := h.user(t, "mark-other", "full")
	h.grant(t, otherID, lib, false)
	_, stranger := h.user(t, "mark-stranger", "full")

	work := h.filed(t, lib, "The Monster Men")
	var edition string
	if err := h.pool.QueryRow(t.Context(),
		`SELECT edition_id::text FROM edition_works WHERE work_id = $1`, work).Scan(&edition); err != nil {
		t.Fatalf("edition: %v", err)
	}
	path := "/books/" + edition + "/bookmarks"

	add := func(token string, body map[string]any) (int, bookmarkJSON) {
		t.Helper()
		rec := h.send(t, http.MethodPost, path, token, body)
		var out bookmarkJSON
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}
	list := func(token string) []bookmarkJSON {
		t.Helper()
		rec := h.send(t, http.MethodGet, path, token, nil)
		var out struct{ Bookmarks []bookmarkJSON }
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
			t.Fatalf("list: %d %s", rec.Code, rec.Body.String())
		}
		return out.Bookmarks
	}

	late := map[string]any{"kind": "cfi", "value": "epubcfi(/6/30!/4/2/1:0)", "fraction": 0.8,
		"label": "Chapter 40", "excerpt": "  The   Change took him\n in the night. "}
	early := map[string]any{"kind": "cfi", "value": "epubcfi(/6/8!/4/2/1:0)", "fraction": 0.1, "label": "Chapter 3"}
	if code, got := add(reader, late); code != http.StatusCreated || got.Excerpt != "The Change took him in the night." {
		t.Fatalf("add = %d %+v, want it kept with the words tidied", code, got)
	}
	add(reader, early)
	got := list(reader)
	if len(got) != 2 || got[0].Label != "Chapter 3" || got[1].Label != "Chapter 40" {
		t.Fatalf("list = %+v, want Chapter 3 then Chapter 40", got)
	}

	// The same place again is the same bookmark.
	late["label"] = "Carter"
	if code, again := add(reader, late); code != http.StatusCreated || again.ID != got[1].ID || again.Label != "Carter" {
		t.Errorf("marking a marked place = %d %+v, want bookmark %s renamed", code, again, got[1].ID)
	}
	if n := len(list(reader)); n != 2 {
		t.Errorf("%d bookmarks after marking a place twice, want 2", n)
	}

	// Another reader of the same book sees none of them, and cannot remove one.
	if n := len(list(other)); n != 0 {
		t.Errorf("another reader sees %d bookmarks", n)
	}
	if rec := h.send(t, http.MethodDelete, path+"/"+got[0].ID, other, nil); rec.Code != http.StatusNotFound {
		t.Errorf("another reader's delete = %d, want 404", rec.Code)
	}

	// A reader without the library: no such book, either way.
	if code, _ := add(stranger, early); code != http.StatusNotFound {
		t.Errorf("a bookmark in a book they cannot see = %d, want 404", code)
	}
	if n := len(list(stranger)); n != 0 {
		t.Errorf("a stranger lists %d bookmarks", n)
	}

	// A LISTENER'S bookmark: a second in the recording, in the same
	// list and order as a reader's.
	heard := map[string]any{"kind": "seconds", "seconds": 4523.0, "fraction": 0.45, "label": "Chapter 20"}
	if code, got := add(reader, heard); code != http.StatusCreated || got.Kind != "seconds" || got.Value != "4523.000" {
		t.Errorf("a bookmark at a second = %d %+v", code, got)
	}
	if got := list(reader); len(got) != 3 || got[1].Label != "Chapter 20" {
		t.Errorf("list = %+v, want the second between the two places", got)
	}

	for _, bad := range []map[string]any{
		{"kind": "seconds", "value": "12"},
		{"kind": "seconds", "seconds": -1},
		{"kind": "cfi", "value": "/6/8!/4"},
		{"kind": "cfi", "value": "epubcfi(/6/8!/4)", "fraction": 1.5},
		{"kind": "cfi", "value": "epubcfi(/6/8!/4)", "label": strings.Repeat("x", 301)},
	} {
		if code, _ := add(reader, bad); code != http.StatusUnprocessableEntity {
			t.Errorf("%v = %d, want 422", bad, code)
		}
	}

	if rec := h.send(t, http.MethodDelete, path+"/"+got[0].ID, reader, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete = %d %s", rec.Code, rec.Body.String())
	}
	if left := list(reader); len(left) != 2 || left[0].Label != "Chapter 20" || left[1].Label != "Carter" {
		t.Errorf("after deleting = %+v", left)
	}

	// Access taken away: kept, not shown.
	h.exec(t, `DELETE FROM library_access WHERE user_id = $1`, readerID)
	if n := len(list(reader)); n != 0 {
		t.Errorf("%d bookmarks shown in a book no longer theirs to see", n)
	}
}

// Highlights and notes: private by default; shared, seen by
// every reader of the book and nobody else; changed and removed only
// by their own reader; and the book's notes as Markdown for study.
func TestHighlightsArePrivateUntilSharedAndOnlyWithReadersOfTheBookPostgres(t *testing.T) {
	h := newHarness(t)
	lib, _ := h.shelfLibrary(t)
	aliceID, alice := h.user(t, "hl-alice", "full")
	h.grant(t, aliceID, lib, false)
	bobID, bob := h.user(t, "hl-bob", "full")
	h.grant(t, bobID, lib, false)
	_, stranger := h.user(t, "hl-stranger", "full")

	work := h.filed(t, lib, "Barsoom")
	var edition string
	if err := h.pool.QueryRow(t.Context(),
		`SELECT edition_id::text FROM edition_works WHERE work_id = $1`, work).Scan(&edition); err != nil {
		t.Fatalf("edition: %v", err)
	}
	path := "/books/" + edition + "/highlights"

	add := func(token string, body map[string]any) (int, highlightJSON) {
		t.Helper()
		rec := h.send(t, http.MethodPost, path, token, body)
		var out highlightJSON
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}
	list := func(token string) []highlightJSON {
		t.Helper()
		rec := h.send(t, http.MethodGet, path, token, nil)
		var out struct{ Highlights []highlightJSON }
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
			t.Fatalf("list: %d %s", rec.Code, rec.Body.String())
		}
		return out.Highlights
	}

	ash := map[string]any{"kind": "cfi", "value": "epubcfi(/6/4!/4/2,/1:0,/1:22)", "excerpt": "Ash fell from the sky.",
		"section": "Prologue", "fraction": 0.01, "note": "The first line."}
	code, private := add(alice, ash)
	if code != http.StatusCreated || private.Color != "yellow" || private.Shared || !private.Mine {
		t.Fatalf("add = %d %+v, want a private yellow highlight of Alice's", code, private)
	}
	if got := list(bob); len(got) != 0 {
		t.Errorf("Bob sees %d of Alice's private highlights", len(got))
	}

	// Shared: Bob sees it under Alice's name, and may not change it.
	shared := h.send(t, http.MethodPut, path+"/"+private.ID, alice,
		map[string]any{"color": "green", "shared": true, "note": "Read this aloud at club."})
	if shared.Code != http.StatusOK {
		t.Fatalf("share: %d %s", shared.Code, shared.Body.String())
	}
	got := list(bob)
	if len(got) != 1 || got[0].Mine || got[0].By == "" || got[0].Color != "green" || got[0].Note != "Read this aloud at club." {
		t.Fatalf("Bob sees %+v, want Alice's shared green highlight under her name", got)
	}
	if rec := h.send(t, http.MethodPut, path+"/"+private.ID, bob, map[string]any{"color": "pink"}); rec.Code != http.StatusNotFound {
		t.Errorf("Bob changing Alice's highlight = %d, want 404", rec.Code)
	}
	if rec := h.send(t, http.MethodDelete, path+"/"+private.ID, bob, nil); rec.Code != http.StatusNotFound {
		t.Errorf("Bob removing Alice's highlight = %d, want 404", rec.Code)
	}

	// Bob's own, earlier in the book, comes first in his list.
	if code, _ := add(bob, map[string]any{"kind": "cfi", "value": "epubcfi(/6/2!/4/2,/1:0,/1:5)",
		"color": "blue", "fraction": 0.001, "excerpt": "Title"}); code != http.StatusCreated {
		t.Fatalf("Bob's highlight = %d", code)
	}
	if got := list(bob); len(got) != 2 || !got[0].Mine || got[1].Mine {
		t.Errorf("Bob's list = %+v, want his own first (book order), then Alice's", got)
	}
	if got := list(alice); len(got) != 1 || !got[0].Mine {
		t.Errorf("Alice sees %+v, want only her own (Bob's is private)", got)
	}

	// Nobody outside the library: no such book, either way, shared or not.
	if code, _ := add(stranger, ash); code != http.StatusNotFound {
		t.Errorf("a highlight in a book they cannot see = %d, want 404", code)
	}
	if got := list(stranger); len(got) != 0 {
		t.Errorf("a stranger sees %d highlights, shared ones included", len(got))
	}

	for _, bad := range []map[string]any{
		{"kind": "page", "value": "3"},
		{"kind": "cfi", "value": "/6/4!/4"},
		{"kind": "cfi", "value": "epubcfi(/6/4!/4)", "color": "purple"},
		{"kind": "cfi", "value": "epubcfi(/6/4!/4)", "fraction": -1},
	} {
		if code, _ := add(alice, bad); code != http.StatusUnprocessableEntity {
			t.Errorf("%v = %d, want 422", bad, code)
		}
	}

	// The book's notes, for study: Bob's export holds both, Alice's attributed.
	rec := h.send(t, http.MethodGet, "/books/"+edition+"/notes.md", bob, nil)
	md := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.HasPrefix(md, "# Notes on Barsoom") ||
		!strings.Contains(md, "## Prologue") || !strings.Contains(md, "> Ash fell from the sky.") ||
		!strings.Contains(md, "Read this aloud at club.") || !strings.Contains(md, "— ") {
		t.Errorf("notes.md = %d\n%s", rec.Code, md)
	}
	if rec := h.send(t, http.MethodGet, "/books/"+edition+"/notes.md", stranger, nil); rec.Code != http.StatusNotFound {
		t.Errorf("a stranger's notes.md = %d, want 404", rec.Code)
	}

	// Removed by its own reader; access taken away hides the shared one too.
	if rec := h.send(t, http.MethodDelete, path+"/"+private.ID, alice, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("Alice removing her highlight = %d", rec.Code)
	}
	if got := list(bob); len(got) != 1 || !got[0].Mine {
		t.Errorf("after Alice removed hers, Bob sees %+v", got)
	}
	h.exec(t, `DELETE FROM library_access WHERE user_id = $1`, bobID)
	if got := list(bob); len(got) != 0 {
		t.Errorf("%d highlights shown in a book no longer Bob's to see", len(got))
	}
}

func TestNotesMarkdownReadsAsAStudySheet(t *testing.T) {
	got := notesMarkdown("The Monster Men", []highlightJSON{
		{Section: "Chapter 1", Excerpt: "Captain John Carter of Virginia awoke", Note: "Opening.", Mine: true},
		{Section: "Chapter 1", Excerpt: "the Change", By: "Sam"},
		{Section: "Chapter 2", Note: "Dejah Thoris arrives.", Mine: true},
	})
	want := "# Notes on The Monster Men\n\n## Chapter 1\n\n> Captain John Carter of Virginia awoke\n\nOpening.\n\n> the Change\n\n— Sam\n\n## Chapter 2\n\nDejah Thoris arrives.\n"
	if got != want {
		t.Errorf("notesMarkdown =\n%q\nwant\n%q", got, want)
	}
	if got := fileSafe(`Who: "Me"/You?`); got != "Who MeYou" {
		t.Errorf("fileSafe = %q", got)
	}
}

// A PDF's highlight is a page and the areas of it covered; the
// server takes nothing else under kind "page", and still takes a CFI.
func TestAHighlightIsACFIOrAPageAndItsAreas(t *testing.T) {
	for value, ok := range map[string]bool{
		"12:0.1000,0.2000,0.3000,0.0150":        true,
		"3:0,0,1,1;0.5000,0.5000,0.2500,0.0100": true,
		"12":                                    false, // a page with no area
		"0:0.1,0.1,0.1,0.1":                     false, // no page 0
		"x:0.1,0.1,0.1,0.1":                     false,
		"12:0.1,0.2,0.3":                        false, // three numbers
		"12:0.1,0.2,0.3,1.5":                    false, // off the page
		"12:0.1,0.2,0.3,-0.1":                   false,
		"12:" + strings.Repeat("0.1,0.1,0.1,0.1;", 60) + "0,0,0,0": false, // too many areas
	} {
		req := highlightRequest{Kind: "page", Value: value}
		if p := req.problems(true); (len(p) == 0) != ok {
			t.Errorf("page highlight %q: problems %v, want accepted=%v", value, p, ok)
		}
	}
	cfi := highlightRequest{Kind: "cfi", Value: "epubcfi(/6/8!/4/2,/1:0,/1:11)"}
	if p := cfi.problems(true); len(p) != 0 {
		t.Errorf("a CFI highlight is refused: %v", p)
	}
	other := highlightRequest{Kind: "seconds", Value: "12"}
	if p := other.problems(true); p["kind"] == "" {
		t.Errorf("a highlight of kind seconds is taken: %v", p)
	}
}
