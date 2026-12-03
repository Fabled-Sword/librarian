package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/enrich"
)

// Taking a provider match back from the book page.
//
// Until this existed an adoption was the only decision in the system with no
// reverse: the lookup skips a work that already holds a provider id, and the
// provider's provenance outranks the folder name the next scan would write, so
// a book matched to the wrong record wore its title through a deploy, two full
// rescans and a lookup. A real The Time Machine audiobook is the case.
//
// The bibliography pass now re-checks its own matches (see enrich.reverify),
// but that can only apply rules it knows: it catches a translation because
// that rule is written down, and cannot catch "this is the wrong book". A
// person can. These tests pin the control they use, and its ACL.

// matched links the work to a provider record the way an adoption does — the id
// at the provider's own scheme, plus the provider's stamp on what it wrote.
func (h *harness) matched(t *testing.T, b detailsBook, externalID string) {
	t.Helper()
	h.exec(t, `INSERT INTO work_identifiers (work_id, scheme, value) VALUES ($1, 'hardcover', $2)`,
		b.work, externalID)
	h.exec(t, `INSERT INTO field_provenance (entity_kind, entity_id, field_name, source_kind, source_ref)
	           VALUES ('work', $1, 'title', 'provider', 'hardcover')`, b.work)
	h.exec(t, `INSERT INTO field_provenance (entity_kind, entity_id, field_name, source_kind, source_ref)
	           VALUES ('work', $1, 'series', 'provider', 'hardcover')`, b.work)
}

func (h *harness) links(t *testing.T, b detailsBook) int {
	t.Helper()
	var n int
	if err := h.pool.QueryRow(context.Background(),
		`SELECT count(*) FROM work_identifiers WHERE work_id = $1 AND scheme = 'hardcover'`,
		b.work).Scan(&n); err != nil {
		t.Fatalf("count links: %v", err)
	}
	return n
}

func (h *harness) stamps(t *testing.T, b detailsBook) int {
	t.Helper()
	var n int
	if err := h.pool.QueryRow(context.Background(),
		`SELECT count(*) FROM field_provenance
		 WHERE entity_kind = 'work' AND entity_id = $1 AND source_ref = 'hardcover'`,
		b.work).Scan(&n); err != nil {
		t.Fatalf("count stamps: %v", err)
	}
	return n
}

func TestAManagerTakesAProviderMatchBackOffABookPostgres(t *testing.T) {
	h := newHarness(t)
	b := h.detailsBook(t)
	h.matched(t, b, "jp-take-back")
	uid, token := h.user(t, "manager", "full")
	h.grant(t, uid, b.lib, true)
	path := "/books/" + db.UUIDString(b.edition) + "/match"

	// The read says a match exists, which is what offers the control at all.
	// Deliberately not inferred from `sources`: an adoption that found every
	// field locked stamps nothing and would read as unmatched.
	if before := h.readDetails(t, token, b); before.MatchedTo != "hardcover" {
		t.Fatalf("matched_to = %q, want hardcover — with nothing saying the book holds a "+
			"match there is no control to press", before.MatchedTo)
	}

	if rec := h.send(t, http.MethodDelete, path, token, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("detach: %d %s", rec.Code, rec.Body.String())
	}

	if n := h.links(t, b); n != 0 {
		t.Errorf("%d links remain — the link is what the lookup skips on, so the book is "+
			"still unreachable by a re-match", n)
	}
	if n := h.stamps(t, b); n != 0 {
		t.Errorf("%d provider stamps remain — nothing could write a better title while they stand", n)
	}
	if after := h.readDetails(t, token, b); after.MatchedTo != "" {
		t.Errorf("matched_to = %q after taking it back", after.MatchedTo)
	}

	// NOT A DELETE. The book, its files and its title are all still here —
	// the title until something better arrives, which is the design: the
	// re-match writes it, or the next scan writes the folder's name.
	if after := h.readDetails(t, token, b); after.Title != "Tanar of Pellucidar" {
		t.Errorf("title = %q, want the value left standing", after.Title)
	}

	// Twice is not an error worth a different answer, but it is not a success
	// either: there is nothing left to take back.
	if rec := h.send(t, http.MethodDelete, path, token, nil); rec.Code != http.StatusNotFound {
		t.Errorf("second detach: %d, want 404 — nothing was matched", rec.Code)
	}
}

