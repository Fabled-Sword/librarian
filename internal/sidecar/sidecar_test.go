package sidecar

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fabled-Sword/librarian/internal/scanner"
)

func aBook() Book {
	return Book{
		Writer:    Writer,
		Schema:    Schema,
		EditionID: "11111111-1111-1111-1111-111111111111",
		WorkID:    "22222222-2222-2222-2222-222222222222",
		Format:    "audiobook",
		Title:     "Roughing It",
		Language:  "en",
		People: []Person{{
			Scope: "work", Role: "author", Ordinal: 0,
			Name: "Mark Twain", SortName: "twainmark",
			AlsoKnownAs: []string{"Samuel L. Clemens"},
		}, {
			Scope: "edition", Role: "narrator", Ordinal: 0,
			Name: "Avery Stone", SortName: "brickscott",
		}},
		Series: []Series{{Name: "Tom Sawyer", Position: "5", PositionSort: "5.000"}},
		Identifiers: []Identifier{
			{Scope: "work", Scheme: "hardcover", Value: "1234"},
			{Scope: "edition", Scheme: "isbn13", Value: "9780000000040"},
		},
		Files: []File{{
			Ordinal: 0, Role: "content", Name: "Roughing It.m4b",
			ContentHash: "abc123", SizeBytes: 4096, DurationSeconds: "4399.140875",
		}},
		Provenance: []Field{{
			Entity: "work", Field: "title", Source: "human",
			Locked: true, SetAt: "2026-09-01T00:00:00Z",
		}},
	}
}

// THE CLAIM THE WHOLE TASK RESTS ON: this file can be read back. A projection
// that cannot be parsed is not a migration path whatever it contains, and the
// adopter that will eventually read it does not exist yet — so the round trip is
// pinned now rather than assumed until then.
func TestASidecarReadsBackAsWhatWasWritten(t *testing.T) {
	want := aBook()
	data, err := Render(want)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	got, err := Parse(data)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	// Compared field by field through the render, not with reflect.DeepEqual on
	// the structs: what has to survive is the FILE, so the assertion goes through
	// it. A field that failed to marshal would pass a struct comparison.
	again, err := Render(got)
	if err != nil {
		t.Fatalf("re-render: %v", err)
	}
	if string(again) != string(data) {
		t.Errorf("a sidecar does not survive a round trip:\n--- first ---\n%s\n--- again ---\n%s",
			data, again)
	}
	if len(got.People) != 2 || len(got.People[0].AlsoKnownAs) != 1 ||
		got.People[0].AlsoKnownAs[0] != "Samuel L. Clemens" {
		t.Errorf("the retired spelling did not survive: %+v", got.People)
	}
}

// RENDER IS DETERMINISTIC, which the idempotent write depends on absolutely: it
// compares rendered bytes, so any instability would rewrite every book on every
// pass. The specific thing this would catch is a timestamp of the moment being
// added to the file, which is the obvious and wrong way to record when it was
// written.
func TestRenderingTheSameBookTwiceGivesTheSameBytes(t *testing.T) {
	b := aBook()
	first, err := Render(b)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	second, err := Render(b)
	if err != nil {
		t.Fatalf("render again: %v", err)
	}
	if string(first) != string(second) {
		t.Fatal("two renders of one book differ, so the write can never settle")
	}
	// A "written at this moment" field would defeat the whole mechanism, so the
	// file is checked for one by name rather than only by the comparison above,
	// which a coarse clock could pass by luck.
	for _, forbidden := range []string{"written_at", "generated_at", "updated_at"} {
		if strings.Contains(string(first), forbidden) {
			t.Errorf("the sidecar carries %q, which changes every pass", forbidden)
		}
	}
}

// Somebody else's file is refused rather than misread. Without this FL would
// eventually read its own projection back as though a third party had stated it,
// which is the loop the task names — and it would also read an Audiobookshelf
// metadata.json as its own.
func TestParseRefusesAFileWeDidNotWrite(t *testing.T) {
	calibre := `<?xml version="1.0"?><package xmlns="http://www.idpf.org/2007/opf" version="2.0">` +
		`<metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>Roughing It</dc:title>` +
		`<meta name="calibre:series" content="Tom Sawyer"/></metadata></package>`
	if _, err := Parse([]byte(calibre)); !errors.Is(err, ErrNotOurs) {
		t.Errorf("a Calibre OPF parsed as ours: %v", err)
	}
	other := strings.Replace(calibre, "</metadata>",
		`<meta name="fabledlibrarian:record" content="{&#34;writer&#34;:&#34;somethingelse&#34;}"/></metadata>`, 1)
	if _, err := Parse([]byte(other)); !errors.Is(err, ErrNotOurs) {
		t.Error("another writer's record parsed as ours")
	}
	// A FUTURE schema is refused and a past one is not. Misreading a migration is
	// worse than declining it.
	future := aBook()
	future.Schema = Schema + 1
	data, _ := Render(future)
	if _, err := Parse(data); err == nil {
		t.Error("a newer schema parsed without complaint")
	}
	old := aBook()
	old.Schema = 0
	data, _ = Render(old)
	if _, err := Parse(data); err != nil {
		t.Errorf("an older schema was refused: %v", err)
	}
}

