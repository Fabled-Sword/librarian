package ingest

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/grouping"
)

// ListCrossFormatCandidates is the whole of what a scan cannot see for itself,
// and every clause in it is load-bearing: the format inequality, the primary-
// work join at ordinal 0, the two keys — sort_title and an identifier, either
// one enough — the length floor that keeps a junk identifier from
// pairing anything, and three correlated subqueries, one aggregating authors
// and two picking a single ASIN and ISBN out by scheme. A fake would prove
// only that the Go calls the query, so this runs against real SQL.

// crossFixture is the two shelves: one audiobook library and one ebook library,
// which is the common layout (/media/audiobooks and
// /media/books, two libraries, two root folders, two separate scans).
type crossFixture struct {
	t         *testing.T
	l         *rewriteLib
	ebookLib  pgtype.UUID
	audioRoot pgtype.UUID
	ebookRoot pgtype.UUID
}

func newCrossFixture(t *testing.T) *crossFixture {
	t.Helper()
	l := newRewriteLib(t)
	f := &crossFixture{t: t, l: l, audioRoot: l.root}
	f.ebookLib = l.One(`INSERT INTO libraries (name, format) VALUES ('Books', 'ebook') RETURNING id`)
	f.ebookRoot = l.One(`INSERT INTO root_folders (library_id, path)
	                     VALUES ($1, '/media/books') RETURNING id`, f.ebookLib)
	return f
}

// shelve catalogues one book: a work with its normalised sort_title, an edition
// of the given format, the primary-work join, a grouping, and the author credit
// the query reads.
func (f *crossFixture) shelve(title, sortTitle, format, author string) book {
	f.t.Helper()
	lib := f.l.lib
	if format == "ebook" {
		lib = f.ebookLib
	}
	var b book
	b.work = f.l.One(`INSERT INTO works (title, sort_title) VALUES ($1, $2) RETURNING id`, title, sortTitle)
	b.edition = f.l.One(`INSERT INTO editions (library_id, format) VALUES ($1, $2) RETURNING id`, lib, format)
	f.l.Exec(`INSERT INTO edition_works (edition_id, work_id, ordinal) VALUES ($1, $2, 0)`, b.edition, b.work)
	b.grouping = f.l.One(`INSERT INTO book_groupings (edition_id, status, decided_by)
	                      VALUES ($1, 'confirmed', 'auto') RETURNING id`, b.edition)
	if author != "" {
		person := f.l.One(`INSERT INTO people (name, sort_name) VALUES ($1, $1) RETURNING id`, author)
		f.l.Exec(`INSERT INTO work_contributors (work_id, person_id, role) VALUES ($1, $2, 'author')`,
			b.work, person)
	}
	return b
}

// identify records an identifier the EDITION holds, at its own scheme — the
// second key. edition_identifiers and not work_identifiers, because
// that is where ingest puts what it read from a book's files; the other table
// holds only the provider links the catalogue pass writes.
//
// ONE EDITION PER VALUE, enforced by a unique index, and that is the shape of
// the real problem rather than an inconvenience: the audiobook and the ebook of
// one book can never both hold its ISBN, so the run's own side of the pair
// comes from what it read off disk (Identity.ISBN) and this is only ever the
// other format's stored row.
func (f *crossFixture) identify(b book, scheme, value string) {
	f.t.Helper()
	f.l.Exec(`INSERT INTO edition_identifiers (edition_id, scheme, value) VALUES ($1, $2, $3)`,
		b.edition, scheme, value)
}

func (f *crossFixture) candidates(format string, titles ...string) []dbq.ListCrossFormatCandidatesRow {
	f.t.Helper()
	return f.ask(format, titles, nil)
}

// candidatesByID asks with NO titles at all, which is the point: a pair the
// title key cannot see must still come back.
func (f *crossFixture) candidatesByID(format string, ids ...string) []dbq.ListCrossFormatCandidatesRow {
	f.t.Helper()
	return f.ask(format, nil, ids)
}

