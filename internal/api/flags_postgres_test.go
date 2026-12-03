package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/Fabled-Sword/librarian/internal/db"
)

// "This is wrong" against a real database.
//
// WHY POSTGRES and not a handler test with a fake querier: everything worth
// proving here is enforced by SQL rather than by Go. Raise-once is a partial
// unique index; idempotent clearing is `AND cleared_at IS NULL` in an UPDATE;
// and the queue's scope is a join against library_access. A fake querier would
// return whatever it was told to, which is precisely the part that can be
// wrong.

// flaggedBook is what these tests read back off the book page.
type flaggedBook struct {
	CanEdit bool `json:"can_edit"`
	Flags   []struct {
		ID        string `json:"id"`
		FieldName string `json:"field_name"`
		Note      string `json:"note"`
	} `json:"flags"`
}

func (h *harness) bookFlags(t *testing.T, token string, b detailsBook) flaggedBook {
	t.Helper()
	rec := h.send(t, http.MethodGet, "/books/"+db.UUIDString(b.edition), token, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("read book: %d %s", rec.Code, rec.Body.String())
	}
	var out flaggedBook
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode book: %v", err)
	}
	return out
}

// openFlagRows counts what is actually stored, open and cleared alike.
func (h *harness) flagRows(t *testing.T, b detailsBook) (open, all int) {
	t.Helper()
	if err := h.pool.QueryRow(context.Background(),
		`SELECT count(*) FILTER (WHERE cleared_at IS NULL), count(*)
		 FROM data_flags WHERE entity_id = $1`, b.edition).Scan(&open, &all); err != nil {
		t.Fatalf("count flags: %v", err)
	}
	return open, all
}

// A flag is raised once, read back from both surfaces, and comes down.
//
// The second raise is the load-bearing assertion. A person who presses "this is
// wrong" twice — because the first press scrolled away, or because they thought
// of a better note — must not end up with two flags on one book, and the thing
// that guarantees it is the partial unique index rather than any check in the
// handler. So the test presses twice with different notes and then counts ROWS,
// not responses.
func TestAFlagIsRaisedOnceEditedInPlaceAndClearedPostgres(t *testing.T) {
	h := newHarness(t)
	b := h.detailsBook(t)
	uid, token := h.user(t, "manager", "full")
	h.grant(t, uid, b.lib, true)
	path := "/books/" + db.UUIDString(b.edition) + "/flag"

	if got := h.bookFlags(t, token, b); len(got.Flags) != 0 {
		t.Fatalf("a fresh book already carries %d flags", len(got.Flags))
	}

	if rec := h.send(t, http.MethodPost, path, token, raiseFlagRequest{
		Note: "The title is the series, not the book",
	}); rec.Code != http.StatusOK {
		t.Fatalf("raise: %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.send(t, http.MethodPost, path, token, raiseFlagRequest{
		Note: "Actually the author is wrong too",
	}); rec.Code != http.StatusOK {
		t.Fatalf("raise again: %d %s", rec.Code, rec.Body.String())
	}

	open, all := h.flagRows(t, b)
	if open != 1 || all != 1 {
		t.Fatalf("after two presses: %d open of %d rows, want 1 of 1", open, all)
	}

	got := h.bookFlags(t, token, b)
	if len(got.Flags) != 1 {
		t.Fatalf("book page shows %d flags, want 1", len(got.Flags))
	}
	if got.Flags[0].Note != "Actually the author is wrong too" {
		t.Errorf("note = %q, want the second press's words", got.Flags[0].Note)
	}
	if got.Flags[0].FieldName != "" {
		t.Errorf("field_name = %q, want the whole-record flag", got.Flags[0].FieldName)
	}

	// The queue is the other surface, and the one the operator works from.
	q := h.queue(t, token)
	if len(q.Flags) != 1 {
		t.Fatalf("review queue shows %d flags, want 1", len(q.Flags))
	}
	if q.Flags[0].BookTitle != "Tanar of Pellucidar" {
		t.Errorf("queue row names %q, want the book's title", q.Flags[0].BookTitle)
	}
	if q.Flags[0].RaisedBy != "manager" {
		t.Errorf("raised_by = %q, want the person who pressed it", q.Flags[0].RaisedBy)
	}
	if q.Totals.Flags != 1 {
		t.Errorf("totals.flags = %d, want 1", q.Totals.Flags)
	}

	if rec := h.send(t, http.MethodDelete, path, token, nil); rec.Code != http.StatusOK {
		t.Fatalf("clear: %d %s", rec.Code, rec.Body.String())
	}
	if open, all := h.flagRows(t, b); open != 0 || all != 1 {
		t.Fatalf("after clearing: %d open of %d rows, want 0 of 1", open, all)
	}
	if got := h.bookFlags(t, token, b); len(got.Flags) != 0 {
		t.Errorf("book page still shows %d flags after clearing", len(got.Flags))
	}
	if q := h.queue(t, token); len(q.Flags) != 0 || q.Totals.Flags != 0 {
		t.Errorf("queue still shows %d flags (total %d) after clearing", len(q.Flags), q.Totals.Flags)
	}
}

