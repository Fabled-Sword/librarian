package api

import (
	"encoding/json"
	"net/http"
	"testing"
)

// A book's Hardcover link on the book page: shown as the resolver left
// it, named by a person who manages the library, and forgotten again — and
// never by a reader who only reads it.
func TestABooksHardcoverLinkIsShownAndAManagerCanNameItPostgres(t *testing.T) {
	h := newHarness(t)
	lib, readerToken := h.shelfLibrary(t)
	managerID, managerToken := h.user(t, "shelf-manager", "full")
	h.grant(t, managerID, lib, true)
	// A reader who could write elsewhere, so the refusal below is the
	// library's manage right and not the token's scope.
	writerID, writerToken := h.user(t, "shelf-writer", "full")
	h.grant(t, writerID, lib, false)

	work := h.filed(t, lib, "Nobody Knows")
	var edition string
	if err := h.pool.QueryRow(t.Context(),
		`SELECT edition_id::text FROM edition_works WHERE work_id = $1`, work).Scan(&edition); err != nil {
		t.Fatalf("edition: %v", err)
	}
	h.exec(t, `INSERT INTO hardcover_links (edition_id, state, reason)
	           VALUES ($1, 'unmatched', 'Nothing names a Hardcover book.')`, edition)

	detail := func() hardcoverLinkJSON {
		t.Helper()
		rec := h.send(t, http.MethodGet, "/books/"+edition, readerToken, nil)
		var b struct{ Hardcover hardcoverLinkJSON }
		if err := json.Unmarshal(rec.Body.Bytes(), &b); rec.Code != http.StatusOK || err != nil {
			t.Fatalf("detail: %d %s", rec.Code, rec.Body.String())
		}
		return b.Hardcover
	}
	if got := detail(); got.State != "unmatched" || got.Reason == "" || got.URL != "" {
		t.Errorf("before = %+v", got)
	}

	path := "/books/" + edition + "/hardcover"
	if rec := h.send(t, http.MethodPut, path, writerToken, map[string]any{"book_id": 467611}); rec.Code != http.StatusNotFound {
		t.Errorf("a reader named the link: %d", rec.Code)
	}
	if rec := h.send(t, http.MethodPut, path, managerToken, map[string]any{"book_id": 0}); rec.Code == http.StatusOK {
		t.Error("a pick with no book was accepted")
	}
	if rec := h.send(t, http.MethodPut, path, managerToken, map[string]any{"book_id": 467611}); rec.Code != http.StatusOK {
		t.Fatalf("pick: %d %s", rec.Code, rec.Body.String())
	}
	if got := detail(); got.State != "linked" || got.BookID != 467611 || got.How != "person" ||
		got.URL != "https://hardcover.app/id/book/467611" {
		t.Errorf("after the pick = %+v", got)
	}

	// Forgotten, it is unchecked again — the resolver's to work out.
	if rec := h.send(t, http.MethodDelete, path, managerToken, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("clear: %d %s", rec.Code, rec.Body.String())
	}
	if got := detail(); got.State != "unchecked" {
		t.Errorf("after clearing = %+v", got)
	}

	// Coverage counts the shelf, the unlooked-at included. An admin's read,
	// beside the other provider status.
	h.exec(t, `UPDATE users SET is_admin = true WHERE id = $1`, managerID)
	rec := h.send(t, http.MethodGet, "/providers/hardcover/coverage", managerToken, nil)
	var cov hardcoverCoverage
	_ = json.Unmarshal(rec.Body.Bytes(), &cov)
	if rec.Code != http.StatusOK || cov.Total != 1 || cov.Unchecked != 1 {
		t.Errorf("coverage = %d %+v", rec.Code, cov)
	}
}
