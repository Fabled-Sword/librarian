package enrich

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/providers"
)

// The audio pass against a real database.
//
// Everything worth getting wrong here is a rule the database holds, not one the
// loop holds: which recordings are worth asking about, that a chapter list is
// filled and never replaced, and that a person's narrator survives. A fake
// querier would only prove the loop acts on answers it was handed.

// recording catalogues one audiobook: a work, an audiobook edition, and an
// identifier under `asin`. A 10-character value unless one is given.
func (l *lib) recording(title, asin string) (pgtype.UUID, pgtype.UUID) {
	l.t.Helper()
	w := l.One(`INSERT INTO works (title, sort_title) VALUES ($1, $1) RETURNING id`, title)
	ed := l.One(`INSERT INTO editions (library_id, format) VALUES ($1, 'audiobook') RETURNING id`, l.id)
	l.Exec(`INSERT INTO edition_works (edition_id, work_id) VALUES ($1, $2)`, ed, w)
	if asin != "" {
		l.Exec(`INSERT INTO edition_identifiers (edition_id, scheme, value) VALUES ($1, 'asin', $2)`, ed, asin)
	}
	return w, ed
}

// audio answers from tables keyed by ASIN, and records what it was asked.
type audio struct {
	books    map[string]providers.AudioBook
	chapters map[string]providers.AudioChapters
	fail     error
	asked    []string
	asinsOf  []string
}

func (a *audio) AudioBookFor(_ context.Context, asin string) (providers.AudioBook, bool, error) {
	a.asked = append(a.asked, asin)
	if a.fail != nil {
		return providers.AudioBook{}, false, a.fail
	}
	b, ok := a.books[asin]
	return b, ok, nil
}

func (a *audio) AudioChaptersFor(_ context.Context, asin string) (providers.AudioChapters, bool, error) {
	a.asinsOf = append(a.asinsOf, asin)
	if a.fail != nil {
		return providers.AudioChapters{}, false, a.fail
	}
	c, ok := a.chapters[asin]
	return c, ok, nil
}

func (l *lib) audioService(src AudioSource) *Service {
	return &Service{Pool: l.pool, Q: dbq.New(l.pool), Audio: src}
}

// oneRecording is one Audnexus answer for `1601`, cut down.
func oneRecording() *audio {
	return &audio{
		books: map[string]providers.AudioBook{
			"B0FAKE0011": {ASIN: "B0FAKE0011", Title: "1601", Narrators: []string{"Sam Carter"}, RuntimeSeconds: 754 * 60},
		},
		chapters: map[string]providers.AudioChapters{
			"B0FAKE0011": {Accurate: true, Chapters: []providers.AudioChapter{
				{Title: "Opening Credits", StartSeconds: 0, EndSeconds: 22.271},
				{Title: "Zero", StartSeconds: 22.271, EndSeconds: 5104.996},
				{Title: "Ten", StartSeconds: 5104.996, EndSeconds: 9961.769},
			}},
		},
	}
}

func (l *lib) chapterTitles(edition pgtype.UUID) []string {
	l.t.Helper()
	rows, err := l.pool.Query(context.Background(),
		`SELECT title FROM chapters WHERE edition_id = $1 ORDER BY ordinal`, edition)
	if err != nil {
		l.t.Fatalf("read chapters: %v", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			l.t.Fatalf("scan: %v", err)
		}
		out = append(out, s)
	}
	return out
}

func (l *lib) narrators(edition pgtype.UUID) []string {
	l.t.Helper()
	rows, err := l.pool.Query(context.Background(),
		`SELECT people.name FROM edition_contributors
		 JOIN people ON people.id = edition_contributors.person_id
		 WHERE edition_contributors.edition_id = $1 AND edition_contributors.role = 'narrator'
		 ORDER BY edition_contributors.ordinal`, edition)
	if err != nil {
		l.t.Fatalf("read narrators: %v", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			l.t.Fatalf("scan: %v", err)
		}
		out = append(out, s)
	}
	return out
}

