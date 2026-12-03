package api

import (
	"encoding/json"
	"net/http"
	"testing"
)

// Settings → Log: the books earlier versions moved, newest first, each with
// its book linked.

type logRead struct {
	Items      []logEntry `json:"items"`
	NextCursor string     `json:"next_cursor"`
	Counts     *logCounts `json:"counts"`
}

func (h *harness) readLog(t *testing.T, token, query string) logRead {
	t.Helper()
	rec := h.send(t, http.MethodGet, "/log"+query, token, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("log%s: %d %s", query, rec.Code, rec.Body.String())
	}
	var out logRead
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return out
}

func TestTheLogIsTheBooksMovedNewestFirstPostgres(t *testing.T) {
	h := newHarness(t)
	h.exec(t, `DELETE FROM filing_moves`)
	lib, _ := h.shelfLibrary(t)
	_, token := h.admin(t)

	// One book still on the shelf; another whose work has since gone, which
	// keeps the title it had when it moved.
	work := h.filed(t, lib, "Log Book One")
	var edition string
	if err := h.pool.QueryRow(t.Context(),
		`SELECT edition_id::text FROM edition_works WHERE work_id = $1`, work).Scan(&edition); err != nil {
		t.Fatalf("edition: %v", err)
	}
	h.exec(t, `INSERT INTO filing_moves (edition_id, work_id, title, author, from_dir, to_dir, renamed, occasion, filed_at)
	           VALUES ($1, $2, 'Log Book One', 'Log Author', '/library/log book one',
	                   '/library/Log Author/Log Book One', 2, 'arrival', now() - interval '3 hours')`,
		edition, work)
	h.exec(t, `INSERT INTO filing_moves (title, author, from_dir, to_dir, occasion, filed_at)
	           VALUES ('Log Book Gone', 'Log Author', '/library/gone', '/library/Log Author/Log Book Gone',
	                   'book', now() - interval '1 hour')`)

	got := h.readLog(t, token, "")
	if len(got.Items) != 2 || got.Items[0].Name != "Log Book Gone" || got.Items[1].Name != "Log Book One" {
		t.Fatalf("log = %+v, want the two moves newest first", got.Items)
	}
	if b := got.Items[1].Book; b == nil || b.EditionID != edition || b.Title != "Log Book One" {
		t.Errorf("the moved copy's book = %+v", b)
	}
	if fm := got.Items[1]; fm.Kind != "filing" || fm.Occasion != "arrival" || fm.Renamed != 2 || fm.From == fm.To {
		t.Errorf("filing = %+v", fm)
	}
	if got.Counts == nil || got.Counts.Filing != 2 {
		t.Errorf("counts = %+v", got.Counts)
	}

	if rec := h.send(t, http.MethodGet, "/log?kind=everything", token, nil); rec.Code != http.StatusBadRequest {
		t.Errorf("an unknown kind: %d", rec.Code)
	}
}

// Every row exactly once across pages, even where two share a moment.
func TestTheLogPagesWithoutRepeatingOrSkippingPostgres(t *testing.T) {
	h := newHarness(t)
	h.exec(t, `DELETE FROM filing_moves`)
	_, token := h.admin(t)
	// 55 moves, in pairs that share a timestamp: the cursor has to break the
	// tie by key, or a page boundary between a pair loses one of them.
	h.exec(t, `INSERT INTO filing_moves (title, author, from_dir, to_dir, occasion, filed_at)
	           SELECT 'move ' || i, 'Log Author', '/library/' || i, '/library/Log Author/' || i, 'arrival',
	                  now() - (i / 2) * interval '1 minute'
	             FROM generate_series(1, $1) AS i`, logPageSize+5)

	first := h.readLog(t, token, "")
	if len(first.Items) != logPageSize || first.NextCursor == "" {
		t.Fatalf("first page: %d rows, cursor %q", len(first.Items), first.NextCursor)
	}
	second := h.readLog(t, token, "?cursor="+first.NextCursor)
	if len(second.Items) != 5 || second.NextCursor != "" {
		t.Fatalf("second page: %d rows, cursor %q", len(second.Items), second.NextCursor)
	}
	// The count comes once, with the first page.
	if second.Counts != nil {
		t.Error("a later page repeated the counts")
	}
	seen := map[string]bool{}
	for _, e := range append(first.Items, second.Items...) {
		if seen[e.Key] {
			t.Errorf("%s shown twice", e.Name)
		}
		seen[e.Key] = true
	}
	if len(seen) != logPageSize+5 {
		t.Errorf("%d distinct rows, want %d", len(seen), logPageSize+5)
	}

	if rec := h.send(t, http.MethodGet, "/log?cursor=not-ours", token, nil); rec.Code != http.StatusBadRequest {
		t.Errorf("a cursor that is not ours: %d", rec.Code)
	}
}
