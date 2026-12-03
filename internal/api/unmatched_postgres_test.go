package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Fabled-Sword/librarian/internal/db"
)

// The list behind the number.
//
// Adoption printed "19 unmatched" in the Providers card and nothing anywhere
// named the 19. The classification itself is SQL and is pinned in the enrich
// package; what these tests pin is the route — who may read it, and that the
// page carries a cursor that actually pages.

type unmatchedRead struct {
	Items []struct {
		WorkID    string   `json:"work_id"`
		EditionID string   `json:"edition_id"`
		Title     string   `json:"title"`
		Authors   []string `json:"authors"`
		Reason    string   `json:"reason"`
	} `json:"items"`
	NextCursor string `json:"next_cursor"`
	Total      int64  `json:"total"`
}

func (h *harness) readUnmatched(t *testing.T, token, cursor string) unmatchedRead {
	t.Helper()
	path := "/providers/unmatched"
	if cursor != "" {
		path += "?cursor=" + cursor
	}
	rec := h.send(t, http.MethodGet, path, token, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("read unmatched: %d %s", rec.Code, rec.Body.String())
	}
	var out unmatchedRead
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return out
}

func TestAnAdminReadsTheBooksWithNoProviderRecordPostgres(t *testing.T) {
	h := newHarness(t)
	h.detailsBook(t)
	_, token := h.admin(t)

	out := h.readUnmatched(t, token, "")

	if out.Total < 1 || len(out.Items) < 1 {
		t.Fatalf("read %d of %d books, want the unlinked fixture listed", len(out.Items), out.Total)
	}
	var found bool
	for _, it := range out.Items {
		if it.EditionID == "" {
			continue
		}
		if it.Reason == "" {
			t.Errorf("%q came back with no reason — the number without the reason is what this replaces", it.Title)
		}
		found = true
	}
	if !found {
		t.Errorf("no book came back with an edition id, so nothing in the list can be opened: %+v", out.Items)
	}
}

// THE ACL. A reader — even one who can manage a library — is not an admin, and
// this route hands back every book on every library's shelf.
func TestANonAdminCannotReadTheUnmatchedListPostgres(t *testing.T) {
	h := newHarness(t)
	b := h.detailsBook(t)
	uid, token := h.user(t, "unmatched-reader", "full")
	h.grant(t, uid, b.lib, true) // can MANAGE the library, still not an admin

	rec := h.send(t, http.MethodGet, "/providers/unmatched", token, nil)

	if rec.Code == http.StatusOK {
		t.Fatalf("a non-admin read the list: %s", rec.Body.String())
	}
	if rec.Code != http.StatusForbidden {
		t.Errorf("status = %d, want 403", rec.Code)
	}
}

// A cursor we did not mint is refused rather than being read as the start of
// the list — a list whose purpose is "which books are missing" must not
// silently answer a different question than it was asked.
func TestAJunkCursorIsRefusedPostgres(t *testing.T) {
	h := newHarness(t)
	h.detailsBook(t)
	_, token := h.admin(t)

	for _, junk := range []string{"!!!not-base64!!!", "bm8tc2VwYXJhdG9y", "eAEfbm90LWEtdXVpZA"} {
		rec := h.send(t, http.MethodGet, "/providers/unmatched?cursor="+junk, token, nil)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("cursor %q gave %d, want 400: %s", junk, rec.Code, rec.Body.String())
		}
	}
}

// The cursor the page hands back is one the page accepts, and it moves. A
// round-trip rather than a format assertion: the encoding is ours to change,
// and what must hold is that it works.
func TestTheUnmatchedCursorRoundTripsPostgres(t *testing.T) {
	h := newHarness(t)
	for i := 0; i < 3; i++ {
		h.detailsBook(t)
	}
	_, token := h.admin(t)

	first := h.readUnmatched(t, token, "")
	if first.Total < 3 {
		t.Fatalf("total = %d, want at least the 3 fixtures", first.Total)
	}
	// The page size is 50, so one read holds them all and next_cursor is
	// empty. Assert that rather than paging, because a cursor invented for a
	// full page would be a cursor nobody ever uses.
	if first.NextCursor != "" {
		t.Errorf("next_cursor = %q on a list shorter than one page", first.NextCursor)
	}
	if len(first.Items) != int(first.Total) {
		t.Errorf("read %d items for a total of %d", len(first.Items), first.Total)
	}
	// And a cursor we mint ourselves from the last row is accepted and returns
	// nothing after it.
	last := first.Items[len(first.Items)-1]
	after := h.readUnmatched(t, token, encodeCursorForTest(t, h, last.WorkID))
	for _, it := range after.Items {
		if it.WorkID == last.WorkID {
			t.Errorf("the cursor returned the row it pointed at")
		}
	}
}

// encodeCursorForTest builds the cursor the handler would have emitted for a
// work, through the same encoder, so the test cannot pass against a format the
// handler does not produce.
func encodeCursorForTest(t *testing.T, h *harness, workID string) string {
	t.Helper()
	var sortTitle string
	if err := h.pool.QueryRow(context.Background(),
		`SELECT sort_title FROM works WHERE id = $1`, workID).Scan(&sortTitle); err != nil {
		t.Fatalf("read sort_title: %v", err)
	}
	id, ok := db.ParseUUID(workID)
	if !ok {
		t.Fatalf("bad uuid %q", workID)
	}
	return encodeUnmatchedCursor(sortTitle, id)
}