func (f *crossFixture) ask(format string, titles, ids []string) []dbq.ListCrossFormatCandidatesRow {
	f.t.Helper()
	if titles == nil {
		titles = []string{}
	}
	if ids == nil {
		ids = []string{}
	}
	rows, err := dbq.New(f.l.pool).ListCrossFormatCandidates(context.Background(),
		dbq.ListCrossFormatCandidatesParams{Format: format, SortTitles: titles, Identifiers: ids,
			GroupingIds: []pgtype.UUID{}})
	if err != nil {
		f.t.Fatalf("list cross-format candidates: %v", err)
	}
	return rows
}

// The Time Machine as an EPUB under
// /media/books and an audiobook under /media/audiobooks. An audiobook
// scan must be able to find the ebook, which its own walk never touches.
func TestAnAudiobookScanFindsTheEbookOfTheSameBookPostgres(t *testing.T) {
	f := newCrossFixture(t)
	ebook := f.shelve("The Time Machine", "the time machine", "ebook", "H. G. Wells")
	f.shelve("The Time Machine", "the time machine", "audiobook", "H. G. Wells")

	rows := f.candidates("audiobook", "the time machine")
	if len(rows) != 1 {
		t.Fatalf("got %d candidates, want the one ebook — an audiobook scan must not "+
			"see the audiobooks it just walked, and must see the ebook it did not", len(rows))
	}
	got := rows[0]
	if got.GroupingID != ebook.grouping {
		t.Errorf("candidate grouping = %x, want the ebook's %x", got.GroupingID.Bytes, ebook.grouping.Bytes)
	}
	if got.Format != "ebook" {
		t.Errorf("format = %q, want ebook", got.Format)
	}
	if len(got.Authors) != 1 || got.Authors[0] != "H. G. Wells" {
		t.Errorf("authors = %v, want [H. G. Wells] — the author is what decides whether "+
			"this links or asks", got.Authors)
	}
}

// And symmetrically, because either library may be scanned first and the link
// must not depend on the order.
func TestAnEbookScanFindsTheAudiobookPostgres(t *testing.T) {
	f := newCrossFixture(t)
	audio := f.shelve("The Time Machine", "the time machine", "audiobook", "H. G. Wells")
	f.shelve("The Time Machine", "the time machine", "ebook", "H. G. Wells")

	rows := f.candidates("ebook", "the time machine")
	if len(rows) != 1 || rows[0].GroupingID != audio.grouping {
		t.Fatalf("got %d candidates, want the one audiobook %x", len(rows), audio.grouping.Bytes)
	}
}

// FALSIFIER: the query must return NOTHING for a title this run did
// not produce. It is keyed on the titles the scan actually walked, and a query
// that ignored that would hand every scan the whole opposite shelf.
func TestAnUnrelatedTitleIsNotACandidatePostgres(t *testing.T) {
	f := newCrossFixture(t)
	f.shelve("The Monster Men", "the monster men", "ebook", "Edgar Rice Burroughs")

	if rows := f.candidates("audiobook", "the time machine"); len(rows) != 0 {
		t.Errorf("got %d candidates for a title nothing in this scan matched: %+v", len(rows), rows)
	}
}

// A work with several authors returns all of them, because the shared-author
// test asks whether ANY pair across the two sides agrees — a collaboration
// shelved under one of its authors is still the same book.
func TestEveryCreditedAuthorComesBackPostgres(t *testing.T) {
	f := newCrossFixture(t)
	b := f.shelve("The Conscript", "the conscript", "ebook", "Émile Erckmann")
	person := f.l.One(`INSERT INTO people (name, sort_name) VALUES ('Alexandre Chatrian', 'Chatrian, Alexandre') RETURNING id`)
	f.l.Exec(`INSERT INTO work_contributors (work_id, person_id, role) VALUES ($1, $2, 'author')`, b.work, person)
	// A narrator on the same work must NOT come back as an author.
	narrator := f.l.One(`INSERT INTO people (name, sort_name) VALUES ('Casey Moore', 'Moore, Casey') RETURNING id`)
	f.l.Exec(`INSERT INTO work_contributors (work_id, person_id, role) VALUES ($1, $2, 'narrator')`, b.work, narrator)

	rows := f.candidates("audiobook", "the conscript")
	if len(rows) != 1 {
		t.Fatalf("got %d candidates, want 1", len(rows))
	}
	if len(rows[0].Authors) != 2 {
		t.Fatalf("authors = %v, want both authors and no narrator", rows[0].Authors)
	}
	for _, a := range rows[0].Authors {
		if a == "Casey Moore" {
			t.Errorf("a narrator came back as an author: %v", rows[0].Authors)
		}
	}
}