// THE IDEMPOTENCE, end to end against a real directory. The mtime is checked
// rather than only the return value, because "Unchanged" is a claim about the
// disk and the point of the whole mechanism is that the file is left alone.
func TestWritingTheSameSidecarTwiceTouchesNothing(t *testing.T) {
	dir := t.TempDir()
	b := aBook()

	if out, err := Write(dir, b); err != nil || out != Wrote {
		t.Fatalf("first write = %q, %v; want wrote", out, err)
	}
	before, err := os.Stat(filepath.Join(dir, Name))
	if err != nil {
		t.Fatalf("stat: %v", err)
	}

	if out, err := Write(dir, b); err != nil || out != Unchanged {
		t.Fatalf("second write = %q, %v; want unchanged", out, err)
	}
	after, err := os.Stat(filepath.Join(dir, Name))
	if err != nil {
		t.Fatalf("stat again: %v", err)
	}
	if !after.ModTime().Equal(before.ModTime()) {
		t.Error("the file was rewritten although nothing changed")
	}

	// And a real change DOES write, or the comparison would be a way of never
	// updating anything.
	b.Title = "Roughing It (Revised)"
	if out, err := Write(dir, b); err != nil || out != Wrote {
		t.Fatalf("changed write = %q, %v; want wrote", out, err)
	}
	got, err := Read(dir)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if got.Title != "Roughing It (Revised)" {
		t.Errorf("title on disk = %q, want the new one", got.Title)
	}
}

// NOTHING PARTLY WRITTEN IS EVER VISIBLE, and no debris is left behind. A sidecar
// is what gets read when nothing else is running, so a truncated one is the worst
// state it could be found in — which is why the write goes through a temp file
// and a rename rather than truncating in place.
func TestAWrittenSidecarLeavesNoTemporaryFiles(t *testing.T) {
	dir := t.TempDir()
	if _, err := Write(dir, aBook()); err != nil {
		t.Fatalf("write: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != Name {
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Errorf("the folder holds %v, want only %s", names, Name)
	}
	// Readable by somebody other than the writer, or it is no use to the tool
	// that comes after us.
	info, err := entries[0].Info()
	if err != nil {
		t.Fatalf("info: %v", err)
	}
	if info.Mode().Perm()&0o044 == 0 {
		t.Errorf("mode is %v, which nobody else can read", info.Mode().Perm())
	}
}

// An unreadable existing file is an ERROR, not an invitation to overwrite it.
// A media mount's permissions can be wrong.
func TestWriteRefusesRatherThanClobberingWhatItCannotRead(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, Name)
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatalf("stage: %v", err)
	}
	// A directory where the file should be reads as an error rather than as
	// absent — the same shape as a permission failure, and reproducible without
	// needing to drop privileges.
	if _, err := Write(dir, aBook()); err == nil {
		t.Error("write reported success over something it could not read")
	}
}

func TestReadSaysWhenThereIsNoSidecarAtAll(t *testing.T) {
	if _, err := Read(t.TempDir()); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("reading an undescribed folder = %v, want a not-exist error", err)
	}
}

// The sidecar must never overwrite the Audiobookshelf metadata.json the scanner
// reads as another program's description of the book.
func TestTheSidecarIsNotNamedMetadataJSON(t *testing.T) {
	if Name == "metadata.json" {
		t.Fatal("the sidecar would overwrite the Audiobookshelf hand-off the scanner reads")
	}
}

// Other programs read the standard fields, so they are pinned in the spelling
// those programs match on: dc: prefixes, opf:role "aut" and "nrt", ISBN in
// upper case, and calibre:series_index directly after calibre:series.
func TestTheOPFSpeaksCalibresVocabulary(t *testing.T) {
	data, err := Render(aBook())
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	s := string(data)
	for _, want := range []string{
		`<dc:title>Roughing It</dc:title>`,
		`<dc:creator opf:role="aut">Mark Twain</dc:creator>`,
		`<dc:creator opf:role="nrt">Avery Stone</dc:creator>`,
		`<dc:identifier opf:scheme="ISBN">9780000000040</dc:identifier>`,
		`<dc:identifier opf:scheme="HARDCOVER">1234</dc:identifier>`,
		`<meta name="calibre:series" content="Tom Sawyer"></meta>` + "\n    " +
			`<meta name="calibre:series_index" content="5"></meta>`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("the OPF lacks %s:\n%s", want, s)
		}
	}
}

