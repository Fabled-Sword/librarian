package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbtest"
	"github.com/Fabled-Sword/librarian/internal/grouping"
)

// The merge endpoint's GATE and its answer, through the real middleware.
//
// The access question for this route is unusual and worth stating: there is no
// library to scope to. `people` is catalogue data, shared by every account, and
// a merge DELETES a row all of them read — so the only honest gate is the one
// that means "this instance is yours", and what has to be proved here is that a
// manager cannot reach it. A manage grant is the right to curate a library's
// books, not to decide who two catalogue rows are.

// mergeable is one author held twice: two people
// rows, a credit on the second, and no shared name word to bridge them.
//
// NAMES TAKE A SUFFIX, and it is not cosmetic. newHarness truncates `users` and
// `libraries`, not `people` — so rows survive between tests in this package, and
// `person_aliases` is unique on sort_name ACROSS EVERYONE. Two tests merging the
// same pair of names means the second one's alias is claimed already, and it
// would be measuring that instead of what it set out to.
func (h *harness) mergeable(t *testing.T, suffix string) (keep, retire pgtype.UUID) {
	t.Helper()
	ctx := context.Background()
	one := dbtest.On(t, h.pool).One
	keep = one(`INSERT INTO people (name, sort_name) VALUES ($1, $2) RETURNING id`,
		"Mark Twain "+suffix, "twainmark"+suffix)
	retire = one(`INSERT INTO people (name, sort_name) VALUES ($1, $2) RETURNING id`,
		"Samuel L. Clemens "+suffix, "clemenssamuell"+suffix)
	work := one(`INSERT INTO works (title, sort_title) VALUES ($1, $1) RETURNING id`,
		"The Innocents Abroad "+suffix)
	if _, err := h.pool.Exec(ctx,
		`INSERT INTO work_contributors (work_id, person_id, role, ordinal)
		 VALUES ($1, $2, 'author', 0)`, work, retire); err != nil {
		t.Fatalf("credit: %v", err)
	}
	return keep, retire
}

func (h *harness) mergePeople(t *testing.T, token string, keep, retire pgtype.UUID, name string) *httptest.ResponseRecorder {
	t.Helper()
	body, _ := json.Marshal(mergePersonRequest{Retire: db.UUIDString(retire), Name: name})
	req := httptest.NewRequest(http.MethodPost,
		"/authors/"+db.UUIDString(keep)+"/merge", strings.NewReader(string(body)))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	return rec
}

func TestMergingPeopleIsAdminOnlyPostgres(t *testing.T) {
	h := newHarness(t)
	keep, retire := h.mergeable(t, "gate")

	// A manager of a library, which is the right every other catalogue write
	// accepts — and is not enough here.
	uid, manager := h.user(t, "curator", "full")
	var lib pgtype.UUID
	if err := h.pool.QueryRow(context.Background(),
		`INSERT INTO libraries (name, format) VALUES ('Books', 'ebook') RETURNING id`).Scan(&lib); err != nil {
		t.Fatalf("library: %v", err)
	}
	h.grant(t, uid, lib, true)

	if rec := h.mergePeople(t, manager, keep, retire, ""); rec.Code != http.StatusForbidden {
		t.Errorf("status = %d for a library manager, want 403 — a merge is not a library right", rec.Code)
	}

	// THE CONTROL, and the reason the refusal above means anything: the same
	// request from an admin goes through, so the 403 came from the gate rather
	// than from the body or the ids.
	_, owner := h.adminFull(t, "owner")
	if rec := h.mergePeople(t, owner, keep, retire, ""); rec.Code != http.StatusOK {
		t.Errorf("status = %d for an admin, want 200: %s", rec.Code, rec.Body.String())
	}
}