// An authorless work still comes back — with an empty list rather than a NULL,
// which is what COALESCE is there for. It gets a review card instead of a link,
// and the pass must not crash scanning a book filed loose at the root.
func TestAnAuthorlessWorkComesBackWithAnEmptyListPostgres(t *testing.T) {
	f := newCrossFixture(t)
	f.shelve("Untitled", "untitled", "ebook", "")

	rows := f.candidates("audiobook", "untitled")
	if len(rows) != 1 {
		t.Fatalf("got %d candidates, want 1 — an authorless book is still a candidate", len(rows))
	}
	if rows[0].Authors == nil || len(rows[0].Authors) != 0 {
		t.Errorf("authors = %#v, want an empty list — a NULL here would be a scan that "+
			"panics on a book nobody is credited with", rows[0].Authors)
	}
}

// Only the PRIMARY work. An omnibus edition joins several works, and the one
// that answers for it is ordinal 0. Without that clause this query
// returns an edition once per work it contains.
func TestAnOmnibusAnswersWithItsPrimaryWorkOnlyPostgres(t *testing.T) {
	f := newCrossFixture(t)
	b := f.shelve("The Barsoom Trilogy", "barsoom trilogy", "ebook", "Edgar Rice Burroughs")
	second := f.l.One(`INSERT INTO works (title, sort_title) VALUES ('The Gods of Mars', 'gods of mars') RETURNING id`)
	f.l.Exec(`INSERT INTO edition_works (edition_id, work_id, ordinal) VALUES ($1, $2, 1)`, b.edition, second)

	if rows := f.candidates("audiobook", "barsoom trilogy"); len(rows) != 1 {
		t.Errorf("got %d rows for one omnibus edition: %+v", len(rows), rows)
	}
	if rows := f.candidates("audiobook", "gods of mars"); len(rows) != 0 {
		t.Errorf("a non-primary work of an omnibus answered as a candidate: %+v", rows)
	}
}

// A RESCAN MUST NOT GROW THE LEDGER. The open-pair unique index is partial —
// `WHERE resolved_at IS NULL` — so a resolved row does not conflict and
// ProposeReconciliation would insert a fresh one beside it. `same` can never
// hit that (the merge deletes the losing edition, so the pair stops existing);
// a variant link deletes nothing and both sides come back on every walk.
//
// Left unguarded this appended one resolved row per cross-format pair per full
// rescan, without bound.
func TestASecondScanOfALinkedPairWritesNothingNewPostgres(t *testing.T) {
	f := newCrossFixture(t)
	audio := f.shelve("The Time Machine", "the time machine", "audiobook", "H. G. Wells")
	ebook := f.shelve("The Time Machine", "the time machine", "ebook", "H. G. Wells")

	q := dbq.New(f.l.pool)
	in := &Ingester{Q: q, Applier: &Applier{Q: q}}
	link := grouping.Proposal{
		Relation: grouping.RelationVariant, Auto: true, Confidence: 1,
		Paired:  []string{`same normalised title "The Time Machine"`},
		Reasons: []string{"audiobook and ebook are different formats"},
	}
	left := Result{GroupingID: audio.grouping, EditionID: audio.edition, Dir: "H. G. Wells/The Time Machine"}
	right := Result{GroupingID: ebook.grouping, EditionID: ebook.edition, Dir: "H. G. Wells/The Time Machine"}

	if _, err := in.Reconcile(context.Background(), left, right, link); err != nil {
		t.Fatalf("first scan: %v", err)
	}
	// The link itself: one work now answers for both editions.
	if n := f.l.Count(`SELECT count(DISTINCT work_id) FROM edition_works
	                   WHERE edition_id IN ($1, $2) AND ordinal = 0`, audio.edition, ebook.edition); n != 1 {
		t.Fatalf("%d distinct primary works, want 1 — the editions were not linked", n)
	}
	rows := f.l.Count(`SELECT count(*) FROM grouping_reconciliations
	                   WHERE left_id IN ($1, $2) AND right_id IN ($1, $2)`, audio.grouping, ebook.grouping)
	if rows != 1 {
		t.Fatalf("%d ledger rows after one scan, want 1", rows)
	}

	// The next full rescan walks both directories again and proposes the same
	// pair. Nothing should change.
	for i := 0; i < 2; i++ {
		if _, err := in.Reconcile(context.Background(), left, right, link); err != nil {
			t.Fatalf("rescan %d: %v", i+1, err)
		}
	}
	if n := f.l.Count(`SELECT count(*) FROM grouping_reconciliations
	                   WHERE left_id IN ($1, $2) AND right_id IN ($1, $2)`, audio.grouping, ebook.grouping); n != rows {
		t.Errorf("ledger grew to %d rows over two rescans, want %d — a pair already "+
			"resolved into one work must not be proposed again", n, rows)
	}
}