// The first pass over a recording nobody has described: the narrator and the
// chapter list arrive, with where they came from recorded beside them.
func TestARecordingGetsItsNarratorAndChaptersPostgres(t *testing.T) {
	l := newLib(t)
	_, ed := l.recording("1601", "B0FAKE0011")
	src := oneRecording()

	rep := l.audioService(src).FillAudio(context.Background())

	if rep.Considered != 1 || rep.Narrated != 1 || rep.Chaptered != 1 || rep.Chapters != 3 {
		t.Fatalf("report = %+v, want 1 considered, 1 narrated, 1 chaptered, 3 chapters", rep)
	}
	if got := l.narrators(ed); len(got) != 1 || got[0] != "Sam Carter" {
		t.Errorf("narrators = %v, want [Sam Carter]", got)
	}
	// The titles are the point. The files say "Track 2"; this says "Zero".
	want := []string{"Opening Credits", "Zero", "Ten"}
	got := l.chapterTitles(ed)
	if len(got) != len(want) {
		t.Fatalf("chapters = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("chapter %d = %q, want %q", i, got[i], want[i])
		}
	}
	// Sub-second offsets survive the numeric column: the source is in
	// milliseconds and a chapter mark half a second out is audible.
	if s := l.text(`SELECT start_seconds::text FROM chapters WHERE edition_id = $1 AND ordinal = 2`, ed); s != "5104.996" {
		t.Errorf("chapter 3 starts at %q, want 5104.996", s)
	}
	// And both writes say where they came from, so a better-ranked source or a
	// person can displace them and a rescan cannot.
	for _, field := range []string{"narrators", "chapters"} {
		if n := l.Count(`SELECT count(*) FROM field_provenance
			WHERE entity_kind = 'edition' AND entity_id = $1 AND field_name = $2
			  AND source_kind = 'provider' AND source_ref = 'audnexus'`, ed, field); n != 1 {
			t.Errorf("%s has %d audnexus provenance rows, want 1", field, n)
		}
	}
}

// chaptersFrom puts a chapter list on an edition under a named source, as the
// scanner's derivation does. An empty kind writes the rows and no provenance at
// all, the state of a list written before chapters carried their source.
func (l *lib) chaptersFrom(edition pgtype.UUID, kind, ref string, titles ...string) {
	l.t.Helper()
	for i, title := range titles {
		l.Exec(`INSERT INTO chapters (edition_id, ordinal, title, start_seconds)
		        VALUES ($1, $2, $3, $2 * 1000)`, edition, i, title)
	}
	if kind != "" {
		l.Exec(`INSERT INTO field_provenance (entity_kind, entity_id, field_name, source_kind, source_ref)
		        VALUES ('edition', $1, 'chapters', $2, $3)`, edition, kind, ref)
	}
}

// THE RANKING DECIDES, not whether a chapter list exists. Nearly every
// audiobook has a list the scanner derived from filenames, so "any list means
// finished" would never ask: a long book can hold TWO chapters, both named
// after the album tag. `field_priorities` ranks chapters audnexus 1 against
// filetag 2, so those rows are exactly what the ranking exists to displace.
func TestAFileDerivedChapterListIsReplacedPostgres(t *testing.T) {
	l := newLib(t)
	_, ed := l.recording("1601", "B0FAKE0011")
	l.chaptersFrom(ed, "filetag", "",
		"1 - Dark Tales - Bram Stoker - 1601 (2013) (1)",
		"1 - Dark Tales - Bram Stoker - 1601 (2013) (8)")

	rep := l.audioService(oneRecording()).FillAudio(context.Background())

	if rep.Chaptered != 1 || rep.Chapters != 3 {
		t.Fatalf("report = %+v, want 1 chaptered and 3 chapters", rep)
	}
	// WHOLESALE, not a merge: three rows where there were two, not five, and
	// none of the old titles left behind at an ordinal the new list is shorter
	// than.
	want := []string{"Opening Credits", "Zero", "Ten"}
	got := l.chapterTitles(ed)
	if len(got) != len(want) {
		t.Fatalf("chapters = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("chapter %d = %q, want %q", i, got[i], want[i])
		}
	}
	// And the field now says audnexus, not filetag — one row, not both, or the
	// next run would read the worse source's rank and refuse itself.
	if n := l.Count(`SELECT count(*) FROM field_provenance
		WHERE entity_kind = 'edition' AND entity_id = $1 AND field_name = 'chapters'`, ed); n != 1 {
		t.Errorf("%d chapters provenance rows, want exactly 1", n)
	}
	if s := l.text(`SELECT source_ref FROM field_provenance
		WHERE entity_kind = 'edition' AND entity_id = $1 AND field_name = 'chapters'`, ed); s != "audnexus" {
		t.Errorf("chapters now sourced from %q, want audnexus", s)
	}
}

