package api

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"strings"
	"testing"

	"github.com/Fabled-Sword/librarian/internal/hcsync"
	"github.com/Fabled-Sword/librarian/internal/providers"
)

// ratingHC is a reader's Hardcover row for one book, rated, reviewed or not.
type ratingHC struct {
	recordingHC
	held   providers.HardcoverUserBook
	review string
	found  bool
	writes []map[string]any
}

func (f *ratingHC) HardcoverUserBookFor(context.Context, string, int, int) (providers.HardcoverUserBook, bool, error) {
	return f.held, f.found, nil
}

func (f *ratingHC) HardcoverWriteUserBook(_ context.Context, _ string, userBookID, _ int, o map[string]any) (int, error) {
	f.writes = append(f.writes, maps.Clone(o))
	if userBookID == 0 {
		f.held, f.found = providers.HardcoverUserBook{ID: 31}, true
	}
	if v, ok := o["rating"]; ok {
		f.held.Rating, _ = v.(float64)
	}
	if v, ok := o["review_markdown"]; ok {
		f.review, _ = v.(string)
	}
	return f.held.ID, nil
}

func (f *ratingHC) HardcoverUserReview(context.Context, string, int) (string, error) {
	return f.review, nil
}

// rated is the ratings written, in order; a cleared one is 0.
func (f *ratingHC) rated() []float64 {
	var out []float64
	for _, w := range f.writes {
		if v, ok := w["rating"]; ok {
			r, _ := v.(float64)
			out = append(out, r)
		}
	}
	return out
}

