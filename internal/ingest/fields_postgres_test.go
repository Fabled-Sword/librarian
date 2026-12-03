package ingest

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
)

// What a rescan is allowed to restate about a WORK.
//
// CreateWork writes the subtitle, the blurb, the language and the publication
// date when a work is made. A rescan restates them, so a corrected sidecar
// reaches the work, and a book whose blurb a cross-format merge discarded gets
// it back.
//
// The rule is entirely in SQL — field_write_allowed is a database function, and
// "fill and improve, never blank" is a column of CASE expressions — so a fake
// would prove nothing here. Every case runs against real SQL.
//
// The harness is carryLib's, deliberately: these tests and the carry tests are
// about the same four columns on the same table, and a second set of set/read/stamp
// helpers would be two descriptions of one row.

type fieldsLib struct {
	t *testing.T
	c *carryLib
}

func newFieldsLib(t *testing.T) *fieldsLib {
	t.Helper()
	return &fieldsLib{t: t, c: newCarryLib(t)}
}

// catalogued is a work with `editions` primary editions attached, which is what
// decides whether its files may overwrite or only fill. One edition means one
// set of files and one authority; two means two that can disagree.
func (f *fieldsLib) catalogued(title string, editions int) pgtype.UUID {
	f.t.Helper()
	work := f.c.work(title)
	for i := 0; i < editions; i++ {
		ed := f.c.l.One(`INSERT INTO editions (library_id, format) VALUES ($1, 'audiobook') RETURNING id`, f.c.l.lib)
		f.c.l.Exec(`INSERT INTO edition_works (edition_id, work_id) VALUES ($1, $2)`, ed, work)
	}
	return work
}

// refresh states what this scan read off the files. An empty string (or an
// empty date) is SILENCE, not an erasure — that distinction is the issue.
// Returns the rows written, so a test can assert that a library nothing changed
// in is not touched at all.
func (f *fieldsLib) refresh(work pgtype.UUID, files state) int64 {
	f.t.Helper()
	p := func(v string) *string {
		if v == "" {
			return nil
		}
		return &v
	}
	var date pgtype.Date
	if files.date != "" {
		d, err := time.Parse("2006-01-02", files.date)
		if err != nil {
			f.t.Fatalf("bad test date %q: %v", files.date, err)
		}
		date = pgtype.Date{Time: d, Valid: true}
	}
	n, err := dbq.New(f.c.l.pool).RefreshWorkFieldsFromFilesIfUnlocked(context.Background(),
		dbq.RefreshWorkFieldsFromFilesIfUnlockedParams{
			WorkID: work, Subtitle: p(files.subtitle), Description: p(files.description),
			Language: p(files.language), OriginalPublicationDate: date,
		})
	if err != nil {
		f.t.Fatalf("refresh work fields: %v", err)
	}
	return n
}

// THE CASE FROM THE SHELF, half one. A book whose cross-format link lost the
// losing row outright, blurb included — but the EPUB stating it is still on
// disk. The next scan must put it back.
func TestAWorkGainsWhatItsFilesNowStatePostgres(t *testing.T) {
	f := newFieldsLib(t)
	work := f.catalogued("The Time Machine", 1)

	files := state{
		subtitle:    "A Novel",
		description: "The Traveller has come back.",
		language:    "en",
		date:        "2021-05-04",
	}
	if n := f.refresh(work, files); n != 1 {
		t.Fatalf("refresh wrote %d rows, want 1 — the empty work should have been filled", n)
	}
	got := f.c.read(work)
	want := carried{subtitle: "A Novel", description: "The Traveller has come back.", language: "en", date: "2021-05-04"}
	if got != want {
		t.Errorf("work = %+v, want %+v", got, want)
	}

	// AND THE SECOND SCAN WRITES NOTHING. Every one of these rows is re-read
	// on every scan of a library that may run hourly, so a statement that
	// reports a row each time would make updated_at meaningless and would keep
	// the catalogue looking busy when nothing has happened.
	if n := f.refresh(work, files); n != 0 {
		t.Errorf("second identical refresh wrote %d rows, want 0", n)
	}
}