// A LIST WITH NO RECORDED SOURCE is the state older shelves are in, and it has
// to be replaceable: a source that is not recorded cannot be outranked, so if
// this refused, the fix would only reach books scanned after it shipped.
func TestAChapterListWithNoProvenanceIsReplacedPostgres(t *testing.T) {
	l := newLib(t)
	_, ed := l.recording("1601", "B0FAKE0011")
	l.chaptersFrom(ed, "", "", "Track 1", "Track 2")

	rep := l.audioService(oneRecording()).FillAudio(context.Background())

	if rep.Chaptered != 1 || rep.Chapters != 3 {
		t.Fatalf("report = %+v, want the unclaimed list replaced", rep)
	}
	if got := l.chapterTitles(ed); len(got) != 3 || got[0] != "Opening Credits" {
		t.Errorf("chapters = %v, want Audnexus's list", got)
	}
}

// AND IT STOPS ASKING once Audnexus has answered. An equal rank is allowed on
// purpose — a source restating its own answer is how a corrected record
// reaches the book — so the ranking alone would re-ask every recording on the
// shelf every run, for ever, and spend the whole rate limit doing it.
//
// The narrator is deliberately missing here, so the recording IS still on the
// worklist. That is what makes this a test of the two questions being asked
// separately rather than of the row being filtered out.
func TestChaptersAudnexusAlreadyWroteAreNotAskedAboutAgainPostgres(t *testing.T) {
	l := newLib(t)
	_, ed := l.recording("1601", "B0FAKE0011")
	l.chaptersFrom(ed, "provider", "audnexus", "Opening Credits", "Zero")
	src := oneRecording()

	rep := l.audioService(src).FillAudio(context.Background())

	if rep.Considered != 1 || rep.Narrated != 1 {
		t.Fatalf("report = %+v, want the recording visited for its missing narrator", rep)
	}
	if rep.Chaptered != 0 {
		t.Errorf("report = %+v, want no chapter write", rep)
	}
	if len(src.asinsOf) != 0 {
		t.Errorf("asked for chapters about %v, want no chapter call at all", src.asinsOf)
	}
	// Not re-read and not re-written: the two rows Audnexus wrote last time.
	if got := l.chapterTitles(ed); len(got) != 2 {
		t.Errorf("chapters = %v, want the two rows left as they were", got)
	}
}

// lockEdition locks one of an EDITION's fields, as a person confirming a value
// does. Not lib.setBy, which writes entity_kind 'work' — and passing an edition
// id to that wrote a lock this pass never consults, which is how the first
// version of the test below passed while proving nothing.
func (l *lib) lockEdition(edition pgtype.UUID, field string) {
	l.t.Helper()
	l.Exec(`INSERT INTO field_provenance (entity_kind, entity_id, field_name, source_kind, locked)
	        VALUES ('edition', $1, $2, 'human', true)`, edition, field)
}

// A NARRATOR SOMEBODY SET IS THEIR ANSWER, and the worklist is where that is
// honoured: an edition that has a narrator is not asked about for one. Their
// answer does not have to be locked to be kept — it only has to be there.
func TestANarratorAlreadyOnTheRecordingIsNotAskedAboutPostgres(t *testing.T) {
	l := newLib(t)
	_, ed := l.recording("1601", "B0FAKE0011")
	human := l.One(`INSERT INTO people (name, sort_name) VALUES ('Someone Else', 'else, someone') RETURNING id`)
	l.Exec(`INSERT INTO edition_contributors (edition_id, person_id, role, ordinal) VALUES ($1, $2, 'narrator', 0)`, ed, human)

	rep := l.audioService(oneRecording()).FillAudio(context.Background())

	if rep.Narrated != 0 {
		t.Errorf("report = %+v, want no narrator written over the one already there", rep)
	}
	if got := l.narrators(ed); len(got) != 1 || got[0] != "Someone Else" {
		t.Errorf("narrators = %v, want the existing answer kept", got)
	}
	// The visit was still worth making, for the other field.
	if rep.Chaptered != 1 {
		t.Errorf("report = %+v, want the chapters written: they are a different field", rep)
	}
}

