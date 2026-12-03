package ingest

import (
	"context"
	"testing"

	"github.com/Fabled-Sword/librarian/internal/grouping"
	"github.com/Fabled-Sword/librarian/internal/scanner"
)

func file(path string, dur float64, title string) grouping.File {
	return grouping.File{
		Path: path, ContentHash: path, DurationSeconds: dur,
		Tags: grouping.Tags{Title: title},
	}
}

func assembly(files ...grouping.File) grouping.Assembly {
	return grouping.Assembly{Ordered: files}
}

func TestChaptersFromTheSidecar(t *testing.T) {
	d := scanner.DirectoryScan{
		Dir: "Edgar Rice Burroughs/The Monster Men/1 - The Monster Men (2012)",
		Sidecar: &scanner.Sidecar{
			Title: "The Monster Men",
			Chapters: []scanner.SidecarChapter{
				{Start: 0, End: 1200, Title: "Prologue"},
				{Start: 1200, End: 3600, Title: "Chapter One"},
			},
		},
	}
	got := chapterSpecs(d, assembly(file("01.m4b", 3600, "")))
	if len(got) != 2 {
		t.Fatalf("got %d chapters, want 2", len(got))
	}
	if got[0].Title != "Prologue" || got[1].Start != 1200 || got[1].End != 3600 {
		t.Errorf("sidecar chapters not carried through: %+v", got)
	}
}

// THE LYING SIDECAR, again. A fair share of ebook sidecars name a different
// book than their own directory, and one of those can carry a whole chapter
// list for a novel these files are not.
func TestChaptersIgnoreASidecarAboutADifferentBook(t *testing.T) {
	d := scanner.DirectoryScan{
		Dir: "Edgar Rice Burroughs/The Outlaw of Torn/1 - The Outlaw of Torn (2009)",
		Sidecar: &scanner.Sidecar{
			Title:    "Some Entirely Other Novel",
			Chapters: []scanner.SidecarChapter{{Start: 0, End: 900, Title: "Not This Book"}},
		},
	}
	got := chapterSpecs(d, assembly(file("01.mp3", 600, "One"), file("02.mp3", 600, "Two")))

	for _, c := range got {
		if c.Title == "Not This Book" {
			t.Fatal("took the chapter list off a sidecar naming a different book")
		}
	}
	// It falls through to the files, which is the honest answer.
	if len(got) != 2 || got[0].Title != "One" {
		t.Errorf("expected chapters derived from the files, got %+v", got)
	}
}

// An untitled sidecar cannot contradict anything, so it is trusted — the same
// rule SidecarIsAboutThisBook applies to identifiers.
func TestChaptersFromAnUntitledSidecar(t *testing.T) {
	d := scanner.DirectoryScan{
		Dir:     "Author/Book",
		Sidecar: &scanner.Sidecar{Chapters: []scanner.SidecarChapter{{Start: 0, End: 60, Title: "One"}}},
	}
	got := chapterSpecs(d, assembly(file("a.mp3", 60, "")))
	if len(got) != 1 || got[0].Title != "One" {
		t.Errorf("an untitled sidecar's chapters should be used, got %+v", got)
	}
}

// The layout most of this library is in: the files ARE the chapters.
func TestChaptersDerivedFromFilesAccumulate(t *testing.T) {
	got := chapterSpecs(scanner.DirectoryScan{Dir: "Author/Book"}, assembly(
		file("01.mp3", 100, "The Lad and the Lion"),
		file("02.mp3", 250, ""),
		file("03.mp3", 50.5, "Epilogue"),
	))
	if len(got) != 3 {
		t.Fatalf("got %d chapters, want 3", len(got))
	}
	// Offsets are from the start of the BOOK, so each one begins where the
	// previous ended. Getting this wrong is a chapter menu that walks further
	// out of step with every entry.
	want := []struct {
		title      string
		start, end float64
	}{
		{"The Lad and the Lion", 0, 100},
		{"02", 100, 350}, // no title tag: the filename, minus its extension
		{"Epilogue", 350, 400.5},
	}
	for i, w := range want {
		if got[i].Title != w.title || got[i].Start != w.start || got[i].End != w.end {
			t.Errorf("chapter %d = %+v, want %v", i, got[i], w)
		}
	}
}

// One chapter spanning the whole book tells a listener nothing.
func TestASingleFileGetsNoDerivedChapters(t *testing.T) {
	if got := chapterSpecs(scanner.DirectoryScan{Dir: "Author/Book"}, assembly(file("book.m4b", 43500, "The Monster Men"))); got != nil {
		t.Errorf("got %+v, want no chapters for a single file", got)
	}
}