// FALSIFIER: the guard keys on sharing a work, not on the relation.
// Two editions that are NOT yet one work must still be proposed — otherwise the
// guard would swallow the very pairs this pass exists to raise.
func TestAnUnlinkedPairIsStillProposedPostgres(t *testing.T) {
	f := newCrossFixture(t)
	audio := f.shelve("The Monster Men", "the monster men", "audiobook", "Edgar Rice Burroughs")
	ebook := f.shelve("The Monster Men", "the monster men", "ebook", "L. M. Montgomery")

	q := dbq.New(f.l.pool)
	in := &Ingester{Q: q, Applier: &Applier{Q: q}}
	// Different authors, so this is the card rather than the link.
	ask := grouping.Proposal{
		Relation: grouping.RelationVariant, Confidence: 0.4,
		Paired:  []string{`same normalised title "The Monster Men"`},
		Reasons: []string{"audiobook and ebook are different formats"},
	}
	if _, err := in.Reconcile(context.Background(),
		Result{GroupingID: audio.grouping, EditionID: audio.edition},
		Result{GroupingID: ebook.grouping, EditionID: ebook.edition}, ask); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if n := f.l.Count(`SELECT count(*) FROM grouping_reconciliations
	                   WHERE left_id IN ($1, $2) AND right_id IN ($1, $2) AND resolved_at IS NULL`,
		audio.grouping, ebook.grouping); n != 1 {
		t.Errorf("%d open cards, want 1 — two formats by different authors is exactly "+
			"the question a person should answer", n)
	}
	if n := f.l.Count(`SELECT count(DISTINCT work_id) FROM edition_works
	                   WHERE edition_id IN ($1, $2) AND ordinal = 0`, audio.edition, ebook.edition); n != 2 {
		t.Errorf("%d distinct works, want 2 — an unanswered card must not link anything", n)
	}
}