// A LOCKED NARRATOR FIELD WITH NOTHING IN IT. The harder case, and the one only
// field_write_allowed can catch: a person who cleared a wrong narrator and
// locked the field said "not this, and stop guessing" — so the worklist DOES
// offer this edition up, and the write itself has to refuse.
//
// If it did not, the clear-then-write in storeNarrators would also be reached,
// so the failure mode is not merely an unwanted value: it is a person's
// decision undone on every run for ever.
func TestALockedNarratorFieldIsNotFilledPostgres(t *testing.T) {
	l := newLib(t)
	_, ed := l.recording("1601", "B0FAKE0011")
	l.lockEdition(ed, "narrators")

	rep := l.audioService(oneRecording()).FillAudio(context.Background())

	// The recording IS on the worklist — it has no narrator row — which is
	// exactly why the guard has to be in the write.
	if rep.Considered != 1 {
		t.Fatalf("report = %+v, want the recording considered", rep)
	}
	if rep.Narrated != 0 {
		t.Errorf("report = %+v, want nothing written over a locked field", rep)
	}
	if got := l.narrators(ed); len(got) != 0 {
		t.Errorf("narrators = %v, want the field left empty as the person left it", got)
	}
	// And no provider provenance was stamped on a field it was refused.
	if n := l.Count(`SELECT count(*) FROM field_provenance
		WHERE entity_kind = 'edition' AND entity_id = $1 AND field_name = 'narrators'
		  AND source_kind = 'provider'`, ed); n != 0 {
		t.Errorf("%d provider provenance rows on a locked field", n)
	}
	// The chapters are a separate field and a separate lock, so they still land.
	if rep.Chaptered != 1 {
		t.Errorf("report = %+v, want the chapters written", rep)
	}
}

// And the same guard on the other field: a locked chapter list on an edition
// that has no chapters. metadata.sql's rule says a list is replaced by an
// explicit human accept "or not at all", and a person who locked an empty list
// has made that call.
func TestALockedChapterListIsNotFilledPostgres(t *testing.T) {
	l := newLib(t)
	_, ed := l.recording("1601", "B0FAKE0011")
	l.lockEdition(ed, "chapters")

	rep := l.audioService(oneRecording()).FillAudio(context.Background())

	if rep.Chaptered != 0 || rep.Chapters != 0 {
		t.Errorf("report = %+v, want nothing chaptered", rep)
	}
	if n := l.Count(`SELECT count(*) FROM chapters WHERE edition_id = $1`, ed); n != 0 {
		t.Errorf("%d chapters written over a locked field", n)
	}
	if rep.Narrated != 1 {
		t.Errorf("report = %+v, want the narrator still written", rep)
	}
}

// A recording that is already complete is not asked about at all. This is the
// condition that keeps the pass from spending its whole rate limit re-asking
// about a shelf it has already described.
//
// Complete means Audnexus has written both fields, not merely that both have
// something in them — a narrator from a file tag and two chapters named after
// the album are what the pass exists to correct.
func TestAFinishedRecordingIsNotAskedAboutPostgres(t *testing.T) {
	l := newLib(t)
	_, ed := l.recording("1601", "B0FAKE0011")
	l.chaptersFrom(ed, "provider", "audnexus", "Zero")
	person := l.One(`INSERT INTO people (name, sort_name) VALUES ('Sam Carter', 'porter, ray') RETURNING id`)
	l.Exec(`INSERT INTO edition_contributors (edition_id, person_id, role, ordinal) VALUES ($1, $2, 'narrator', 0)`, ed, person)
	src := oneRecording()

	rep := l.audioService(src).FillAudio(context.Background())

	if rep.Considered != 0 {
		t.Errorf("considered %d recordings, want 0", rep.Considered)
	}
	if len(src.asked) != 0 {
		t.Errorf("asked about %v, want nobody", src.asked)
	}
}

