package enrich

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/providers"
)

// Taking a match back, end to end and against real SQL.
//
// An owned audiobook matched, before the translation rule, to Hardcover's
// Japanese volume, wearing its
// title and its katakana series, and unreachable by every later fix because
// planOwned skips a work that already carries a provider id.
//
// The point of the test is the REPAIR, and writing it is what corrected my
// account of it. I expected one pass — detach, re-plan, done — and for this
// book that is wrong: planOwned pairs on the title, and the work still wears
// the Japanese one, so the same pass has nothing to pair. What the detach
// actually buys is that the next SCAN can finally write the folder's name,
// and the lookup after that matches. Detach → scan → lookup, all three
// already scheduled: automatic, but not immediate.
//
// One pass IS the outcome when the wrong match never took the title, which is
// its own test below. Both are pinned here rather than as unit tests because
// the repair is three statements and a re-plan across four tables.

// matched links a work to a provider record exactly as the pass does: the id in
// work_identifiers at the provider's own scheme, and the provider's stamp on the
// fields it wrote.
func (l *lib) matched(work pgtype.UUID, externalID string, fields ...string) {
	l.t.Helper()
	l.Exec(`INSERT INTO work_identifiers (work_id, scheme, value) VALUES ($1, 'hardcover', $2)`,
		work, externalID)
	for _, f := range fields {
		l.Exec(`INSERT INTO field_provenance (entity_kind, entity_id, field_name, source_kind, source_ref)
		        VALUES ('work', $1, $2, 'provider', 'hardcover')`, work, f)
	}
}

func (l *lib) title(work pgtype.UUID) string {
	l.t.Helper()
	var s string
	if err := l.pool.QueryRow(context.Background(),
		`SELECT title FROM works WHERE id = $1`, work).Scan(&s); err != nil {
		l.t.Fatalf("read title: %v", err)
	}
	return s
}

func (l *lib) providerID(work pgtype.UUID) string {
	l.t.Helper()
	var s string
	if err := l.pool.QueryRow(context.Background(),
		`SELECT COALESCE((SELECT value FROM work_identifiers
		   WHERE work_id = $1 AND scheme = 'hardcover' LIMIT 1), '')`, work).Scan(&s); err != nil {
		l.t.Fatalf("read provider id: %v", err)
	}
	return s
}

func jp(id, title string) providers.CatalogueBook {
	return providers.CatalogueBook{
		Provider: "hardcover", ID: id, Title: title, Readers: 90, Languages: []string{"ja"},
	}
}

func en(id, title string, readers int) providers.CatalogueBook {
	return providers.CatalogueBook{
		Provider: "hardcover", ID: id, Title: title, Readers: readers, Languages: []string{"en"},
	}
}

func TestAMatchTheRulesWouldRefuseIsTakenBackAndTheTitleUnstuckPostgres(t *testing.T) {
	l := newLib(t)
	work := l.work("下 - The Time Machine", "H. G. Wells", "")
	// Matched last week to the Japanese volume, which wrote the title it wears.
	l.matched(work, "jp-1", "title", "series")

	svc := &Service{Pool: l.pool, Q: dbq.New(l.pool)}
	owned := []dbq.ListOwnedWorksByAuthorRow{
		{WorkID: work, Title: "下 - The Time Machine", ProviderID: "jp-1"},
	}
	books := []providers.CatalogueBook{jp("jp-1", "下 - The Time Machine"), en("en-1", "The Time Machine", 50000)}

	var rep CatalogueReport
	svc.reverify(context.Background(), owned, books, &rep)

	if rep.Detached != 1 {
		t.Fatalf("detached = %d, want 1 — the matched record is Japanese and the translation rule "+
			"refuses it, so the match must not survive", rep.Detached)
	}
	if got := l.providerID(work); got != "" {
		t.Errorf("provider id = %q, want empty — the link is what planOwned skips on", got)
	}
	if owned[0].ProviderID != "" {
		t.Error("the row still claims to be linked, so the plan below would skip it and " +
			"the pass would do this work for nothing")
	}
	// The stamp is gone, so a value may be written over the wrong title again.
	if n := l.Count(`SELECT count(*) FROM field_provenance
	                 WHERE entity_kind = 'work' AND entity_id = $1 AND source_kind = 'provider'`, work); n != 0 {
		t.Errorf("%d provider stamps remain — the title could not be corrected by anything "+
			"while they stand", n)
	}

	// AND HERE IS THE HANDOFF, which this test got wrong the first time and is
	// the more interesting half.
	//
	// The freed work is NOT re-matched in this pass, and cannot be: planOwned
	// pairs on the title, and the work still WEARS the Japanese one the
	// adoption wrote. Detaching releases the link, not the value.
	if plan := planOwned(books, owned); len(plan) != 0 {
		t.Errorf("plan = %v, want nothing — the work still wears 下 - The Time Machine, "+
			"so there is no title for the English record to pair with", plan)
	}
	// What the detach actually bought is THIS: the next scan can now write the
	// folder's name over the wrong title, because no provider stamp outranks
	// `filetag` any more. Before the detach this statement reported 0 rows and
	// the book was stuck forever — it is the exact lock the issue is about.
	rows, err := dbq.New(l.pool).RefreshWorkTitleIfUnlocked(context.Background(),
		dbq.RefreshWorkTitleIfUnlockedParams{
			WorkID: work, Title: "The Time Machine", SortTitle: "the time machine"})
	if err != nil || rows != 1 {
		t.Fatalf("the scan still cannot rewrite the title: %d rows, %v — this is the "+
			"permanence the detach exists to break", rows, err)
	}
	if got := l.title(work); got != "The Time Machine" {
		t.Fatalf("title = %q after the scan", got)
	}

	// And THEN the lookup matches it. Detach → scan → lookup, each of the three
	// already on a schedule: automatic, but not one pass.
	owned[0].Title = l.title(work)
	if plan := planOwned(books, owned); len(plan) != 1 || plan["en-1"] != work {
		t.Errorf("plan = %v, want the English record matched to the freed work", plan)
	}
}

