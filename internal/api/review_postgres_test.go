package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Fabled-Sword/librarian/internal/db"
)

// The pair queue against a real database.
//
// WHY THIS IS A POSTGRES TEST and not a handler test with a fake querier: what
// is under test is that each side's library comes back at all, and the join
// that fetches it lives in SQL. A fake would return whatever the fake was told
// to, which is the one thing that cannot be wrong here.

func (h *harness) queue(t *testing.T, token string) reviewQueue {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/review", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
	}
	var out reviewQueue
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return out
}

// Each half of a pair card names the library it lives in.
//
// This is not decoration. A scan withdraws a stale card only for
// the groupings that scan itself saw, so a person's question in front of a
// card they do not believe is "which library do I scan to make it go away?" —
// and until this, answering it took a grouping lookup per side.
//
// The fixture is deliberately the CROSS-LIBRARY pair, because it is the case
// where the two names differ: a bug that returned one side's library for both
// would pass against two books on the same shelf.
func TestEachSideOfAPairNamesItsOwnLibraryPostgres(t *testing.T) {
	h := newHarness(t)
	// 'audiobook' is the destination library's format: h.book puts Driftwood in
	// 'Books' (ebook) and makes 'Other' an audiobook library.
	b := h.book(t, "audiobook")
	uid, token := h.user(t, "manager", "read")
	// can_manage on BOTH, which the list query requires on each side.
	h.grant(t, uid, b.SrcLib, true)
	h.grant(t, uid, b.DstLib, true)

	left, right := h.spanningPair(t, b)
	h.exec(t, `INSERT INTO grouping_reconciliations (left_id, right_id, proposed, confidence)
	           VALUES ($1, $2, 'variant', 0.9)`, left, right)

	q := h.queue(t, token)
	if len(q.Pairs) != 1 {
		t.Fatalf("queue holds %d pairs, want 1: %+v", len(q.Pairs), q.Pairs)
	}
	p := q.Pairs[0]

	for _, side := range []struct {
		name string
		got  reviewSide
	}{{"left", p.Left}, {"right", p.Right}} {
		if side.got.LibraryID == "" || side.got.LibraryName == "" {
			t.Errorf("%s side = %+v, want a library id and name — without them the card cannot say which scan would clear it",
				side.name, side.got)
		}
	}

	// The two sides are in different libraries, so the two names must differ.
	// Equal names would be the join reading one edition twice.
	if p.Left.LibraryName == p.Right.LibraryName {
		t.Errorf("both sides name %q; the pair spans Books and Other", p.Left.LibraryName)
	}
	names := map[string]bool{p.Left.LibraryName: true, p.Right.LibraryName: true}
	if !names["Books"] || !names["Other"] {
		t.Errorf("libraries named %v, want Books and Other", names)
	}
	// And the id belongs to the same side as the name.
	byName := map[string]string{p.Left.LibraryName: p.Left.LibraryID, p.Right.LibraryName: p.Right.LibraryID}
	if byName["Books"] != db.UUIDString(b.SrcLib) || byName["Other"] != db.UUIDString(b.DstLib) {
		t.Errorf("ids = %+v, want Books %s and Other %s",
			byName, db.UUIDString(b.SrcLib), db.UUIDString(b.DstLib))
	}
}
