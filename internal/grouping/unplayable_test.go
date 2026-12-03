package grouping

import (
	"strconv"
	"testing"
	"time"
)

// A file that holds no audio is not evidence about the book. A folder of one rip
// plus a fragment of another edition and a stub, neither of which can be
// probed, would otherwise show a second album, a second technical profile, a
// duplicate track number and a long mtime spread: four dissents from one disk
// defect.

const londonDir = "Jack London/The Call of the Wild/5 - The Valley of the Moon (2015)"

// londonFolder is that folder: `good` playable files of one rip, plus the two
// strays, which carry a codec from their extension and nothing else.
func londonFolder(good int) Candidate {
	start := time.Date(2026, 8, 14, 10, 3, 0, 0, time.UTC)
	c := Candidate{Dir: londonDir, StatedRuntimeSeconds: 41111}
	name := func(n string) string {
		return londonDir + "/5 - The Call of the Wild - Jack London - The Valley of the Moon (2015) " + n + ".mp3"
	}
	for i := 1; i <= good; i++ {
		c.Files = append(c.Files, File{
			ID: "good-" + strconv.Itoa(i), Path: name("(" + strconv.Itoa(i) + ")"),
			ContentHash: "good-" + strconv.Itoa(i),
			ModTime:     start.Add(time.Duration(i) * time.Second),
			SizeBytes:   20 << 20, DurationSeconds: 2600, Codec: "mp3",
			SampleRate: 22050, Channels: 1,
			Tags: Tags{Album: "The Valley of the Moon", Track: strconv.Itoa(i)},
		})
	}
	// A fragment of another edition: a duplicate track number, a different
	// album, a day earlier, and no readable audio.
	c.Files = append(c.Files, File{
		ID: "fragment", Path: name("(8)"), ContentHash: "fragment",
		ModTime: start.Add(-33 * time.Hour), SizeBytes: 12 << 20,
		Codec: "mp3",
		Tags:  Tags{Album: "The Valley of the Moon (Unabridged)", Track: "1"},
	})
	// A stub, with the album tag cut off mid-word — which is why normalisation
	// cannot fold it into the others.
	c.Files = append(c.Files, File{
		ID: "stub", Path: name(""), ContentHash: "stub",
		ModTime: start.Add(-32 * time.Hour), SizeBytes: 1 << 20,
		Codec: "mp3",
		Tags:  Tags{Album: "The Valley of the Moon (Unabrid", Track: "1"},
	})
	return c
}

func rolesByHash(a Assembly) map[string]string {
	out := map[string]string{}
	for i, f := range a.Ordered {
		role := RoleContent
		if a.Roles != nil {
			role = a.Roles[i]
		}
		out[f.ContentHash] = role
	}
	return out
}

func TestAStrayThatHoldsNoAudioDoesNotOutvoteTheBook(t *testing.T) {
	a := Assemble(londonFolder(15))

	if len(a.Unplayable) != 2 {
		t.Fatalf("ejected %d files, want the 2 that hold no audio", len(a.Unplayable))
	}
	// STILL CATALOGUED. All 17 keep a member row, so a person can see them
	// on the book's page and decide what to do with the files themselves.
	if len(a.Ordered) != 17 {
		t.Errorf("Ordered holds %d files, want all 17 — ejected from the signals, not from the book",
			len(a.Ordered))
	}
	roles := rolesByHash(a)
	for _, hash := range []string{"fragment", "stub"} {
		if roles[hash] != RoleUnplayable {
			t.Errorf("%s is filed as %q, want %q", hash, roles[hash], RoleUnplayable)
		}
	}
	if roles["good-1"] != RoleContent {
		t.Errorf("a playable file is filed as %q, want content", roles["good-1"])
	}

	for _, s := range a.Signals {
		if s.Verdict == Dissent {
			t.Errorf("%s still dissents once the strays are out: %s", s.Name, s.Observation)
		}
	}
	if a.Disposition != DispositionConfirm {
		t.Errorf("disposition = %s at %.4f (evidence %.2f); 15 files agreeing on their release "+
			"name, album, codec and track run is not a question",
			a.Disposition, a.Confidence, a.EvidenceWeight)
	}
}

// THE CONTROL. A directory whose every file is unreadable has no
// book in it to confirm, so nothing is ejected and a person still looks.
func TestAFolderOfNothingButUnplayableFilesStillAsks(t *testing.T) {
	a := Assemble(londonFolder(0))

	if len(a.Unplayable) != 0 {
		t.Errorf("ejected %d of %d files; with nothing playable left there is no book to score",
			len(a.Unplayable), len(a.Ordered))
	}
	if a.Disposition != DispositionReview {
		t.Errorf("disposition = %s at %.4f — a folder holding no readable audio at all is a "+
			"question, not a book to confirm", a.Disposition, a.Confidence)
	}
	// And said: nothing here plays.
	if len(a.NothingPlays) != 2 {
		t.Errorf("NothingPlays names %d files, want both", len(a.NothingPlays))
	}
}

// A FILE OF ZEROS IS UNPLAYABLE WHATEVER ITS HEADER SAYS. A download that kept
// only its first megabyte still probes as a full-length file; the rest was
// never fetched.
func TestAHollowFileIsUnplayableThoughItProbes(t *testing.T) {
	c := londonFolder(15)
	for i := range c.Files {
		if c.Files[i].ContentHash == "good-3" {
			c.Files[i].Hollow = true
		}
	}
	a := Assemble(c)
	if roles := rolesByHash(a); roles["good-3"] != RoleUnplayable || len(a.Unplayable) != 3 {
		t.Errorf("good-3 filed as %q with %d unplayable; want it unplayable beside the 2 strays",
			roles["good-3"], len(a.Unplayable))
	}
	if len(a.NothingPlays) != 0 {
		t.Errorf("NothingPlays = %d with 14 files that play", len(a.NothingPlays))
	}
}

// The other control: ejecting the dead files must not swallow a real
// disagreement among the live ones.
func TestARealDisagreementAmongPlayableFilesStillAsks(t *testing.T) {
	c := londonFolder(15)
	for i := range c.Files {
		if c.Files[i].ContentHash == "good-4" {
			// A second technical profile among files that DO play — a stray
			// from another rip rather than a broken download.
			c.Files[i].SampleRate = 44100
			c.Files[i].Channels = 2
		}
	}

	a := Assemble(c)
	if got := signalNamed(a, "technical_profile"); got.Verdict != Dissent {
		t.Fatalf("technical_profile = %s; this test rests on it disagreeing: %s",
			got.Verdict, got.Observation)
	}
	if a.Disposition != DispositionReview {
		t.Errorf("disposition = %s at %.4f — two encodings among playable files is a real "+
			"question and must still reach a person", a.Disposition, a.Confidence)
	}
}