// The endpoint's whole contract in one request: the retired row is gone, its
// credit is on the survivor, the survivor carries the chosen name, and the
// RESPONSE names the aliases — which is the only way a caller can see that the
// duplicate will not simply come back.
func TestMergingPeopleAnswersWithTheAliasesPostgres(t *testing.T) {
	h := newHarness(t)
	keep, retire := h.mergeable(t, "answer")

	_, token := h.adminFull(t, "owner")

	rec := h.mergePeople(t, token, keep, retire, "Mark Twain answer")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Aliases    []string `json:"aliases"`
		Unrecorded []string `json:"unrecorded"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(out.Aliases) != 1 || out.Aliases[0] != "Samuel L. Clemens answer" {
		t.Errorf("aliases = %v, want the retired spelling", out.Aliases)
	}
	if len(out.Unrecorded) != 0 {
		t.Errorf("unrecorded = %v, want nothing on an ordinary merge", out.Unrecorded)
	}

	ctx := context.Background()
	var gone bool
	if err := h.pool.QueryRow(ctx,
		`SELECT NOT EXISTS (SELECT 1 FROM people WHERE id = $1)`, retire).Scan(&gone); err != nil {
		t.Fatalf("check the retired row: %v", err)
	}
	if !gone {
		t.Error("the retired row still exists")
	}
	var credited int
	if err := h.pool.QueryRow(ctx,
		`SELECT count(*) FROM work_contributors WHERE person_id = $1`, keep).Scan(&credited); err != nil {
		t.Fatalf("count credits: %v", err)
	}
	if credited != 1 {
		t.Errorf("the survivor holds %d credits, want the retired row's one", credited)
	}

	// SORT_NAME REPAIRED, not inherited: the survivor is found by a key derived
	// from the name the merge was given.
	var sortName string
	if err := h.pool.QueryRow(ctx, `SELECT sort_name FROM people WHERE id = $1`, keep).
		Scan(&sortName); err != nil {
		t.Fatalf("read survivor: %v", err)
	}
	if sortName == "twainmarkanswer" {
		t.Error("sort_name was left as it was, so the merge cannot repair a bad one")
	}
}

// A body naming the survivor as the row to retire is a 400, not a 500 and not a
// deleted author. The guard lives in internal/people; this pins that the route
// reports it as the caller's mistake.
func TestMergingAPersonIntoThemselvesIsRefusedPostgres(t *testing.T) {
	h := newHarness(t)
	keep, _ := h.mergeable(t, "self")

	_, token := h.adminFull(t, "owner")

	if rec := h.mergePeople(t, token, keep, keep, ""); rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", rec.Code)
	}
	var still bool
	if err := h.pool.QueryRow(context.Background(),
		`SELECT EXISTS (SELECT 1 FROM people WHERE id = $1)`, keep).Scan(&still); err != nil {
		t.Fatalf("check: %v", err)
	}
	if !still {
		t.Error("the refused merge deleted the author anyway")
	}
}

// A SPELLING A THIRD AUTHOR ALREADY ANSWERS TO. person_aliases is unique on
// sort_name across everyone — deliberately, so that a lookup by an alias is
// never ambiguous — which means the retired spelling sometimes cannot be
// recorded at all.
//
// The merge still lands, because it is what a person asked for and the third
// row is not visible from the page they asked from. What must NOT happen is
// silence: the alias is the half that stops the next provider import rebuilding
// the duplicate, so a merge that lost it looks exactly like one that worked and
// comes apart later. The endpoint names it.
//
// Two tests merging the same two names, the second one's alias claimed by the
// first, reach this — a case nobody had designed for.
func TestAnAliasAnotherAuthorAlreadyHoldsIsReportedPostgres(t *testing.T) {
	h := newHarness(t)
	keep, retire := h.mergeable(t, "third")
	_, token := h.adminFull(t, "owner")

	// A third, unrelated author who happens to be found by the spelling this
	// merge is about to retire.
	var squatter pgtype.UUID
	if err := h.pool.QueryRow(context.Background(),
		`INSERT INTO people (name, sort_name) VALUES ('Someone Else', 'someoneelse') RETURNING id`).
		Scan(&squatter); err != nil {
		t.Fatalf("third author: %v", err)
	}
	// THE KEY IS DERIVED, not written by hand. person_aliases matches on
	// sort_name, and the merge fills it with grouping.NormalizePerson — so a
	// literal here only claims the spelling if I happen to guess that function's
	// output. Guessing looks like this: the insert succeeds, no conflict
	// occurs, and the test reports the opposite of what it is for.
	retiredName := "Samuel L. Clemens third"
	if _, err := h.pool.Exec(context.Background(),
		`INSERT INTO person_aliases (person_id, name, sort_name) VALUES ($1, $2, $3)`,
		squatter, retiredName, grouping.NormalizePerson(retiredName)); err != nil {
		t.Fatalf("claim the spelling: %v", err)
	}

	rec := h.mergePeople(t, token, keep, retire, "Mark Twain third")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 — the merge still lands: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Aliases    []string `json:"aliases"`
		Unrecorded []string `json:"unrecorded"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(out.Unrecorded) != 1 || out.Unrecorded[0] != retiredName {
		t.Errorf("unrecorded = %v, want the spelling that could not be kept", out.Unrecorded)
	}
	if len(out.Aliases) != 0 {
		t.Errorf("aliases = %v, want none — the only one was already taken", out.Aliases)
	}

	// AND THE MERGE REALLY HAPPENED, which is the half that makes the report a
	// report rather than an error message: the credit moved and the row is gone.
	var credited int
	if err := h.pool.QueryRow(context.Background(),
		`SELECT count(*) FROM work_contributors WHERE person_id = $1`, keep).Scan(&credited); err != nil {
		t.Fatalf("count credits: %v", err)
	}
	if credited != 1 {
		t.Errorf("the survivor holds %d credits, want 1 — the merge was reported, not refused", credited)
	}
}