// THE SECOND KEY. Some pairs are filed under names that do not normalise
// together at all, so the title key cannot reach them however many times a
// scan runs. The cases below have that shape.
func TestAPairFiledUnderTwoNamesIsFoundByItsIdentifierPostgres(t *testing.T) {
	for _, tc := range []struct {
		name          string
		audio, ebook  string
		sortA, sortE  string
		scheme, value string
	}{
		{
			// A wrong adoption wrote the Japanese volume's title.
			name:  "a polluted title from a wrong adoption",
			audio: "下 - The Time Machine", sortA: "下 - the time machine",
			ebook: "The Time Machine", sortE: "the time machine",
			scheme: "isbn13", value: "9780000000156",
		},
		{
			// A part number on the front of a title. The title parser reads it
			// off a folder name, but a title written by hand or by another
			// tool can still carry it.
			name:  "a part number welded onto the front",
			audio: "1, part 3 - A Princess of Mars", sortA: "1, part 3 - a princess of mars",
			ebook: "A Princess of Mars", sortE: "princess of mars",
			scheme: "asin", value: "B0FAKE0009",
		},
		{
			// A subtitle welded on by whoever published the EPUB.
			name:  "a subtitle welded onto the end",
			audio: "The Gods of Mars", sortA: "gods of mars",
			ebook: "The Gods of Mars: Book Two of Barsoom", sortE: "gods of mars: book two of barsoom",
			scheme: "isbn10", value: "0765316889",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCrossFixture(t)
			f.shelve(tc.audio, tc.sortA, "audiobook", "Edgar Rice Burroughs")
			ebook := f.shelve(tc.ebook, tc.sortE, "ebook", "Edgar Rice Burroughs")
			// ONLY THE EBOOK holds the row. The audiobook edition cannot:
			// edition_identifiers is unique on (scheme, value), so whichever
			// format was scanned first owns it and the other got a collision
			// alert. The run supplies its own side from what it read off disk.
			f.identify(ebook, tc.scheme, tc.value)

			// FIRST, the falsification that makes the rest mean something: the
			// title key really cannot see this pair. Without this the test
			// would pass on a shelf where the titles happened to agree.
			if rows := f.candidates("audiobook", tc.sortA, tc.sortE); len(rows) != 1 {
				t.Fatalf("%d rows by title, want 1 — the ebook must be reachable by its "+
					"OWN title and by nothing else, or this is not the case being tested", len(rows))
			}
			if rows := f.candidates("audiobook", tc.sortA); len(rows) != 0 {
				t.Fatalf("%d rows, want 0 — the audiobook's title does not normalise to "+
					"the ebook's, which is the whole defect", len(rows))
			}

			// AND NOW BY IDENTIFIER, with no title offered at all.
			rows := f.candidatesByID("audiobook", tc.value)
			if len(rows) != 1 {
				t.Fatalf("%d rows by identifier, want the ebook", len(rows))
			}
			if rows[0].GroupingID != ebook.grouping {
				t.Error("the wrong grouping came back")
			}
			// The slots Reconcile compares, filled by SCHEME. Empty here would
			// mean the pair was found and then dropped as distinct, since a
			// shared identifier is the only thing these two have.
			got := rows[0].Isbn
			if tc.scheme == "asin" {
				got = rows[0].Asin
			}
			if got != tc.value {
				t.Errorf("%s = %q, want %q — an unfilled slot makes sharedIdentifier "+
					"return nothing and Reconcile answer distinct", tc.scheme, got, tc.value)
			}
		})
	}
}

// Case folded on both sides, because an ASIN is stated upper case and an
// ISBN-10's check digit can be a lower-case x.
func TestAnIdentifierMatchesWhateverItsCasePostgres(t *testing.T) {
	f := newCrossFixture(t)
	ebook := f.shelve("Dracula", "dracula", "ebook", "Bram Stoker")
	f.identify(ebook, "isbn10", "044100590x")

	rows := f.candidatesByID("audiobook", "044100590X")
	if len(rows) != 1 {
		t.Fatalf("%d rows, want 1 — a check digit's case is not a different book", len(rows))
	}
	if rows[0].Isbn != "044100590x" {
		t.Errorf("isbn = %q, want the value as stored", rows[0].Isbn)
	}
}

// FALSIFIER: two books sharing neither a title nor an identifier are
// not proposed. A query whose new OR branch were wrong — matching on NULL, or
// on an empty array, or ignoring the format inequality — would return the whole
// shelf here, and every one of those returns would look like a feature working.
func TestTwoUnrelatedBooksAreNotPairedPostgres(t *testing.T) {
	f := newCrossFixture(t)
	ebook := f.shelve("Dracula", "dracula", "ebook", "Bram Stoker")
	f.identify(ebook, "isbn13", "9780000000064")
	other := f.shelve("We", "we", "ebook", "Yevgeny Zamyatin")
	f.identify(other, "isbn13", "9780000000088")

	if rows := f.candidatesByID("audiobook", "9780000000156"); len(rows) != 0 {
		t.Errorf("%d rows, want 0 — an identifier nothing holds must match nothing", len(rows))
	}
	if rows := f.candidatesByID("audiobook"); len(rows) != 0 {
		t.Errorf("%d rows for an empty ask, want 0 — `x = ANY(NULL)` is NULL rather than "+
			"false, so an empty array is the only safe way to ask about nothing", len(rows))
	}
	if rows := f.candidates("audiobook"); len(rows) != 0 {
		t.Errorf("%d rows with neither key, want 0", len(rows))
	}
}