// The scanner reads Librarian's OPF as a package document, recognises it as
// Librarian's own, and finds in it what other programs would.
func TestTheScannerReadsTheOPFAsOurOwn(t *testing.T) {
	dir := t.TempDir()
	if _, err := Write(dir, aBook()); err != nil {
		t.Fatalf("write: %v", err)
	}
	got, err := scanner.ReadPackageFile(filepath.Join(dir, Name))
	if err != nil {
		t.Fatalf("scanner read: %v", err)
	}
	if !got.OwnRecord {
		t.Error("the scanner did not recognise our own OPF")
	}
	if got.Title != "Roughing It" || strings.Join(got.Creators, ",") != "Mark Twain" ||
		strings.Join(got.Narrators, ",") != "Avery Stone" ||
		got.Series != "Tom Sawyer" || got.SeriesIndex != "5" ||
		strings.Join(got.ISBNs, ",") != "9780000000040" {
		t.Errorf("scanner read = %+v", got)
	}
}

// Writing the OPF retires our own JSON sidecar in that folder, and leaves a
// file of that name alone when some other program wrote it.
func TestWritingTheOPFRemovesOurOldJSONSidecar(t *testing.T) {
	ours, err := json.Marshal(aBook())
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	legacy := filepath.Join(dir, LegacyName)
	if err := os.WriteFile(legacy, ours, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Write(dir, aBook()); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := os.Stat(legacy); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("our old sidecar is still there: %v", err)
	}

	dir = t.TempDir()
	legacy = filepath.Join(dir, LegacyName)
	if err := os.WriteFile(legacy, []byte(`{"writer":"somethingelse"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Write(dir, aBook()); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := os.Stat(legacy); err != nil {
		t.Errorf("another program's file was removed: %v", err)
	}
}

// calibreOPF is a metadata.opf as Calibre writes it: another program's file,
// with values that differ from the catalogue's.
const calibreOPF = `<?xml version='1.0' encoding='utf-8'?>
<package xmlns="http://www.idpf.org/2007/opf" unique-identifier="uuid_id" version="2.0">
    <metadata xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:opf="http://www.idpf.org/2007/opf">
        <dc:identifier opf:scheme="calibre" id="calibre_id">7</dc:identifier>
        <dc:identifier opf:scheme="ISBN">9780000000999</dc:identifier>
        <dc:title>Roughing It, as Calibre has it</dc:title>
        <dc:creator opf:file-as="Twain, Mark" opf:role="aut">Mark Twain</dc:creator>
        <dc:language>eng</dc:language>
    </metadata>
</package>
`

// Another program's metadata.opf is never replaced: what it lacks is added
// before its closing metadata tag, and every byte already in it stays —
// including values the catalogue disagrees with. A second write adds nothing,
// and the file stays that program's.
func TestAnotherProgramsOPFOnlyGainsWhatItLacks(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, Name)
	if err := os.WriteFile(path, []byte(calibreOPF), 0o644); err != nil {
		t.Fatal(err)
	}

	if out, err := Write(dir, aBook()); err != nil || out != Wrote {
		t.Fatalf("write = %q, %v; want wrote", out, err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	head, tail, _ := strings.Cut(calibreOPF, "    </metadata>")
	if !strings.HasPrefix(string(got), head) || !strings.HasSuffix(string(got), "    </metadata>"+tail) {
		t.Fatalf("the file's own bytes changed:\n%s", got)
	}
	added := strings.TrimSuffix(strings.TrimPrefix(string(got), head), "    </metadata>"+tail)
	for _, want := range []string{`opf:role="nrt"`, `opf:scheme="HARDCOVER">1234<`, `name="calibre:series" content="Tom Sawyer"`} {
		if !strings.Contains(added, want) {
			t.Errorf("added %q, want it to include %s", added, want)
		}
	}
	// What the file already states, it keeps: no second title, author,
	// language or ISBN, and nothing of Librarian's own.
	for _, never := range []string{"<dc:title>", `opf:role="aut"`, "<dc:language>", `opf:scheme="ISBN"`, `opf:scheme="uuid"`, producer, "fabledlibrarian:record"} {
		if strings.Contains(added, never) {
			t.Errorf("added %q, which holds %s", added, never)
		}
	}

	if out, err := Write(dir, aBook()); err != nil || out != Unchanged {
		t.Errorf("second write = %q, %v; want unchanged", out, err)
	}
	if again, _ := os.ReadFile(path); string(again) != string(got) {
		t.Error("a second write changed the file")
	}
	if _, err := Read(dir); !errors.Is(err, ErrNotOurs) {
		t.Errorf("read = %v; the file is still another program's", err)
	}
}

// An OPF whose shape nothing can be added to safely — here, no dc prefix
// declared — is left exactly as it is, and the write says why.
func TestAnOPFNothingCanBeAddedToIsLeftAlone(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, Name)
	odd := `<?xml version="1.0"?><package><metadata><dc:title>x</dc:title></metadata></package>`
	if err := os.WriteFile(path, []byte(odd), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Write(dir, aBook()); !errors.Is(err, ErrNotMergeable) {
		t.Errorf("write = %v, want ErrNotMergeable", err)
	}
	if got, _ := os.ReadFile(path); string(got) != odd {
		t.Errorf("the file changed: %s", got)
	}
}