// A LOCKED FIELD IS A PERSON'S DECISION and survives the take-back. Someone may
// have corrected the title by hand on a book that was also wrongly matched;
// releasing the match must not quietly reopen their answer to the next provider.
func TestTakingAMatchBackLeavesALockedFieldAlonePostgres(t *testing.T) {
	h := newHarness(t)
	b := h.detailsBook(t)
	h.matched(t, b, "jp-locked")
	h.exec(t, `UPDATE field_provenance SET locked = true
	           WHERE entity_kind = 'work' AND entity_id = $1 AND field_name = 'title'`, b.work)
	uid, token := h.user(t, "manager", "full")
	h.grant(t, uid, b.lib, true)

	rec := h.send(t, http.MethodDelete, "/books/"+db.UUIDString(b.edition)+"/match", token, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("detach: %d %s", rec.Code, rec.Body.String())
	}
	if n := h.links(t, b); n != 0 {
		t.Error("the link survived, so a locked field blocked the whole take-back")
	}
	after := h.readDetails(t, token, b)
	if src := after.Sources["title"]; src.Source != "provider" || !src.Locked {
		t.Errorf("title reads as %+v, want the locked provider stamp kept — a person's "+
			"correction must outlive the match it was made against", src)
	}
	if src := after.Sources["series"]; src.Locked || src.Source == "provider" {
		t.Errorf("series reads as %+v, want the unlocked stamp dropped", src)
	}
	// And the read no longer claims a match, though a provider stamp remains:
	// the two are different facts, which is why the server reads the link.
	if after.MatchedTo != "" {
		t.Errorf("matched_to = %q, want empty — a locked stamp is not a match", after.MatchedTo)
	}
}

// THE ACL. A title and a series are one row every user of the library
// then sees, so releasing them is an edit to shared data and wants can_manage —
// the same bar the cover write has.
func TestTakingAMatchBackNeedsTheManageRightPostgres(t *testing.T) {
	h := newHarness(t)
	b := h.detailsBook(t)
	h.matched(t, b, "jp-acl")
	path := "/books/" + db.UUIDString(b.edition) + "/match"

	reader, readerToken := h.user(t, "reader", "full")
	h.grant(t, reader, b.lib, false)
	_, strangerToken := h.user(t, "stranger", "full")

	for _, tc := range []struct{ who, token string }{
		{"a reader who cannot manage the library", readerToken},
		{"someone with no access to the library at all", strangerToken},
	} {
		if rec := h.send(t, http.MethodDelete, path, tc.token, nil); rec.Code != http.StatusNotFound {
			t.Errorf("%s got %d, want 404 — three refusals wear one answer, so a caller "+
				"cannot map the library by reading error messages", tc.who, rec.Code)
		}
	}
	if n := h.links(t, b); n != 1 {
		t.Errorf("%d links — a refused take-back changed the shelf anyway", n)
	}

	// The reader is still TOLD the book holds a match. Hiding it would make a
	// wrong title look like nobody's doing, which is the whole complaint; they
	// simply get no button, because can_edit is what the page gates it on.
	got := h.readDetails(t, readerToken, b)
	if got.MatchedTo != "hardcover" {
		t.Errorf("matched_to = %q for a reader, want hardcover", got.MatchedTo)
	}
	if got.CanEdit {
		t.Error("a reader who cannot manage the library was offered the edit dialog")
	}
}

// A book nothing ever matched has nothing to release, and says so rather than
// reporting a success that did nothing.
func TestTakingBackAMatchThatWasNeverMadePostgres(t *testing.T) {
	h := newHarness(t)
	b := h.detailsBook(t)
	uid, token := h.user(t, "manager", "full")
	h.grant(t, uid, b.lib, true)

	if before := h.readDetails(t, token, b); before.MatchedTo != "" {
		t.Errorf("matched_to = %q on a book nothing matched", before.MatchedTo)
	}
	rec := h.send(t, http.MethodDelete, "/books/"+db.UUIDString(b.edition)+"/match", token, nil)
	if rec.Code != http.StatusNotFound {
		t.Errorf("detach: %d, want 404", rec.Code)
	}
}

