package api

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

// A save that moves a listener's place further than listening could have
// keeps the place it left as a bookmark: one per book, the newest jump's, and
// never over a place the reader marked themselves.
func TestThePlaceBeforeAJumpIsKeptAsABookmarkPostgres(t *testing.T) {
	h := newHarness(t)
	lib, _ := h.shelfLibrary(t)
	readerID, reader := h.user(t, "jump-reader", "full")
	h.grant(t, readerID, lib, false)
	work := h.filed(t, lib, "The Gate of the Feral Gods")
	var edition string
	if err := h.pool.QueryRow(t.Context(),
		`SELECT edition_id::text FROM edition_works WHERE work_id = $1`, work).Scan(&edition); err != nil {
		t.Fatalf("edition: %v", err)
	}
	path := "/books/" + edition
	start := time.Date(2026, 10, 28, 14, 0, 0, 0, time.UTC)
	save := func(after time.Duration, seconds float64) {
		t.Helper()
		body := map[string]any{"seconds": seconds, "progress_pct": seconds / 650, "at": start.Add(after).Format(time.RFC3339)}
		if rec := h.send(t, http.MethodPut, path+"/position", reader, body); rec.Code != http.StatusOK {
			t.Fatalf("save %v: %d %s", seconds, rec.Code, rec.Body.String())
		}
	}
	marks := func() []bookmarkJSON {
		t.Helper()
		rec := h.send(t, http.MethodGet, path+"/bookmarks", reader, nil)
		var body struct {
			Bookmarks []bookmarkJSON `json:"bookmarks"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("bookmarks: %v %s", err, rec.Body.String())
		}
		return body.Bookmarks
	}

	// Listening, then a speaker's 0:00 before it reached the place.
	save(0, 7200)
	save(10*time.Second, 7240)
	save(20*time.Second, 0)
	got := marks()
	if len(got) != 1 || got[0].Value != "7240.000" || got[0].Label != "Before the jump to 0:00" {
		t.Fatalf("after the jump to the start = %+v", got)
	}

	// From the start, nothing is worth keeping; listening is not a jump.
	save(30*time.Second, 16284)
	save(40*time.Second, 16294)
	// An hour offline, replayed in one save, is listening too.
	save(time.Hour, 16294+3600)
	if got := marks(); len(got) != 1 || got[0].Value != "7240.000" {
		t.Fatalf("after listening = %+v", got)
	}

	// The next jump replaces the place kept, rather than adding one.
	save(time.Hour+10*time.Second, 600)
	if got := marks(); len(got) != 1 || got[0].Value != "19894.000" || got[0].Label != "Before the jump to 10:00" {
		t.Fatalf("after a second jump = %+v", got)
	}

	// A place the reader marked themselves stays theirs.
	if rec := h.send(t, http.MethodPost, path+"/bookmarks", reader,
		map[string]any{"kind": "seconds", "seconds": 600, "label": "Mine"}); rec.Code != http.StatusCreated {
		t.Fatalf("mark: %d %s", rec.Code, rec.Body.String())
	}
	save(time.Hour+20*time.Second, 9000)
	labels := map[string]string{}
	for _, m := range marks() {
		labels[m.Value] = m.Label
	}
	if len(labels) != 1 || labels["600.000"] != "Mine" {
		t.Fatalf("after jumping from a marked place = %v", labels)
	}
}