// ONE PASS, where the title survived. When the wrong match never overwrote the
// title — it lost the field to a lock, or wrote only a series and a blurb — the
// repair completes inside a single lookup: reverify runs before planOwned, so
// the work it frees is re-planned immediately with nobody waiting for a scan.
func TestAFreedWorkWhoseTitleIsStillRightIsRematchedInTheSamePassPostgres(t *testing.T) {
	l := newLib(t)
	work := l.work("The Time Machine", "H. G. Wells", "")
	l.matched(work, "jp-1", "series")

	svc := &Service{Pool: l.pool, Q: dbq.New(l.pool)}
	owned := []dbq.ListOwnedWorksByAuthorRow{
		{WorkID: work, Title: "The Time Machine", ProviderID: "jp-1"},
	}
	books := []providers.CatalogueBook{jp("jp-1", "下 - The Time Machine"), en("en-2", "The Time Machine", 50000)}

	var rep CatalogueReport
	svc.reverify(context.Background(), owned, books, &rep)
	if rep.Detached != 1 {
		t.Fatalf("detached = %d, want 1", rep.Detached)
	}
	if plan := planOwned(books, owned); len(plan) != 1 || plan["en-2"] != work {
		t.Errorf("plan = %v, want the English record matched in the same pass — this is "+
			"why reverify runs BEFORE planOwned rather than after it", plan)
	}
}

// FALSIFIER: a match the rules would still make is left ALONE. A
// pass that re-checks everything and detaches indiscriminately would unmatch
// the whole shelf on the next run.
func TestAGoodMatchIsNotTakenBackPostgres(t *testing.T) {
	l := newLib(t)
	work := l.work("The Time Machine", "H. G. Wells", "")
	l.matched(work, "en-1", "title", "description")

	svc := &Service{Pool: l.pool, Q: dbq.New(l.pool)}
	owned := []dbq.ListOwnedWorksByAuthorRow{{WorkID: work, Title: "The Time Machine", ProviderID: "en-1"}}

	var rep CatalogueReport
	svc.reverify(context.Background(), owned, []providers.CatalogueBook{en("en-1", "The Time Machine", 50000)}, &rep)

	if rep.Detached != 0 {
		t.Errorf("detached = %d, want 0 — an in-language match is exactly right", rep.Detached)
	}
	if got := l.providerID(work); got != "en-1" {
		t.Errorf("provider id = %q, want en-1 still linked", got)
	}
	if n := l.Count(`SELECT count(*) FROM field_provenance
	                 WHERE entity_kind = 'work' AND entity_id = $1`, work); n != 2 {
		t.Errorf("%d stamps, want the 2 it had — a good match keeps its provenance", n)
	}
}