// WHAT IS NOT WORTH ASKING ABOUT. Audnexus is Audible's catalogue keyed by
// ASIN: it knows nothing about an EPUB, and a value that is not an ASIN is a
// call spent to be told so. Both exclusions are in the query, so a loop that
// forgot them would still be safe — and this is the test that says so.
func TestOnlyAudiobooksWithARealAsinAreAskedAboutPostgres(t *testing.T) {
	l := newLib(t)
	_, want := l.recording("1601", "B0FAKE0011")

	// An EPUB carrying the very same kind of identifier. An ISBN-10 is ten
	// characters too, and asking about one would cache a miss
	// against a value that may be a fine audio ASIN elsewhere.
	ebook := l.One(`INSERT INTO editions (library_id, format) VALUES ($1, 'ebook') RETURNING id`, l.id)
	l.Exec(`INSERT INTO edition_identifiers (edition_id, scheme, value) VALUES ($1, 'asin', 'B0FAKE0013')`, ebook)
	// An audiobook whose ASIN is not one: Audnexus answers 400 "Bad ASIN", and
	// the cheapest place to know that is here.
	l.recording("Nothing", "978031624662")
	// And an audiobook with no identifier at all, which cannot be asked about.
	l.recording("Unknown", "")

	rows, err := dbq.New(l.pool).ListRecordingsToAsk(context.Background(), 100)
	if err != nil {
		t.Fatalf("list: %v", err)
	}

	if len(rows) != 1 {
		t.Fatalf("listed %d recordings, want only the audiobook with a real ASIN: %+v", len(rows), rows)
	}
	if rows[0].EditionID != want {
		t.Errorf("listed %v, want %v", rows[0].EditionID, want)
	}
	if !rows[0].WantsChapters || !rows[0].WantsNarrator {
		t.Errorf("row = %+v, want both wanted on a bare edition", rows[0])
	}
}

// AN ASIN AUDNEXUS DOES NOT HOLD is counted, not logged as a problem. The
// library holds recordings that were never sold on Audible, and absence is not
// evidence of absence: the miss is cached on the short negative TTL, so
// tomorrow asks again.
func TestARecordingTheProviderDoesNotHoldIsCountedPostgres(t *testing.T) {
	l := newLib(t)
	_, ed := l.recording("A Private Recording", "B0FAKE0001")

	rep := l.audioService(&audio{}).FillAudio(context.Background())

	if rep.Unknown != 1 || rep.Narrated != 0 || rep.Chaptered != 0 {
		t.Errorf("report = %+v, want 1 unknown and nothing written", rep)
	}
	if rep.Error != "" {
		t.Errorf("error = %q, want none: a miss is not a failure", rep.Error)
	}
	if n := l.Count(`SELECT count(*) FROM chapters WHERE edition_id = $1`, ed); n != 0 {
		t.Errorf("%d chapters written for a book nobody described", n)
	}
}

// A provider that has gone away costs one run's patience, not a call per book
// on the shelf — and leaves the shelf untouched, so the next run asks again.
func TestAnUnreachableProviderStopsThePassPostgres(t *testing.T) {
	l := newLib(t)
	for i, title := range []string{"One", "Two", "Three", "Four", "Five", "Six", "Seven", "Eight"} {
		l.recording(title, fmt.Sprintf("B00000000%d", i))
	}
	src := &audio{fail: errors.New("dial tcp: no route to host")}

	rep := l.audioService(src).FillAudio(context.Background())

	if !rep.Stopped {
		t.Errorf("report = %+v, want the pass stopped", rep)
	}
	if rep.Unreachable != giveUpAfter {
		t.Errorf("tried %d times, want %d", rep.Unreachable, giveUpAfter)
	}
	if len(src.asked) != giveUpAfter {
		t.Errorf("asked %d times after the provider went away", len(src.asked))
	}
	if rep.Error == "" {
		t.Error("the pass stopped without saying why")
	}
}

// No audio source configured is a quiet skip, never an error, and never
// anything that gates a scan.
func TestNoAudioSourceIsAQuietSkipPostgres(t *testing.T) {
	l := newLib(t)
	l.recording("1601", "B0FAKE0011")

	rep := l.audioService(nil).FillAudio(context.Background())

	if !rep.Unconfigured {
		t.Errorf("report = %+v, want unconfigured", rep)
	}
	if rep.Error != "" {
		t.Errorf("error = %q, want none", rep.Error)
	}
	if rep.Finished.Before(rep.Started) {
		t.Error("the run has no finish stamp, so Settings cannot say when it last ran")
	}
}