// A reader rates a book in half stars. It is theirs without Hardcover;
// with it, the rating goes there — and taking it back clears Hardcover's only
// while Hardcover still holds the one this server sent.
func TestAReadersRatingGoesToTheirHardcoverPostgres(t *testing.T) {
	h := newHarness(t)
	lib, _ := h.shelfLibrary(t)
	readerID, reader := h.user(t, "rating-reader", "full")
	h.grant(t, readerID, lib, false)
	soloID, solo := h.user(t, "rating-solo", "full")
	h.grant(t, soloID, lib, false)

	work := h.filed(t, lib, "The Outlaw of Torn")
	var edition string
	if err := h.pool.QueryRow(t.Context(),
		`SELECT edition_id::text FROM edition_works WHERE work_id = $1`, work).Scan(&edition); err != nil {
		t.Fatalf("edition: %v", err)
	}
	h.exec(t, `INSERT INTO hardcover_links (edition_id, state, book_id, edition_hc_id, how)
	           VALUES ($1, 'linked', 445577, 556688, 'isbn')`, edition)
	h.exec(t, `INSERT INTO hardcover_accounts (user_id, method, access_token, hc_user_id)
	           VALUES ($1, 'token', 'rating-token', 11)`, readerID)

	hc := &ratingHC{}
	sender := &hcsync.Service{Q: h.q, HC: hc}
	rate := func(token string, rating any) ratingJSON {
		t.Helper()
		rec := h.send(t, http.MethodPut, "/books/"+edition+"/rating", token, map[string]any{"rating": rating})
		var out ratingJSON
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
			t.Fatalf("rate %v: %d %s", rating, rec.Code, rec.Body.String())
		}
		return out
	}
	mine := func(token string) ratingJSON {
		t.Helper()
		rec := h.send(t, http.MethodGet, "/books/"+edition, token, nil)
		var b book
		if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil || b.MyRating == nil {
			t.Fatalf("detail: %d %s", rec.Code, rec.Body.String())
		}
		return *b.MyRating
	}

	// Without Hardcover: theirs, and nothing is due anywhere.
	if got := rate(solo, 4); got.Rating != 4 || got.Hardcover != "" {
		t.Errorf("solo rating = %+v, want 4 and nothing to send", got)
	}
	if rec := h.send(t, http.MethodPut, "/books/"+edition+"/rating", solo, map[string]any{"rating": 4.3}); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("a rating off the half stars = %d, want 422", rec.Code)
	}

	// With it: due, then sent as a new row carrying the rating.
	if got := rate(reader, 4.5); got.Hardcover != "pending" {
		t.Errorf("rating = %+v, want it waiting to go", got)
	}
	if rep := sender.Pass(t.Context()); rep.RatingsSent != 1 {
		t.Fatalf("pass = %+v, want one rating sent", rep)
	}
	if got := mine(reader); got.Rating != 4.5 || got.Hardcover != "sent" {
		t.Errorf("after the pass = %+v, want 4.5 sent", got)
	}
	if mine(solo).Rating != 4 {
		t.Error("one reader's rating moved another's")
	}

	// Changed here: Hardcover's row is updated.
	rate(reader, 5)
	sender.Pass(t.Context())
	if got := hc.rated(); len(got) != 2 || got[1] != 5 {
		t.Fatalf("sent %v, want 4.5 then 5", got)
	}

	// Changed on Hardcover since: taking it back here leaves theirs alone.
	hc.held.Rating = 3
	rate(reader, nil)
	sender.Pass(t.Context())
	if got := hc.rated(); len(got) != 2 {
		t.Errorf("sent %v, want Hardcover's own 3 left alone", got)
	}
	if got := mine(reader); got.Rating != 0 || got.Result == "" {
		t.Errorf("after taking it back = %+v, want no rating and the reason it stayed", got)
	}

	// A review goes with it, and is taken back while it is still ours.
	review := func(body map[string]any) ratingJSON {
		t.Helper()
		rec := h.send(t, http.MethodPut, "/books/"+edition+"/rating", reader, body)
		var out ratingJSON
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
			t.Fatalf("review %v: %d %s", body, rec.Code, rec.Body.String())
		}
		return out
	}
	if got := review(map[string]any{"review": "Vivenna steals it.", "spoilers": true}); got.Review != "Vivenna steals it." || !got.Spoilers || got.Rating != 0 {
		t.Errorf("review = %+v, want it kept beside no rating", got)
	}
	sender.Pass(t.Context())
	if hc.review != "Vivenna steals it." {
		t.Errorf("Hardcover has review %q", hc.review)
	}
	last := hc.writes[len(hc.writes)-1]
	if last["review_has_spoilers"] != true || last["reviewed_at"] == nil {
		t.Errorf("the review went as %v, want spoilers marked and a date", last)
	}
	review(map[string]any{"review": ""})
	sender.Pass(t.Context())
	if hc.review != "" {
		t.Errorf("Hardcover kept review %q after it was taken back", hc.review)
	}

	// A sign-in that may not send reviews: the review stays here, said so.
	h.exec(t, `UPDATE hardcover_accounts SET scope = 'read:me read:library write:library' WHERE user_id = $1`, readerID)
	writes := len(hc.writes)
	review(map[string]any{"review": "A better second read."})
	sender.Pass(t.Context())
	if len(hc.writes) != writes {
		t.Errorf("a review went without write:reviews: %v", hc.writes[writes:])
	}
	if got := mine(reader); got.Review != "A better second read." || !strings.Contains(got.Result, "does not allow reviews") {
		t.Errorf("after a review it may not send = %+v", got)
	}
	if rec := h.send(t, http.MethodGet, "/account/hardcover", reader, nil); !strings.Contains(rec.Body.String(), "write:reviews") {
		t.Errorf("the account does not say what is missing: %s", rec.Body.String())
	}

	// Their Hardcover's rating, read back with their shelves, is shown.
	h.exec(t, `INSERT INTO hardcover_shelf (user_id, hc_book_id, hc_user_book_id, status_id, pulled_at, rating)
	           VALUES ($1, 445577, 31, 3, now(), 3)`, readerID)
	if got := mine(reader); got.OnHardcover != 3 {
		t.Errorf("on_hardcover = %v, want their Hardcover's 3", got.OnHardcover)
	}
}