// Chapter marks that drift are worse than none — you stop trusting the ones
// that are right.
func TestOneMissingDurationAbandonsTheWholeDerivation(t *testing.T) {
	got := chapterSpecs(scanner.DirectoryScan{Dir: "Author/Book"}, assembly(
		file("01.mp3", 100, "One"),
		file("02.mp3", 0, "Two"), // unprobed
		file("03.mp3", 100, "Three"),
	))
	if got != nil {
		t.Errorf("got %+v, want nothing — every offset after the gap would be wrong", got)
	}
}

// ---------------------------------------------------------------- the write

// chapterProvenance is every source ingest recorded for the chapters field.
func chapterProvenance(q *fakeQ) []string {
	var out []string
	for _, p := range q.provenance {
		if p.FieldName == "chapters" {
			out = append(out, p.SourceKind)
		}
	}
	return out
}

// WHAT THESE CHAPTERS ARE WORTH, recorded beside them.
//
// This was missing, and it mattered: the rows existed with no source at all, so
// the only provider that knows a recording's real chapter names had nothing to
// outrank. `field_priorities` ranks chapters audnexus 1 against filetag 2
// — a ranking that can only be applied to a write that says which it is.
func TestChaptersWrittenFromTheFilesSayTheyCameFromTheFiles(t *testing.T) {
	q := &fakeQ{}
	d := sampleDir()

	if _, err := newIngester(q).IngestDirectory(context.Background(), d, grouping.Assemble(d.Candidate())); err != nil {
		t.Fatalf("ingest: %v", err)
	}

	if len(q.chapters) == 0 {
		t.Fatal("wrote no chapters at all")
	}
	if got := chapterProvenance(q); len(got) != 1 || got[0] != "filetag" {
		t.Errorf("chapters provenance = %v, want exactly [filetag]", got)
	}
}

// AND THE RANKING CAN REFUSE IT. A person who fixed this list said so, and
// Audnexus's names outrank a file tag — so a rescan finding the same files must
// not write over either, and must not stamp itself as the source of a list it
// did not write.
func TestChaptersTheRankingRefusesAreNotWritten(t *testing.T) {
	q := &fakeQ{chaptersRefused: true}
	d := sampleDir()

	if _, err := newIngester(q).IngestDirectory(context.Background(), d, grouping.Assemble(d.Candidate())); err != nil {
		t.Fatalf("ingest: %v", err)
	}

	if len(q.chapters) != 0 {
		t.Errorf("wrote %d chapters over a refused field", len(q.chapters))
	}
	if got := chapterProvenance(q); len(got) != 0 {
		t.Errorf("stamped %v on a list it did not write", got)
	}
	// The rest of the book still landed: a refused field is not a failed
	// ingest, which is the whole posture of this file.
	if len(q.editions) != 1 {
		t.Errorf("wrote %d editions, want the book itself ingested anyway", len(q.editions))
	}
}

// A disc set with a cue sheet per disc: each disc's tracks, offset by
// where the disc starts in the book.
func TestChaptersFromCueSheets(t *testing.T) {
	d := scanner.DirectoryScan{CueSheets: []scanner.CueSheet{
		{Files: []scanner.CueFile{{Name: "Book [CD1].wav", Tracks: []scanner.CueTrack{{Title: "One", Start: 0}, {Title: "Two", Start: 100}}}}},
		{Files: []scanner.CueFile{{Name: "Book [CD2].wav", Tracks: []scanner.CueTrack{{Title: "Three", Start: 0}, {Title: "Four", Start: 50}}}}},
	}}
	a := assembly(file("B/Book [CD1].flac", 300, ""), file("B/Book [CD2].flac", 200, ""),
		grouping.File{Path: "B/Supplement/outtakes.mp3", DurationSeconds: 60, Bonus: true})
	got := chapterSpecs(d, a)
	want := []chapterSpec{
		{"One", 0, 100}, {"Two", 100, 300}, {"Three", 300, 350}, {"Four", 350, 500},
	}
	if len(got) != len(want) {
		t.Fatalf("chapters = %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("chapter %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

// Without a cue, a bonus file is still not a chapter of the book.
func TestABonusFileIsNotAChapter(t *testing.T) {
	a := assembly(file("B/1.mp3", 10, "One"), file("B/2.mp3", 10, "Two"),
		grouping.File{Path: "B/Bonus/x.mp3", DurationSeconds: 5, Bonus: true, Tags: grouping.Tags{Title: "X"}})
	if got := chapterSpecs(scanner.DirectoryScan{}, a); len(got) != 2 {
		t.Errorf("chapters = %+v", got)
	}
}