// Another provider's work is not this provider's to undo, and an ASIN is an
// edition identifier claim rather than the Hardcover link.
func TestTakingAMatchBackLeavesAnotherProvidersWorkAlonePostgres(t *testing.T) {
	h := newHarness(t)
	b := h.detailsBook(t)
	h.matched(t, b, "jp-other-provider")
	h.exec(t, `INSERT INTO field_provenance (entity_kind, entity_id, field_name, source_kind, source_ref)
	           VALUES ('work', $1, 'description', 'provider', 'audnexus')`, b.work)
	h.exec(t, `INSERT INTO work_identifiers (work_id, scheme, value) VALUES ($1, 'asin', 'B0FAKE0022-4137')`, b.work)
	uid, token := h.user(t, "manager", "full")
	h.grant(t, uid, b.lib, true)

	rec := h.send(t, http.MethodDelete, "/books/"+db.UUIDString(b.edition)+"/match", token, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("detach: %d %s", rec.Code, rec.Body.String())
	}
	ctx := context.Background()
	var stamps, ids int
	if err := h.pool.QueryRow(ctx, `SELECT count(*) FROM field_provenance
	    WHERE entity_kind = 'work' AND entity_id = $1 AND source_ref = 'audnexus'`, b.work).Scan(&stamps); err != nil {
		t.Fatal(err)
	}
	if stamps != 1 {
		t.Error("another provider's stamp was dropped by a Hardcover take-back")
	}
	if err := h.pool.QueryRow(ctx, `SELECT count(*) FROM work_identifiers
	    WHERE work_id = $1 AND scheme = 'asin'`, b.work).Scan(&ids); err != nil {
		t.Fatal(err)
	}
	if ids != 1 {
		t.Error("an unrelated identifier was deleted — only the provider's own scheme is the link")
	}
}

// LOOK IT UP AGAIN and READ IT AGAIN FROM ITS OWN FILES, from the book page.
// What each decides is enrich's and is pinned there against a real database;
// these pin who may press them. The title and series they write are one row
// every reader of the library sees, so both want can_manage — the same gate as
// the detach and the cover. A manager's press reaches the book pressed (and,
// for a re-read, names who pressed it, for the Hardcover clear's own ACL). A
// reader and a stranger both get 404, the answer a book that is not there
// gets, so a caller cannot map the library by reading errors; and nothing is
// attempted for them.
func TestOnlyAManagerHasABookLookedUpOrReadAgainPostgres(t *testing.T) {
	for _, route := range []string{"match", "reread"} {
		for _, tc := range []struct {
			who            string
			grant, manages bool
			want           int
		}{
			{"a manager", true, true, http.StatusOK},
			{"a reader", true, false, http.StatusNotFound},
			{"a stranger to the library", false, false, http.StatusNotFound},
		} {
			t.Run(route+"/"+tc.who, func(t *testing.T) {
				h := newHarness(t)
				b := h.detailsBook(t)
				uid, token := h.user(t, "caller", "full")
				if tc.grant {
					h.grant(t, uid, b.lib, tc.manages)
				}
				h.lookups.rematch = enrich.Rematch{Outcome: enrich.RematchMatched, Title: "The Monster Men"}

				rec := h.send(t, http.MethodPost, "/books/"+db.UUIDString(b.edition)+"/"+route, token, nil)
				if rec.Code != tc.want {
					t.Fatalf("status = %d, want %d: %s", rec.Code, tc.want, rec.Body.String())
				}

				asked, by := h.lookups.rematched, []pgtype.UUID(nil)
				if route == "reread" {
					asked, by = h.lookups.reread, h.lookups.rereadBy
				}
				if tc.want != http.StatusOK {
					if len(asked) != 0 {
						t.Errorf("ran for %s: %v", tc.who, asked)
					}
					return
				}
				if len(asked) != 1 || asked[0] != b.edition {
					t.Fatalf("asked for %v, want exactly this book's edition", asked)
				}
				if route == "reread" && (len(by) != 1 || by[0] != uid) {
					t.Errorf("read again by %v, want the person who pressed it", by)
				}
				var out enrich.Rematch
				if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.Outcome != enrich.RematchMatched {
					t.Errorf("reply = %+v, %v; want the outcome reported", out, err)
				}
			})
		}
	}
}

// A book whose files name nobody is refused with a sentence, and not as a
// failure of the server's.
func TestACopyWhoseFilesNameNobodyIsRefusedPlainlyPostgres(t *testing.T) {
	h := newHarness(t)
	b := h.detailsBook(t)
	uid, token := h.user(t, "reread-nobody", "full")
	h.grant(t, uid, b.lib, true)
	h.lookups.rereadErr = enrich.ErrNothingToReadFrom

	rec := h.send(t, http.MethodPost, "/books/"+db.UUIDString(b.edition)+"/reread", token, nil)

	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "Nothing was changed") {
		t.Fatalf("status = %d %s, want 409 saying nothing changed", rec.Code, rec.Body.String())
	}
}