// ABSENCE IS NOT EVIDENCE, twice over. Neither a record stating no language nor
// a record missing from the bibliography is grounds for unmatching a book.
//
// The first matters most in practice: the overwhelming majority of Hardcover
// records say nothing about language, so a rule that read silence as "not
// English" would detach nearly the whole shelf on the first run.
func TestAnUnverifiableMatchIsLeftAlonePostgres(t *testing.T) {
	for _, tc := range []struct {
		name  string
		books []providers.CatalogueBook
	}{
		{"the record states no language", []providers.CatalogueBook{
			{Provider: "hardcover", ID: "x-1", Title: "The Time Machine", Readers: 900},
		}},
		{"the record is not in the bibliography at all", []providers.CatalogueBook{
			en("someone-else", "A Different Book", 10),
		}},
		{"the bibliography came back empty", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := newLib(t)
			work := l.work("The Time Machine", "H. G. Wells", "")
			l.matched(work, "x-1", "title")

			svc := &Service{Pool: l.pool, Q: dbq.New(l.pool)}
			owned := []dbq.ListOwnedWorksByAuthorRow{{WorkID: work, Title: "The Time Machine", ProviderID: "x-1"}}

			var rep CatalogueReport
			svc.reverify(context.Background(), owned, tc.books, &rep)

			if rep.Detached != 0 {
				t.Errorf("detached = %d, want 0 — unknown is not wrong", rep.Detached)
			}
			if got := l.providerID(work); got != "x-1" {
				t.Errorf("provider id = %q, want x-1 — the match was not verifiable, not refuted", got)
			}
		})
	}
}

// A LOCKED FIELD IS A PERSON'S DECISION and survives the detach. They may have
// corrected the title by hand on a book that was also wrongly matched; taking
// the match back must not quietly reopen their answer to the next provider.
func TestADetachLeavesALockedFieldStampedPostgres(t *testing.T) {
	l := newLib(t)
	work := l.work("下 - The Time Machine", "H. G. Wells", "")
	l.matched(work, "jp-1", "series")
	l.Exec(`INSERT INTO field_provenance (entity_kind, entity_id, field_name, source_kind, source_ref, locked)
	        VALUES ('work', $1, 'title', 'provider', 'hardcover', true)`, work)

	svc := &Service{Pool: l.pool, Q: dbq.New(l.pool)}
	owned := []dbq.ListOwnedWorksByAuthorRow{{WorkID: work, ProviderID: "jp-1"}}

	var rep CatalogueReport
	svc.reverify(context.Background(), owned, []providers.CatalogueBook{jp("jp-1", "下 - The Time Machine")}, &rep)

	if rep.Detached != 1 {
		t.Fatalf("detached = %d, want 1", rep.Detached)
	}
	if n := l.Count(`SELECT count(*) FROM field_provenance
	                 WHERE entity_kind = 'work' AND entity_id = $1 AND field_name = 'title' AND locked`, work); n != 1 {
		t.Error("the locked title stamp was dropped — a person's correction must outlive " +
			"the match it was made against")
	}
	if n := l.Count(`SELECT count(*) FROM field_provenance
	                 WHERE entity_kind = 'work' AND entity_id = $1 AND field_name = 'series'`, work); n != 0 {
		t.Error("the unlocked series stamp survived, so nothing could correct the series")
	}
}

// Another provider's work is not this provider's to undo. Detaching from
// Hardcover must leave an Audible-sourced blurb exactly as it was.
func TestADetachLeavesAnotherProvidersStampsAlonePostgres(t *testing.T) {
	l := newLib(t)
	work := l.work("下 - The Time Machine", "H. G. Wells", "")
	l.matched(work, "jp-1", "title")
	l.Exec(`INSERT INTO field_provenance (entity_kind, entity_id, field_name, source_kind, source_ref)
	        VALUES ('work', $1, 'description', 'provider', 'audnexus')`, work)
	l.Exec(`INSERT INTO work_identifiers (work_id, scheme, value) VALUES ($1, 'asin', 'B0FAKE0022')`, work)

	svc := &Service{Pool: l.pool, Q: dbq.New(l.pool)}
	owned := []dbq.ListOwnedWorksByAuthorRow{{WorkID: work, ProviderID: "jp-1"}}

	var rep CatalogueReport
	svc.reverify(context.Background(), owned, []providers.CatalogueBook{jp("jp-1", "下 - The Time Machine")}, &rep)

	if rep.Detached != 1 {
		t.Fatalf("detached = %d, want 1", rep.Detached)
	}
	if n := l.Count(`SELECT count(*) FROM field_provenance
	                 WHERE entity_kind = 'work' AND entity_id = $1 AND source_ref = 'audnexus'`, work); n != 1 {
		t.Error("another provider's stamp was dropped by a Hardcover detach")
	}
	// The ASIN is an edition identifier claim, not the Hardcover link.
	if n := l.Count(`SELECT count(*) FROM work_identifiers
	                 WHERE work_id = $1 AND scheme = 'asin'`, work); n != 1 {
		t.Error("an unrelated identifier was deleted — only the provider's own scheme is the link")
	}
}