// THE CASE FROM THE SHELF, half two, and the reason this is a different
// statement from the title's outright overwrite: the audiobook folder beside
// the EPUB states no blurb and no language, and a rescan of it must not take
// the EPUB's away. Absence is not evidence of absence.
func TestAScanThatStatesNothingDoesNotBlankPostgres(t *testing.T) {
	f := newFieldsLib(t)
	work := f.catalogued("The Conscript", 1)
	full := state{
		subtitle:    "Romans Nationaux",
		description: "Humanity has colonised the solar system.",
		language:    "en",
		date:        "2011-06-15",
		stamps: map[string]string{
			"subtitle": "filetag", "description": "filetag",
			"language": "filetag", "original_publication_date": "filetag",
		},
	}
	f.c.set(work, full)

	if n := f.refresh(work, state{}); n != 0 {
		t.Fatalf("a silent scan wrote %d rows, want 0", n)
	}
	got := f.c.read(work)
	want := carried{subtitle: "Romans Nationaux", description: "Humanity has colonised the solar system.", language: "en", date: "2011-06-15"}
	if got != want {
		t.Errorf("after a silent scan work = %+v, want it untouched %+v", got, want)
	}
}

// ONE FIELD AT A TIME, because a statement written as four independent CASE
// columns can leak between them: a scan that states only a language must leave
// the other three exactly as they were, and must still write the one.
func TestASilentFieldDoesNotDragTheOthersWithItPostgres(t *testing.T) {
	f := newFieldsLib(t)
	work := f.catalogued("The Conscript", 1)
	f.c.set(work, state{
		subtitle:    "Romans Nationaux",
		description: "Humanity has colonised the solar system.",
		date:        "2011-06-15",
	})

	// The OPF states a language and nothing else.
	if n := f.refresh(work, state{language: "en"}); n != 1 {
		t.Fatalf("refresh wrote %d rows, want 1", n)
	}
	got := f.c.read(work)
	want := carried{subtitle: "Romans Nationaux", description: "Humanity has colonised the solar system.", language: "en", date: "2011-06-15"}
	if got != want {
		t.Errorf("work = %+v, want %+v", got, want)
	}
}

// A CORRECTED SIDECAR REACHES THE ROW. The second half of what the issue asks
// for: fixing a wrong blurb in the files and rescanning has to do something,
// or the files are not the source of truth the whole design claims they are.
//
// One edition, so one set of files, so they are the only authority.
func TestACorrectedSidecarReplacesWhatTheFilesUsedToSayPostgres(t *testing.T) {
	f := newFieldsLib(t)
	work := f.catalogued("Treasure Island", 1)
	f.c.set(work, state{
		description: "Wrong blurb, pasted from the sequel.",
		language:    "ru", // a real case: this English book declares ru
		stamps:      map[string]string{"description": "filetag", "language": "filetag"},
	})

	if n := f.refresh(work, state{description: "An orphan's life is harsh.", language: "en"}); n != 1 {
		t.Fatalf("refresh wrote %d rows, want 1", n)
	}
	got := f.c.read(work)
	if got.description != "An orphan's life is harsh." {
		t.Errorf("description = %q, want the corrected sidecar's", got.description)
	}
	if got.language != "en" {
		t.Errorf("language = %q, want en", got.language)
	}
}

// TWO FORMATS, TWO VOICES, NO FLAPPING. Where a work has both an audiobook and
// an ebook edition, two sets of files can disagree — and letting each rescan
// overwrite the other would make the blurb alternate between scans of the two
// libraries, which is worse than a stale value. With two voices the refresh
// FILLS A HOLE and nothing more.
func TestASecondFormatsFilesDoNotOverwriteWhatIsAlreadyTherePostgres(t *testing.T) {
	f := newFieldsLib(t)
	work := f.catalogued("The Time Machine", 2)
	f.c.set(work, state{
		description: "The EPUB's blurb.",
		stamps:      map[string]string{"description": "filetag"},
	})

	// The audiobook's own files state a different blurb, and a subtitle the
	// EPUB never gave.
	if n := f.refresh(work, state{description: "The audiobook's blurb.", subtitle: "A Novel"}); n != 1 {
		t.Fatalf("refresh wrote %d rows, want 1 — the hole should still fill", n)
	}
	got := f.c.read(work)
	if got.description != "The EPUB's blurb." {
		t.Errorf("description = %q, want the stored value left alone with two editions", got.description)
	}
	if got.subtitle != "A Novel" {
		t.Errorf("subtitle = %q, want the hole filled even with two editions", got.subtitle)
	}

	// And then it settles: the same scan again changes nothing, which is the
	// property the flap would violate.
	if n := f.refresh(work, state{description: "The audiobook's blurb.", subtitle: "A Novel"}); n != 0 {
		t.Errorf("repeat refresh wrote %d rows, want 0 — a value that keeps being rewritten is the flap", n)
	}
}