// A JUNK IDENTIFIER MUST NOT PAIR ANYTHING, which is what the length floor is
// for. Short values do get stored — a sidecar can say anything — and matching
// on one would link two books that share nothing but a bad row.
func TestAShortIdentifierPairsNothingPostgres(t *testing.T) {
	f := newCrossFixture(t)
	ebook := f.shelve("Dracula", "dracula", "ebook", "Bram Stoker")
	f.identify(ebook, "isbn10", "1")

	if rows := f.candidatesByID("audiobook", "1"); len(rows) != 0 {
		t.Errorf("%d rows, want 0 — every ISBN-10 and ASIN is 10 characters and every "+
			"ISBN-13 is 13, so a shorter value is a bad row and not a book", len(rows))
	}
}

// One row, one proposal. A pair that shares BOTH keys comes back from the query
// once, and the Go must not raise it twice for having been found twice.
func TestAPairSharingBothKeysIsReturnedOncePostgres(t *testing.T) {
	f := newCrossFixture(t)
	ebook := f.shelve("The Time Machine", "the time machine", "ebook", "H. G. Wells")
	f.identify(ebook, "isbn13", "9780000000156")

	rows := f.ask("audiobook", []string{"the time machine"}, []string{"9780000000156"})
	if len(rows) != 1 {
		t.Fatalf("%d rows, want 1 — the title key and the identifier key found the same "+
			"book, and a row per key would propose the pair twice", len(rows))
	}
	if rows[0].GroupingID != ebook.grouping || rows[0].Isbn != "9780000000156" {
		t.Errorf("row = %+v", rows[0])
	}
}

// A work holding several identifiers still fills ONE slot each, and the ISBN-13
// is preferred: it is what a modern sidecar and every provider state, so it is
// the form most likely to agree with the other side.
func TestOneSlotEachAndTheThirteenDigitIsbnWinsPostgres(t *testing.T) {
	f := newCrossFixture(t)
	ebook := f.shelve("Dracula", "dracula", "ebook", "Bram Stoker")
	f.identify(ebook, "isbn10", "0000000078")
	f.identify(ebook, "isbn13", "9780000000057")
	f.identify(ebook, "asin", "B0FAKE0015")

	rows := f.candidates("audiobook", "dracula")
	if len(rows) != 1 {
		t.Fatalf("%d rows, want 1", len(rows))
	}
	if rows[0].Isbn != "9780000000057" {
		t.Errorf("isbn = %q, want the 13-digit form", rows[0].Isbn)
	}
	if rows[0].Asin != "B0FAKE0015" {
		t.Errorf("asin = %q", rows[0].Asin)
	}
	// And the ISBN-10 it also holds still finds it, since the query matches on
	// any of the three schemes even though only one fills the slot.
	if got := f.candidatesByID("audiobook", "0000000078"); len(got) != 1 {
		t.Errorf("%d rows for the 10-digit form, want 1 — a slot is not a filter", len(got))
	}
}

// STAGE C END TO END, which nothing covered before: the query, the two keys
// resolving back to this run's subjects, and the proposal that follows. It is
// the half most likely to be wrong, because a key that fails to resolve looks
// exactly like a pair that did not exist.
func (f *crossFixture) runStageC(subject grouping.Subject, res Result) Report {
	f.t.Helper()
	r := Runner{Pool: f.l.pool, Target: Target{Format: subject.Format}}
	var rep Report
	if err := r.reconcileAcrossFormats(context.Background(),
		[]grouping.Subject{subject}, []Result{res}, map[pgtype.UUID]pgtype.UUID{}, pairSet{}, &rep); err != nil {
		f.t.Fatalf("stage C: %v", err)
	}
	return rep
}