// Clearing a flag that is already down is a 409, not a silent success.
//
// Two managers working the queue at once is the case: the second one's press
// must not rewrite who cleared it and when. `AND cleared_at IS NULL` in the
// UPDATE is what makes the second press return no row at all, and this test
// fails if that clause is ever dropped — the row would update again and the
// handler would answer 200.
func TestClearingAFlagTwiceIsRefusedPostgres(t *testing.T) {
	h := newHarness(t)
	b := h.detailsBook(t)
	uid, token := h.user(t, "manager", "full")
	h.grant(t, uid, b.lib, true)
	path := "/books/" + db.UUIDString(b.edition) + "/flag"

	if rec := h.send(t, http.MethodPost, path, token, raiseFlagRequest{}); rec.Code != http.StatusOK {
		t.Fatalf("raise: %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.send(t, http.MethodDelete, path, token, nil); rec.Code != http.StatusOK {
		t.Fatalf("clear: %d %s", rec.Code, rec.Body.String())
	}
	rec := h.send(t, http.MethodDelete, path, token, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("second clear: %d %s, want 409", rec.Code, rec.Body.String())
	}
}

// A reader can see the book and cannot mark it, and never sees the queue.
//
// The shared-library case is the one that matters: `reader` has read access to
// this library, so the 404 on the flag route cannot be coming from the book
// being invisible. It is coming from can_manage, which is the whole claim.
func TestFlaggingNeedsManageOnTheLibraryPostgres(t *testing.T) {
	h := newHarness(t)
	b := h.detailsBook(t)
	mgr, mgrToken := h.user(t, "manager", "full")
	h.grant(t, mgr, b.lib, true)
	reader, readerToken := h.user(t, "reader", "full")
	h.grant(t, reader, b.lib, false)
	path := "/books/" + db.UUIDString(b.edition) + "/flag"

	// The control: the reader CAN read this book.
	if got := h.bookFlags(t, readerToken, b); got.CanEdit {
		t.Fatal("a reader is told they can edit the book")
	}

	if rec := h.send(t, http.MethodPost, path, readerToken, raiseFlagRequest{Note: "nope"}); rec.Code != http.StatusNotFound {
		t.Fatalf("reader raising: %d %s, want 404", rec.Code, rec.Body.String())
	}
	if open, _ := h.flagRows(t, b); open != 0 {
		t.Fatalf("a reader's refused press stored %d flags", open)
	}

	if rec := h.send(t, http.MethodPost, path, mgrToken, raiseFlagRequest{Note: "yes"}); rec.Code != http.StatusOK {
		t.Fatalf("manager raising: %d %s", rec.Code, rec.Body.String())
	}
	if q := h.queue(t, readerToken); len(q.Flags) != 0 || q.Totals.Flags != 0 {
		t.Errorf("the reader's queue shows %d flags (total %d), want none", len(q.Flags), q.Totals.Flags)
	}
	if q := h.queue(t, mgrToken); len(q.Flags) != 1 {
		t.Errorf("the manager's queue shows %d flags, want 1", len(q.Flags))
	}
	if rec := h.send(t, http.MethodDelete, path, readerToken, nil); rec.Code != http.StatusNotFound {
		t.Errorf("reader clearing: %d %s, want 404", rec.Code, rec.Body.String())
	}
}

// A note longer than the cap is refused, and nothing is stored.
//
// The cap is about size rather than content, so the assertion is about size:
// one character under passes, and the refusal leaves no row behind.
func TestAnOverlongNoteIsRefusedPostgres(t *testing.T) {
	h := newHarness(t)
	b := h.detailsBook(t)
	uid, token := h.user(t, "manager", "full")
	h.grant(t, uid, b.lib, true)
	path := "/books/" + db.UUIDString(b.edition) + "/flag"

	rec := h.send(t, http.MethodPost, path, token, raiseFlagRequest{
		Note: strings.Repeat("x", flagNoteMax+1),
	})
	if rec.Code != http.StatusUnprocessableEntity && rec.Code != http.StatusBadRequest {
		t.Fatalf("overlong note: %d %s, want a refusal", rec.Code, rec.Body.String())
	}
	if open, all := h.flagRows(t, b); open != 0 || all != 0 {
		t.Fatalf("a refused note stored %d open of %d rows", open, all)
	}

	if rec := h.send(t, http.MethodPost, path, token, raiseFlagRequest{
		Note: strings.Repeat("x", flagNoteMax),
	}); rec.Code != http.StatusOK {
		t.Fatalf("a note exactly at the cap: %d %s", rec.Code, rec.Body.String())
	}
}