// THE FALSIFIER. A person's answer outlives every scan, in both directions: a
// locked value is not replaced, and a locked EMPTY is not filled. The second is
// the one worth stating — locking a field empty is how somebody says "this book
// has no subtitle", and a refresh that reads it as a hole to fill would
// overrule them on every scan, forever.
func TestALockedFieldIsUntouchedEitherWayPostgres(t *testing.T) {
	f := newFieldsLib(t)
	work := f.catalogued("The Time Machine", 1)
	f.c.set(work, state{
		description: "The blurb a person wrote.",
		locked:      []string{"description", "subtitle"},
	})

	if n := f.refresh(work, state{description: "What the files say instead.", subtitle: "A Novel"}); n != 0 {
		t.Fatalf("refresh wrote %d rows against locked fields, want 0", n)
	}
	got := f.c.read(work)
	if got.description != "The blurb a person wrote." {
		t.Errorf("description = %q, want the locked value", got.description)
	}
	if got.subtitle != "" {
		t.Errorf("subtitle = %q, want a locked empty left empty", got.subtitle)
	}
	// The lock is intact afterwards too — nothing here may quietly restamp it.
	if kind := f.c.stamp(work, "description"); kind != "human" {
		t.Errorf("description stamp = %q, want human", kind)
	}
}

// A lock on ONE field does not shield the others. The four columns are gated
// independently, and a test that only proves the locked case passes would also
// pass against a statement that refuses everything the moment anything is
// locked.
func TestALockOnOneFieldLeavesTheRestRefreshablePostgres(t *testing.T) {
	f := newFieldsLib(t)
	work := f.catalogued("The Conscript", 1)
	f.c.set(work, state{description: "The blurb a person wrote.", locked: []string{"description"}})

	if n := f.refresh(work, state{description: "What the files say instead.", language: "en", date: "2011-06-15"}); n != 1 {
		t.Fatalf("refresh wrote %d rows, want 1", n)
	}
	got := f.c.read(work)
	if got.description != "The blurb a person wrote." {
		t.Errorf("description = %q, want the locked value", got.description)
	}
	if got.language != "en" || got.date != "2011-06-15" {
		t.Errorf("language/date = %q/%q, want en/2011-06-15 — the unlocked fields must still refresh", got.language, got.date)
	}
}

// A provider's answer is not overruled by the files. The gate is
// field_write_allowed at 'filetag', and a stamp from a ranked provider
// outranks it — so the blurb Hardcover supplied survives a scan, exactly as it
// does for the title.
func TestAProvidersValueOutranksTheFilesPostgres(t *testing.T) {
	f := newFieldsLib(t)
	work := f.catalogued("The Time Machine", 1)
	// No ranking is set up here on purpose: the baseline already seeds description at
	// hardcover 1 and filetag 5, and this must hold against the ranks the
	// product actually ships. Writing my own row is how the first draft of this
	// test passed for the wrong reason — it set hardcover to 10, which is WORSE
	// than the file, and the refresh was then right to overwrite.
	f.c.set(work, state{
		description: "The blurb Hardcover supplied.",
		stamps:      map[string]string{"description": "provider:hardcover"},
	})

	if n := f.refresh(work, state{description: "What the files say instead."}); n != 0 {
		t.Fatalf("refresh wrote %d rows over a provider's value, want 0", n)
	}
	if got := f.c.read(work); got.description != "The blurb Hardcover supplied." {
		t.Errorf("description = %q, want the provider's", got.description)
	}
}