// A real The Time Machine, filed under two names, linked by its ISBN
// without anybody being asked — one author, two formats.
func TestStageCLinksAPairFiledUnderTwoNamesByItsIsbnPostgres(t *testing.T) {
	f := newCrossFixture(t)
	ebook := f.shelve("The Time Machine", "the time machine", "ebook", "H. G. Wells")
	f.identify(ebook, "isbn13", "9780000000156")
	audio := f.shelve("下 - The Time Machine", "下 - the time machine", "audiobook", "H. G. Wells")

	rep := f.runStageC(grouping.Subject{
		ID: "a", Dir: "H. G. Wells/The Time Machine", Format: "audiobook",
		Identity: grouping.Identity{
			// The title is the polluted one, and is no help: this pair is
			// reachable by the identifier alone.
			Title: "下 - The Time Machine", ISBN: "9780000000156",
			Authors: []string{"H. G. Wells"},
		},
	}, Result{GroupingID: audio.grouping, EditionID: audio.edition, Dir: "The Time Machine", Format: "audiobook"})

	if rep.Proposals != 1 {
		t.Fatalf("proposals = %d, want 1 — the pair is found by ISBN or not at all", rep.Proposals)
	}
	if n := f.l.Count(`SELECT count(DISTINCT work_id) FROM edition_works
	                   WHERE edition_id IN ($1, $2) AND ordinal = 0`, audio.edition, ebook.edition); n != 1 {
		t.Errorf("%d distinct works, want 1 — one author in two formats is one work, "+
			"linked without asking", n)
	}
	if n := f.l.Count(`SELECT count(*) FROM grouping_reconciliations
	                   WHERE left_id IN ($1, $2) AND right_id IN ($1, $2) AND resolved_at IS NULL`,
		audio.grouping, ebook.grouping); n != 0 {
		t.Errorf("%d open cards, want 0 — an automatic link asks nobody", n)
	}
}

// ONE PROPOSAL, not two, when both keys find the same pair. The row comes back
// once from the query and the loop considers each subject once; without the
// dedupe the pair would be reconciled twice in one pass.
func TestStageCProposesAPairFoundByBothKeysOncePostgres(t *testing.T) {
	f := newCrossFixture(t)
	ebook := f.shelve("The Time Machine", "the time machine", "ebook", "H. G. Wells")
	f.identify(ebook, "isbn13", "9780000000156")
	audio := f.shelve("The Time Machine", "the time machine", "audiobook", "H. G. Wells")

	rep := f.runStageC(grouping.Subject{
		ID: "a", Dir: "H. G. Wells/The Time Machine", Format: "audiobook",
		Identity: grouping.Identity{
			Title: "The Time Machine", ISBN: "9780000000156", Authors: []string{"H. G. Wells"},
		},
	}, Result{GroupingID: audio.grouping, EditionID: audio.edition, Dir: "The Time Machine", Format: "audiobook"})

	if rep.Proposals != 1 {
		t.Errorf("proposals = %d, want 1 — the title and the ISBN found the same book", rep.Proposals)
	}
}

// FALSIFIER: a run whose subject shares neither key proposes
// nothing. A byKey map that leaked — a title looked up as an identifier, say —
// would pair these two and the failure would read as the feature working.
func TestStageCProposesNothingForAnUnrelatedShelfPostgres(t *testing.T) {
	f := newCrossFixture(t)
	ebook := f.shelve("Dracula", "dracula", "ebook", "Bram Stoker")
	f.identify(ebook, "isbn13", "9780000000071")
	audio := f.shelve("We", "we", "audiobook", "Yevgeny Zamyatin")

	rep := f.runStageC(grouping.Subject{
		ID: "a", Dir: "Yevgeny Zamyatin/We", Format: "audiobook",
		Identity: grouping.Identity{
			Title: "We", ISBN: "9780000000095", Authors: []string{"Yevgeny Zamyatin"},
		},
	}, Result{GroupingID: audio.grouping, EditionID: audio.edition, Dir: "We", Format: "audiobook"})

	if rep.Proposals != 0 {
		t.Errorf("proposals = %d, want 0", rep.Proposals)
	}
	if n := f.l.Count(`SELECT count(DISTINCT work_id) FROM edition_works
	                   WHERE edition_id IN ($1, $2) AND ordinal = 0`, audio.edition, ebook.edition); n != 2 {
		t.Errorf("%d distinct works, want 2 — two different books stay two books", n)
	}
}

