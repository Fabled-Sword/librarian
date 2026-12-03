package grouping

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

// When a FACT settles togetherness, the weak signals stop objecting. A folder
// with one release name, one album and one technical profile can still carry a
// duplicate track number and files that arrived months apart. Both objections
// are about the tags, not the book, and are not a question for a person.

// namedRelease builds a directory whose files all name one release, with two
// tag defects: a duplicate track number and mtimes months apart.
func namedRelease(t *testing.T) Candidate {
	t.Helper()
	const dir = "Robert Louis Stevenson/Pirate Tales/3 - Kidnapped (2013)"
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	c := Candidate{Dir: dir}
	for i := 1; i <= 8; i++ {
		track := i
		if i == 8 {
			// The duplicate.
			track = 1
		}
		c.Files = append(c.Files, File{
			ID:   dir + "/f" + strconv.Itoa(i),
			Path: dir + "/3 - Pirate Tales - Robert Louis Stevenson - Kidnapped (" + strconv.Itoa(i) + ").m4b",
			// Months apart, as a book acquired in pieces really is.
			ModTime:         start.Add(time.Duration(i) * 400 * time.Hour),
			SizeBytes:       10 << 20,
			DurationSeconds: 3600,
			Codec:           "mp4",
			SampleRate:      44100,
			Channels:        2,
			ContentHash:     "hash-" + strconv.Itoa(i),
			Tags:            Tags{Album: "Kidnapped", Track: strconv.Itoa(track)},
		})
	}
	return c
}

func signalNamed(a Assembly, name string) SignalResult {
	for _, s := range a.Signals {
		if s.Name == name {
			return s
		}
	}
	return SignalResult{}
}

func TestUntidyTagsDoNotBlockANamedRelease(t *testing.T) {
	a := Assemble(namedRelease(t))

	if got := signalNamed(a, "release_naming"); got.Verdict != Agree || !got.Complete {
		t.Fatalf("release_naming = %s complete=%v; this test rests on that fact being present: %s",
			got.Verdict, got.Complete, got.Observation)
	}
	for _, name := range []string{"track_completeness", "mtime_clustering"} {
		got := signalNamed(a, name)
		if got.Verdict != Silent {
			t.Errorf("%s = %s, want silent once every file names the same release: %s",
				name, got.Verdict, got.Observation)
		}
		// The observation SURVIVES: a reader of a confirmed book should still
		// be able to see that the track numbers are duplicated.
		if !strings.Contains(got.Observation, "not compared") {
			t.Errorf("%s observation lost its reason: %q", name, got.Observation)
		}
	}
	if a.Disposition != DispositionConfirm {
		t.Errorf("disposition = %s at %.4f (evidence %.2f); one release name, one album and one "+
			"codec is not a question about untidy track tags",
			a.Disposition, a.Confidence, a.EvidenceWeight)
	}
}

// THE CONTROL. Without a completing fact, the same track defect must
// still dissent — a duplicate track 1 is how several books in one folder show
// up, and this narrowing must not reach that case.
func TestWithoutAFactUntidyTagsStillDissent(t *testing.T) {
	c := namedRelease(t)
	// Two different release names, so naming dissents and completes nothing.
	c.Files[0].Path = c.Dir + "/1 - Pirate Tales - Robert Louis Stevenson - Treasure Island (1).m4b"

	a := Assemble(c)
	if got := signalNamed(a, "release_naming"); got.Complete {
		t.Fatal("the control still produced a completing release name; it is not testing what it claims")
	}
	if got := signalNamed(a, "track_completeness"); got.Verdict != Dissent {
		t.Errorf("track_completeness = %s, want dissent with no fact to answer it: %s",
			got.Verdict, got.Observation)
	}
	if a.Disposition != DispositionReview {
		t.Errorf("disposition = %s at %.4f; two release names and a duplicate track number is a "+
			"real question", a.Disposition, a.Confidence)
	}
}

// The other control: what a named release does NOT answer. A second album inside
// it is how a stray file from another edition announces itself, and it still
// reaches a person.
func TestASecondAlbumInsideANamedReleaseStillAsks(t *testing.T) {
	c := namedRelease(t)
	// TRUNCATED, and that detail is the whole case. A closed `(Unabridged)` is
	// an edition suffix NormalizeTitle strips on purpose (TestNormalizeTitle),
	// so an ordinary book cannot dissent against itself. A tag cut off
	// mid-word, "(Unabrid", matches no suffix pattern and so names a second
	// album.
	for i := range c.Files {
		if strings.HasSuffix(c.Files[i].Path, "(4).m4b") {
			c.Files[i].Tags.Album = "Kidnapped (Unabrid"
		}
	}

	a := Assemble(c)
	if got := signalNamed(a, "album_consistency"); got.Verdict != Dissent {
		t.Fatalf("album_consistency = %s; this test rests on the album disagreeing: %s",
			got.Verdict, got.Observation)
	}
	if a.Disposition != DispositionReview {
		t.Errorf("disposition = %s at %.4f — a folder holding two albums is a stray file from "+
			"another edition, and a shared release name does not answer that",
			a.Disposition, a.Confidence)
	}
}