// The scheme a standalone Calibre OPF most often carries
// must be one edition_identifiers accepts. It is a foreign key, so a missing
// identifier_schemes row fails at INSERT time, on a running instance, and nowhere
// else — which is this test's whole reason to exist.
func TestAGoodreadsIdentifierCanBeStoredPostgres(t *testing.T) {
	f := newCrossFixture(t)
	ebook := f.shelve("Under the Moons of Mars", "under the moons of mars", "ebook", "Edgar Rice Burroughs")
	f.identify(ebook, "goodreads", "28698036")
}

// AN OPEN CARD IS ASKED AGAIN, whatever its two sides are called now.
// C. J. Cutcliffe Hyne's The Purchase of the North Pole audiobook, whose tags name its series
// "Ralph 124C 41+", would stay paired with H. Rider Haggard's Ralph 124C 41+
// ebook after the rule that raised the card was gone — the folders are
// `C. J. Cutcliffe Hyne/The Purchase of the North Pole` and `H. Rider Haggard/Ralph 124C 41+`, so neither
// scan's title or identifier ever brought the pair back to be withdrawn.
func TestStageCAsksAnOpenCardAgainWhateverItsTitlesPostgres(t *testing.T) {
	for _, tc := range []struct {
		name     string
		isbn     string
		wantOpen int
	}{
		{"nothing shared now", "", 0},
		// The falsifier: a card the engine still asks — an identifier shared
		// across two authors — stays open when asked again.
		{"an identifier across two authors", "9781234567897", 1},
	} {
		f := newCrossFixture(t)
		ebook := f.shelve("Ralph 124C 41+", "ralph 124c 41+", "ebook", "H. Rider Haggard")
		audio := f.shelve("The Purchase of the North Pole", "the purchase of the north pole", "audiobook", "C. J. Cutcliffe Hyne")
		if tc.isbn != "" {
			f.identify(ebook, "isbn13", tc.isbn)
		}
		q := dbq.New(f.l.pool)
		in := &Ingester{Q: q, Applier: &Applier{Q: q}}
		if _, err := in.Reconcile(context.Background(),
			Result{GroupingID: audio.grouping, EditionID: audio.edition},
			Result{GroupingID: ebook.grouping, EditionID: ebook.edition},
			grouping.Proposal{Relation: grouping.RelationVariant, Confidence: 0.4,
				Paired:  []string{`same normalised title "Ralph 124C 41+"`},
				Reasons: []string{"ebook and audiobook are different formats"}}); err != nil {
			t.Fatalf("%s: raise the card: %v", tc.name, err)
		}

		f.runStageC(grouping.Subject{
			ID: "a", Dir: "C. J. Cutcliffe Hyne/The Purchase of the North Pole", Format: "audiobook",
			Identity: grouping.Identity{Title: "The Purchase of the North Pole", ISBN: tc.isbn,
				Authors: []string{"C. J. Cutcliffe Hyne"}},
		}, Result{GroupingID: audio.grouping, EditionID: audio.edition, Dir: "The Purchase of the North Pole", Format: "audiobook"})

		if n := f.l.Count(`SELECT count(*) FROM grouping_reconciliations
		                   WHERE left_id IN ($1, $2) AND right_id IN ($1, $2) AND resolved_at IS NULL`,
			audio.grouping, ebook.grouping); n != tc.wantOpen {
			t.Errorf("%s: %d open cards, want %d", tc.name, n, tc.wantOpen)
		}
	}
}
