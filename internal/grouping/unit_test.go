package grouping

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNaturalLess(t *testing.T) {
	// The shape of nearly every multi-file audiobook, and the reason lexical
	// order is wrong for every multi-file book in it.
	ordered := []string{
		"Book (1).mp3", "Book (2).mp3", "Book (9).mp3", "Book (10).mp3",
		"Book (99).mp3", "Book (100).mp3", "Book (416).mp3",
	}
	for i := 0; i+1 < len(ordered); i++ {
		if !NaturalLess(ordered[i], ordered[i+1]) {
			t.Errorf("%q should sort before %q", ordered[i], ordered[i+1])
		}
		if NaturalLess(ordered[i+1], ordered[i]) {
			t.Errorf("%q must not sort before %q", ordered[i+1], ordered[i])
		}
	}
	cases := []struct {
		a, b string
		less bool
	}{
		{"Part 01.mp3", "Part 2.mp3", true}, // zero-padded vs not
		{"Part 2.mp3", "Part 01.mp3", false},
		{"CD1/track.mp3", "CD2/track.mp3", true},
		{"a.mp3", "B.mp3", true},          // case-insensitive
		{"track.mp3", "track.mp3", false}, // equal
		{"", "a", true},
		{"Disc 1 Track 10.mp3", "Disc 1 Track 9.mp3", false},
		{"Disc 2 Track 1.mp3", "Disc 10 Track 1.mp3", true},
		// A digit run far past int64. Compared as digits, so it must not
		// overflow into a wrong answer.
		{"x99999999999999999999999.mp3", "x999999999999999999999999.mp3", true},
	}
	for _, c := range cases {
		if got := NaturalLess(c.a, c.b); got != c.less {
			t.Errorf("NaturalLess(%q, %q) = %v, want %v", c.a, c.b, got, c.less)
		}
	}
}

func TestNormalizeTitle(t *testing.T) {
	cases := []struct{ a, b string }{
		// A real near-miss inside one directory.
		{"The Valley of the Moon", "The Valley of the Moon (Unabridged)"},
		// Two series directories that differ only by apostrophe shape.
		{"Alice's Adventures in Wonderland", "Alice’s Adventures in Wonderland"},
		{"The Outlaw of Torn", "The Outlaw of Torn [Dramatized Adaptation]"},
		{"The Monster Men", "the monster men"},
		{"A Princess of Mars", "Princess of Mars"},
	}
	for _, c := range cases {
		if NormalizeTitle(c.a) != NormalizeTitle(c.b) {
			t.Errorf("NormalizeTitle(%q)=%q != NormalizeTitle(%q)=%q",
				c.a, NormalizeTitle(c.a), c.b, NormalizeTitle(c.b))
		}
	}
	// Distinct books must stay distinct — normalisation that folds everything
	// together is worse than none.
	if NormalizeTitle("The Beasts of Tarzan") == NormalizeTitle("Tarzan of the Apes") {
		t.Error("normalisation collapsed two different titles")
	}
	if NormalizeTitle("The Monster Men") == NormalizeTitle("The Monster Men - Part 1") {
		t.Error("a part label must not normalise away into the whole")
	}
}

func TestNormalizePerson(t *testing.T) {
	same := [][2]string{
		{"Burroughs, Edgar Rice", "Edgar Rice Burroughs"},
		{"Merritt, Abraham", "Abraham Merritt"},
		{"London, Jack", "Jack London"},
		{"Morgan  Ash", "Morgan Ash"}, // doubled space, as FLAC tags carry it
		// A series welded onto the author by the folder name, from the shelf.
		{"Twain, Mark - Tom Sawyer 05", "Mark Twain"},
		{"Hyne, C. J. Cutcliffe", "C. J. Cutcliffe Hyne"},
	}
	for _, c := range same {
		if NormalizePerson(c[0]) != NormalizePerson(c[1]) {
			t.Errorf("NormalizePerson(%q)=%q != NormalizePerson(%q)=%q",
				c[0], NormalizePerson(c[0]), c[1], NormalizePerson(c[1]))
		}
	}
	// The directory name that welds a role onto the author must NOT be read as
	// an inverted name.
	if NormalizePerson("Maurice Leblanc, Alexander Teixeira de Mattos - translator") ==
		NormalizePerson("Alexander Teixeira de Mattos Maurice Leblanc") {
		t.Error("a welded-on role was mistaken for a Lastname, Firstname inversion")
	}
}

func TestPartOf(t *testing.T) {
	cases := []struct {
		in          string
		part, total int
		ok          bool
	}{
		{"1, part 2 - A Princess of Mars (2 of 3) (2014)", 2, 3, true},
		{"The Beasts of Tarzan (5 of 6) [Dramatized Adaptation]", 5, 6, true},
		{"A Princess of Mars", 0, 0, false},
		{"The Monster Men (2007)", 0, 0, false},
		{"Something (1 of 1)", 0, 0, false}, // a whole, not a part
		{"Something (4 of 3)", 0, 0, false}, // nonsense, declined
	}
	for _, c := range cases {
		p, tot, ok := PartOf(c.in)
		if ok != c.ok || p != c.part || tot != c.total {
			t.Errorf("PartOf(%q) = (%d,%d,%v), want (%d,%d,%v)",
				c.in, p, tot, ok, c.part, c.total, c.ok)
		}
	}
}

func TestSilentSignalsDoNotDilute(t *testing.T) {
	// Two files with a consistent album and complete tracks, nothing else
	// probed. Album + track + mtime + directory = 0.65 of applicable weight,
	// which clears the floor, and all of it agrees.
	now := time.Now()
	c := Candidate{
		Dir: "Author/Book",
		Files: []File{
			{Path: "b (1).mp3", ModTime: now, Tags: Tags{Album: "Book", Track: "1/2"}},
			{Path: "b (2).mp3", ModTime: now, Tags: Tags{Album: "Book", Track: "2/2"}},
		},
	}
	a := Assemble(c)
	if a.Disposition != DispositionConfirm {
		t.Fatalf("confirm expected, got %s at %.2f (evidence %.2f)", a.Disposition, a.Confidence, a.EvidenceWeight)
	}
	if a.Confidence != 1.0 {
		t.Errorf("unprobed-but-agreeing should score 1.0, got %.2f", a.Confidence)
	}
	for _, s := range a.Signals {
		if s.Name == "technical_profile" && s.Verdict != Silent {
			t.Errorf("unprobed profile should be silent, was %s", s.Verdict)
		}
	}
}

func TestEvidenceFloorCaps(t *testing.T) {
	// Nothing but a directory and matching mtimes: 0.15 of applicable weight.
	now := time.Now()
	a := Assemble(Candidate{
		Dir:   "Author/Book",
		Files: []File{{Path: "a (1).mp3", ModTime: now}, {Path: "a (2).mp3", ModTime: now}},
	})
	if !a.FloorApplied {
		t.Fatal("the evidence floor should have applied")
	}
	if a.Confidence != CappedConfidence {
		t.Errorf("confidence = %.2f, want the cap %.2f", a.Confidence, CappedConfidence)
	}
	if a.Disposition != DispositionReview {
		t.Errorf("disposition = %s, want review", a.Disposition)
	}
}

func TestProvenIdenticalNeedsOrder(t *testing.T) {
	a := []File{{StreamHash: "x"}, {StreamHash: "y"}}
	b := []File{{StreamHash: "y"}, {StreamHash: "x"}}
	if ok, _ := provenIdentical(a, b); ok {
		t.Error("the same files in a different order are not a proven duplicate")
	}
	if ok, _ := provenIdentical(a, a); !ok {
		t.Error("identical sequences should prove")
	}
	// An empty hash must never match another empty hash — that would make two
	// unfingerprinted books "identical".
	blank := []File{{}, {}}
	if ok, _ := provenIdentical(blank, blank); ok {
		t.Error("files with no fingerprint at all were treated as proven identical")
	}
}

// A folder whose files add up to a whole multiple of the stated runtime looks
// like several books, and goes to a person even when every other signal agrees.
// The control proves nothing but the runtime holds it back, and the margin
// assertion proves the weights still leave room to do it.
func TestRuntimeMultipleForcesReviewOnAnOtherwisePerfectAssembly(t *testing.T) {
	now := time.Now()
	// Three books' worth of audio in one directory, described by a sidecar
	// that states one book's runtime. NO TRACK TAGS: a complete track run
	// settles the runtime question on its own (see
	// TestACompleteTrackRunSettlesTheRuntimeQuestion), and three books in one
	// folder do not share a coherent 1..3 of 3.
	perfect := func(stated float64) Candidate {
		return Candidate{
			Dir:                  "Edgar Rice Burroughs/The Monster Men/1 - The Monster Men (2012)",
			StatedRuntimeSeconds: stated,
			Files: []File{
				{Path: "01.m4b", DurationSeconds: 3600, ModTime: now, Codec: "aac", SampleRate: 44100, Channels: 2,
					Tags: Tags{Album: "The Monster Men", AlbumArtist: "Edgar Rice Burroughs"}},
				{Path: "02.m4b", DurationSeconds: 3600, ModTime: now, Codec: "aac", SampleRate: 44100, Channels: 2,
					Tags: Tags{Album: "The Monster Men", AlbumArtist: "Edgar Rice Burroughs"}},
				{Path: "03.m4b", DurationSeconds: 3600, ModTime: now, Codec: "aac", SampleRate: 44100, Channels: 2,
					Tags: Tags{Album: "The Monster Men", AlbumArtist: "Edgar Rice Burroughs"}},
			},
		}
	}

	// The control, and it has to come first: if this does not confirm then the
	// test below proves nothing, because something other than the runtime
	// would already have been holding it back.
	if a := Assemble(perfect(10800)); a.Disposition != DispositionConfirm || a.Confidence != 1.0 {
		t.Fatalf("with a matching runtime this should confirm at 1.00, got %s at %.2f — "+
			"the assertion below would be meaningless", a.Disposition, a.Confidence)
	}

	a := Assemble(perfect(3600)) // 3x the stated runtime
	if a.Disposition != DispositionReview {
		t.Fatalf("disposition = %s at %.2f, want review — five agreeing signals "+
			"must not outvote a threefold runtime", a.Disposition, a.Confidence)
	}
	if r := signalNamed(a, "runtime_cross_check"); r.Verdict != Dissent {
		t.Fatalf("3x the stated runtime should dissent, got %s (%s)", r.Verdict, r.Observation)
	}
	// It gets there by the sum, not by fiat, so the margin is the property.
	// track_completeness and release_naming are both silent here — bare
	// "01.m4b" names carry neither — so the applicable weight is 0.95 and the
	// agreeing 0.70: 0.737 against a 0.80 threshold. Re-weight anything and
	// this fails rather than silently confirming three books.
	if a.Confidence >= ConfirmThreshold || a.Confidence < 0.7 {
		t.Errorf("confidence = %.4f, want just under %.2f", a.Confidence, ConfirmThreshold)
	}
	// NOT a veto: this signal cannot tell "several books in one folder" from
	// "the chapter list covers part of one", so it does not settle the
	// question by itself.
	if a.VetoedBy != "" {
		t.Errorf("vetoed_by = %q, want none — the runtime check votes, it does not decide", a.VetoedBy)
	}
	// And it offers both readings, because it cannot tell which is true and a
	// person reads this line in the queue.
	runtime := signalNamed(a, "runtime_cross_check")
	if !strings.Contains(runtime.Observation, "either several books share this folder") ||
		!strings.Contains(runtime.Observation, "chapter list covers only part of one") {
		t.Errorf("observation offers one reading, want both: %q", runtime.Observation)
	}
	// The evidence is still reported, because the person opening this in the
	// review queue has to see what every signal said.
	if a.EvidenceWeight == 0 || len(a.Signals) != 7 {
		t.Errorf("evidence weight %.2f across %d signals; the working must survive",
			a.EvidenceWeight, len(a.Signals))
	}
}

// TestRuntimeDissentShortOfAMultipleStillOnlyVotes draws the other edge of the
// line: a runtime that disagrees without looking like several books is
// ordinary evidence, not a veto.
//
// A 1.5x overrun is one book that mis-measured, and its observation must stay
// plain: no talk of several books, because nothing here suggests any.
func TestRuntimeDissentShortOfAMultipleStillOnlyVotes(t *testing.T) {
	now := time.Now()
	c := Candidate{
		Dir:                  "Author/Book",
		StatedRuntimeSeconds: 7200, // 10800/7200 = 1.5x: wrong, but not a multiple
		// Untagged for the same reason as above: a complete track run would
		// stand the runtime check down, and this test is about what the
		// runtime check does when it is the only thing that can speak.
		Files: []File{
			{Path: "01.m4b", DurationSeconds: 3600, ModTime: now, Codec: "aac", SampleRate: 44100, Channels: 2,
				Tags: Tags{Album: "Book", AlbumArtist: "Author"}},
			{Path: "02.m4b", DurationSeconds: 3600, ModTime: now, Codec: "aac", SampleRate: 44100, Channels: 2,
				Tags: Tags{Album: "Book", AlbumArtist: "Author"}},
			{Path: "03.m4b", DurationSeconds: 3600, ModTime: now, Codec: "aac", SampleRate: 44100, Channels: 2,
				Tags: Tags{Album: "Book", AlbumArtist: "Author"}},
		},
	}
	a := Assemble(c)
	if a.VetoedBy != "" {
		t.Errorf("vetoed_by = %q, want no veto at %.1fx", a.VetoedBy, 1.5)
	}
	if a.Disposition != DispositionReview {
		t.Errorf("disposition = %s, want review", a.Disposition)
	}
	if a.Confidence >= ConfirmThreshold {
		t.Errorf("confidence = %.4f has reached the %.2f threshold: a runtime dissent is no longer "+
			"enough to force review on its own, and the weights need revisiting",
			a.Confidence, ConfirmThreshold)
	}
	// And the wording stays plain: 1.5x is one book that mis-measured, so the
	// queue must not float "several books" at a reader who then goes looking
	// for a second one that is not there.
	if r := signalNamed(a, "runtime_cross_check"); strings.Contains(r.Observation, "several books") {
		t.Errorf("1.5x should read as one book mis-measured: %q", r.Observation)
	}
}

// TestNormalizeFiledTitle strips the decoration a DIRECTORY name carries and a
// title does not, so a filed name compares equal to the sidecar's title. The
// stripping is narrow on purpose: a title stripped wrongly matches things it
// should not, which is worse than decoration left on.
func TestNormalizeFiledTitle(t *testing.T) {
	for _, tc := range []struct{ filed, title string }{
		{"1 - The Monster Men (2012)", "The Monster Men"},
		{"11 - The Rectory Umbrella (2020)", "The Rectory Umbrella"},
		{"2 - Through the Looking-Glass (2006)", "Through the Looking-Glass"},
		{"1, part 2 - A Princess of Mars (2014)", "A Princess of Mars"},
		{"0.3; 3.4; 3.5 - Doctor Ox and Other Stories, Volume 2 (2015)", "Doctor Ox and Other Stories, Volume 2"},
		// A RANGE. Without requiring a spaced separator this splits at the
		// first hyphen and yields "2 - Professor Challenger".
		{"1-2 - Professor Challenger (2018)", "Professor Challenger"},
		// A title that is itself a number survives being one.
		{"1 - 1601 (2013)", "1601"},
		// Only a TRAILING year is decoration; one in the middle is title.
		{"1 - 1984 (1949) at Last (2003)", "1984 (1949) at Last"},
		// No decoration: the name is the title.
		{"The Outlaw of Torn", "The Outlaw of Torn"},
		{"Sylvie and Bruno's Fairy Garden - GraphicAudio", "Sylvie and Bruno's Fairy Garden - GraphicAudio"},
		{"Feeding the Mind, and Other Essays", "Feeding the Mind, and Other Essays"},
		{"Through the Looking-Glass and What Alice Found There", "Through the Looking-Glass and What Alice Found There"},
		// A KNOWN LIMIT: a position must start with a digit, so a non-Latin one
		// stays. Widening the rule to "any short run before a spaced dash" would
		// strip the real title of anything filed as "Word - Subtitle".
		{"下 - The Time Machine", "下 - The Time Machine"},
	} {
		if got, want := NormalizeFiledTitle(tc.filed), NormalizeTitle(tc.title); got != want {
			t.Errorf("NormalizeFiledTitle(%q) = %q, want %q (from %q)", tc.filed, got, want, tc.title)
		}
	}
}

// TestNormalizeLanguage folds the spellings a library holds into one code. The
// value arrives from whatever Audiobookshelf, an audiobook manager or an ID3 tag
// wrote, so one library can spell English six ways, and nothing can filter or
// match on that until they are one string.
func TestNormalizeLanguage(t *testing.T) {
	for in, want := range map[string]string{
		// English, spelled every way libraries spell it.
		"en": "en", "English": "en", "eng": "en", "ENG": "en", "en-US": "en", "En": "en", "en-GB": "en",
		// And other languages.
		"es": "es", "Spanish": "es", "pt": "pt", "ru": "ru",
		// Nothing usable. "und" is ISO 639-2 for undetermined and means the
		// same as blank — never a mismatch, so never a false alert.
		"": "", "   ": "", "UND": "", "und": "", "zxx": "", "mul": "",
		// Region and script subtags go; the language is the question.
		"pt_BR": "pt", "zh-Hans": "zh",
		// An unknown code is kept rather than discarded: consistent unknowns
		// still compare correctly against themselves, and discarding one turns
		// a real language into "unknown".
		"xx": "xx",
	} {
		if got := NormalizeLanguage(in); got != want {
			t.Errorf("NormalizeLanguage(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestFiledPositionAndSort covers the half of a filed name StripFiling throws
// away.
func TestFiledPositionAndSort(t *testing.T) {
	for _, tc := range []struct {
		filed string
		want  string
		sort  float64
		ok    bool
	}{
		{"7 - The Polish Jew (2017)", "7", 7, true},
		{"1 - The Monster Men (2012)", "1", 1, true},
		{"18 - Uncle Tom's Cabin (2014)", "18", 18, true},
		// A range is a real filing form and must survive as one — the position
		// column is text precisely so this renders back unflattened.
		{"1-2 - Professor Challenger (2017)", "1-2", 1, true},
		{"0.3; 3.4; 3.5; 3.7; 3.8 - Doctor Ox and Other Stories", "0.3; 3.4; 3.5; 3.7; 3.8", 0.3, true},
		// No position. Stripping a title is worse than keeping decoration, so
		// anything ambiguous comes back empty rather than guessed.
		{"Sylvie and Bruno's Fairy Garden - GraphicAudio", "", 0, false},
		{"The Monster Men", "", 0, false},
	} {
		if got := FiledPosition(tc.filed); got != tc.want {
			t.Errorf("FiledPosition(%q) = %q, want %q", tc.filed, got, tc.want)
		}
		got, ok := PositionSort(tc.want)
		if ok != tc.ok || (ok && got != tc.sort) {
			t.Errorf("PositionSort(%q) = %v,%v want %v,%v", tc.want, got, ok, tc.sort, tc.ok)
		}
	}
	// A position with no numeric projection sorts last rather than as zero.
	if _, ok := PositionSort("下"); ok {
		t.Error(`PositionSort("下") claimed a sortable value`)
	}
}

// TestStoreCategoriesAreNotSeries: Audiobookshelf writes the Audible BROWSE
// CATEGORY into the series slot when its match fails, and libraries carry them
// as real directories.
func TestStoreCategoriesAreNotSeries(t *testing.T) {
	for _, s := range []string{
		"Dystopian Fiction (Books)",
		"Ecology (Kindle Store)",
		"Humorous Science Fiction (Books)",
		"Teen & Young Adult Coming of Age Fantasy eBooks",
	} {
		if !IsStoreCategory(s) {
			t.Errorf("%q is a shop's shelf label, not a series", s)
		}
	}
	// Real series that READ like categories. Matching on anything
	// genre-shaped rather than on the store marker would eat these.
	for _, s := range []string{
		"Romans Nationaux graphic novels",
		"Barsoom, Era 2 Thuvia & Carthoris",
		"The Books of the Polar Seas",
		"The Outlaw of Torn [Dramatized Adaptation] (2 Parts)",
		"Tarzan",
		// Known survivor, asserted so the gap is recorded rather than
		// discovered: it carries no marker and filtering it would need a rule
		// loose enough to take real series with it.
		"Superhero Science Fiction",
	} {
		if IsStoreCategory(s) {
			t.Errorf("%q is a real series and was filtered out", s)
		}
	}
}

// TestParseSeries reads Audiobookshelf's own "Name #Position" strings, which
// most audiobook sidecars and many ebook ones carry, so this source matters as
// much as the folder name.
func TestParseSeries(t *testing.T) {
	for _, tc := range []struct {
		raw, name, position string
		ok                  bool
	}{
		{"Alice's Adventures in Wonderland #5", "Alice's Adventures in Wonderland", "5", true},
		{"Sylvie and Bruno #2", "Sylvie and Bruno", "2", true},
		{"SF Masterworks #128", "SF Masterworks", "128", true},
		// A language tag ABS appended from whichever provider row it matched.
		// Stripped from the DISPLAY name too: "Zenda (en)" beside "Zenda" on a
		// book page reads as two different series.
		{"Zenda (en) #9", "Zenda", "9", true},
		{"The War in the Air (en) #3", "The War in the Air", "3", true},
		// No position stated.
		{"Stoker Universe", "Stoker Universe", "", true},
		// A tag writer's placeholder echo: TXXX SERIES=ERIES and PART=A,
		// copied in as a series.
		{"ERIES #A", "", "", false},
		{"SERIES", "", "", false},
		// And real series that merely contain the word, which must survive.
		{"A Series of Curious Tales #1", "A Series of Curious Tales", "1", true},
		{"Eries Chronicles #2", "Eries Chronicles", "2", true},
		// A store category, written into the series field the same way as into
		// the directory tree. Its position is an index into a browse list.
		{"Ecology (Kindle Store) #11", "", "", false},
		{"Dystopian Fiction (Books) #18", "", "", false},
		{"", "", "", false},
		// A parenthetical that is NOT a language tag and must survive.
		{"The Outlaw of Torn [Dramatized Adaptation] (2 Parts) #1",
			"The Outlaw of Torn [Dramatized Adaptation] (2 Parts)", "1", true},
	} {
		name, position, ok := ParseSeries(tc.raw)
		if ok != tc.ok || name != tc.name || position != tc.position {
			t.Errorf("ParseSeries(%q) = %q,%q,%v want %q,%q,%v",
				tc.raw, name, position, ok, tc.name, tc.position, tc.ok)
		}
	}

	// The audiobook and the ebook spell it differently and are one series.
	if ParseSeriesKey(t, "Alice's Adventures in Wonderland #5") !=
		ParseSeriesKey(t, "Alices Adventures in Wonderland #5") {
		t.Error("the two libraries' spellings did not fold together")
	}
	// And the language tag must not split a series in two.
	if ParseSeriesKey(t, "Zenda (en) #9") != ParseSeriesKey(t, "Zenda #23") {
		t.Error(`"Zenda (en)" and "Zenda" are one series`)
	}
}

// ParseSeriesKey is the comparison key for a raw sidecar series string.
func ParseSeriesKey(t *testing.T, raw string) string {
	t.Helper()
	name, _, ok := ParseSeries(raw)
	if !ok {
		t.Fatalf("ParseSeries(%q) rejected a real series", raw)
	}
	return NormalizeTitle(name)
}

// TestACompleteTrackRunSettlesTheRuntimeQuestion: a book split into one file
// per chapter is one book, and its folder shows it at a glance. 39 files carry
// a contiguous 1..39, one album and one encoding profile. A stated runtime
// that disagrees (here 0.67h, from a two-chapter sidecar stub) stands down,
// because the track run already accounts for every file.
func TestACompleteTrackRunSettlesTheRuntimeQuestion(t *testing.T) {
	now := time.Now()
	files := make([]File, 0, 39)
	for i := 1; i <= 39; i++ {
		files = append(files, File{
			// BARE numbers, so release_naming is silent and the track run is
			// the only thing that can settle this. Files with a shared release
			// stem are covered by
			// TestReleaseNamingIsTheStrongestStructuralEvidence.
			Path:            fmt.Sprintf("%02d.mp3", i),
			DurationSeconds: 1171, // 39 x 1171s = 12.69h, the real runtime
			ModTime:         now,
			Codec:           "mp3", SampleRate: 44100, Channels: 2,
			Tags: Tags{Album: "1601", Track: fmt.Sprintf("%d/39", i)},
		})
	}
	c := Candidate{
		Dir:                  "Bram Stoker/Dark Tales/1 - 1601 (2013)",
		StatedRuntimeSeconds: 2399.97, // the stub's furthest chapter end
		Files:                files,
	}

	a := Assemble(c)
	if a.Disposition != DispositionConfirm {
		t.Errorf("disposition = %s at %.2f, want confirm — 39 contiguous tracks are "+
			"the file system saying this is one book", a.Disposition, a.Confidence)
	}
	runtime, naming := signalNamed(a, "runtime_cross_check"), signalNamed(a, "release_naming")
	if naming.Verdict != Silent {
		t.Fatalf("bare numeric names should carry no release name, got %s (%s)",
			naming.Verdict, naming.Observation)
	}
	if runtime.Verdict != Silent {
		t.Errorf("runtime verdict = %s (%s), want silent", runtime.Verdict, runtime.Observation)
	}
	// It SAYS it stood down, and why: the queue shows every check, and a blank
	// row reads as a check that failed to run. The names here are bare numbers,
	// so the track run is what settled it.
	if !strings.Contains(runtime.Observation, "track numbers already account") {
		t.Errorf("runtime observation = %q, want it to say why it stood down", runtime.Observation)
	}
}

// TestAnIncompleteRunDoesNotSilenceTheRuntime draws the other edge. The
// stand-down is earned by a run that accounts for EVERY file; anything less and
// the runtime check is the only thing left that might notice a missing half.
func TestAnIncompleteRunDoesNotSilenceTheRuntime(t *testing.T) {
	now := time.Now()
	// Two books' worth of files, each numbered from 1 — the duplicate track
	// numbers are the shape "several books in one folder" actually makes.
	var files []File
	for book := 0; book < 2; book++ {
		for i := 1; i <= 3; i++ {
			files = append(files, File{
				Path:            fmt.Sprintf("b%d-%02d.mp3", book, i),
				DurationSeconds: 3600, ModTime: now,
				Codec: "mp3", SampleRate: 44100, Channels: 2,
				Tags: Tags{Album: "Collected", Track: fmt.Sprintf("%d/3", i)},
			})
		}
	}
	c := Candidate{Dir: "Author/Both", StatedRuntimeSeconds: 10800, Files: files}

	a := Assemble(c)
	track, runtime := signalNamed(a, "track_completeness"), signalNamed(a, "runtime_cross_check")
	if track.Complete {
		t.Error("duplicate track numbers were called a complete run")
	}
	if runtime.Verdict == Silent {
		t.Errorf("the runtime check stood down for an incomplete run: %q", runtime.Observation)
	}
	if a.Disposition != DispositionReview {
		t.Errorf("disposition = %s, want review", a.Disposition)
	}
}

// TestReleaseNamingIsTheStrongestStructuralEvidence: a tool that names every
// file of a release consistently, as
//
//	{position} - {Series} - {Author} - {Title} ({year}) ({n}).ext
//
// leaves a record of what it imported, not a tag anyone edited, so files that
// reduce to ONE release name are one book.
func TestReleaseNamingIsTheStrongestStructuralEvidence(t *testing.T) {
	// Filenames of the shape `Bram Stoker/Dark Tales/1 - 1601 (2013)` holds.
	name := func(n int) string {
		return fmt.Sprintf("1 - Dark Tales - Bram Stoker - 1601 (2013) (%d).mp3", n)
	}
	var files []File
	for i := 1; i <= 39; i++ {
		files = append(files, File{Path: name(i), DurationSeconds: 1171})
	}
	r := namingSignal(files, "Bram Stoker", "")
	if r.Verdict != Agree || !r.Complete {
		t.Fatalf("39 files of one release = %s complete=%v (%s)", r.Verdict, r.Complete, r.Observation)
	}
	if !strings.Contains(r.Observation, "Dark Tales - Bram Stoker - 1601") {
		t.Errorf("observation does not name the release: %q", r.Observation)
	}

	// Hundreds of files reduce the same way: one release, whatever the
	// runtime check says.
	for _, tc := range []struct {
		n    int
		tmpl string
	}{
		{416, "1 - The Monster Men - Edgar Rice Burroughs - The Monster Men (2012) (%d).mp3"},
		{189, "1 - Alice's Adventures in Wonderland - Lewis Carroll - Alice's Adventures in Wonderland (2012) (%d).mp3"},
	} {
		var fs []File
		for i := 1; i <= tc.n; i++ {
			fs = append(fs, File{Path: fmt.Sprintf(tc.tmpl, i)})
		}
		if got := namingSignal(fs, "Edgar Rice Burroughs", ""); got.Verdict != Agree || !got.Complete {
			t.Errorf("%d files: %s (%s)", tc.n, got.Verdict, got.Observation)
		}
	}
}

// TestAnInconsistentlyNamedReleaseIsStillOneRelease: a directory can carry the
// year on SOME of its files and not others. They are one book named carelessly.
func TestAnInconsistentlyNamedReleaseIsStillOneRelease(t *testing.T) {
	files := []File{
		{Path: "3 - Pirate Tales - Robert Louis Stevenson - Kidnapped (2013) (1).mp3"},
		{Path: "3 - Pirate Tales - Robert Louis Stevenson - Kidnapped (2).mp3"},
		{Path: "3 - Pirate Tales - Robert Louis Stevenson - Kidnapped (3).mp3"},
	}
	if got := namingSignal(files, "Bram Stoker", ""); got.Verdict != Agree {
		t.Errorf("verdict = %s (%s)", got.Verdict, got.Observation)
	}
}

// TestSeveralReleasesInOneFolderDissent: several books carry several titles,
// so they carry several stems. This reads the disk rather than a claim about it.
func TestSeveralReleasesInOneFolderDissent(t *testing.T) {
	files := []File{
		{Path: "1 - Romans Nationaux - Erckmann Chatrian - The Conscript (2011) (1).mp3"},
		{Path: "1 - Romans Nationaux - Erckmann Chatrian - The Conscript (2011) (2).mp3"},
		{Path: "2 - Romans Nationaux - Erckmann Chatrian - Waterloo (2012) (1).mp3"},
	}
	got := namingSignal(files, "Bram Stoker", "")
	if got.Verdict != Dissent {
		t.Fatalf("two releases in one folder = %s (%s)", got.Verdict, got.Observation)
	}
	if got.Complete {
		t.Error("a folder with two releases must not claim the files account for themselves")
	}
	// It names them, because "several books here" is unactionable without
	// saying which.
	if !strings.Contains(got.Observation, "The Conscript") ||
		!strings.Contains(got.Observation, "Waterloo") {
		t.Errorf("observation does not name the releases: %q", got.Observation)
	}
}

// A spare named after its role is the same release as the book it sits
// beside.
func TestASparesRoleWordIsNotASecondRelease(t *testing.T) {
	files := []File{
		{Path: "The Mad King.epub"},
		{Path: "The Mad King (alternate format).epub"},
		{Path: "The Mad King (duplicate 2).epub"},
	}
	if got := namingSignal(files, "Edgar Rice Burroughs", ""); got.Verdict != Agree {
		t.Errorf("verdict = %s (%s), want one release", got.Verdict, got.Observation)
	}
	// A bracket that is not a role word is still part of the name.
	other := []File{{Path: "The Mad King.epub"}, {Path: "The Mad King (Caspak).epub"}}
	if got := namingSignal(other, "Edgar Rice Burroughs", ""); got.Verdict != Dissent {
		t.Errorf("an unrelated bracket was stripped: %s (%s)", got.Verdict, got.Observation)
	}
}

// TestBareNumbersAreNotAReleaseName. "01.mp3", "02.mp3" reduce to the empty
// string, which every such directory in the world shares and which says nothing
// about whether these files are one book.
func TestBareNumbersAreNotAReleaseName(t *testing.T) {
	files := []File{{Path: "01.m4b"}, {Path: "02.m4b"}, {Path: "03.m4b"}}
	got := namingSignal(files, "Bram Stoker", "")
	if got.Verdict != Silent || got.Complete {
		t.Errorf("bare numbers claimed a release name: %s complete=%v (%s)",
			got.Verdict, got.Complete, got.Observation)
	}
}

// TestOneBookNamedTwoWaysInOneFolder: a common ebook-library shape, one book
// named under two conventions in the same folder ("The Mad King" and "The Mad
// King - Edgar Rice Burroughs"). It is one release, not two.
func TestOneBookNamedTwoWaysInOneFolder(t *testing.T) {
	for _, tc := range []struct {
		author string
		a, b   string
	}{
		// The author leading on one file and absent on the other.
		{"Edgar Rice Burroughs", "The Mad King.epub", "Edgar Rice Burroughs - The Mad King.epub"},
		{"Jules Verne", "Journey to the Center of the Earth.epub", "Jules Verne - Journey to the Center of the Earth.epub"},
		// And TRAILING, which the same library also does.
		{"Edgar Rice Burroughs", "The Mad King.epub", "The Mad King - Edgar Rice Burroughs.epub"},
	} {
		files := []File{{Path: tc.a}, {Path: tc.b}}
		got := namingSignal(files, tc.author, "")
		if got.Verdict != Agree {
			t.Errorf("%q vs %q under %q: %s (%s)", tc.a, tc.b, tc.author, got.Verdict, got.Observation)
		}
	}
}

// The affix strip must not turn two DIFFERENT books into one. Removing the
// author is a rewrite of the name, and a rewrite that erased the title would
// merge a library.
func TestStrippingTheAuthorDoesNotMergeDifferentBooks(t *testing.T) {
	files := []File{
		{Path: "Edgar Rice Burroughs - The Monster Men.epub"},
		{Path: "Edgar Rice Burroughs - The Outlaw of Torn.epub"},
	}
	if got := namingSignal(files, "Edgar Rice Burroughs", ""); got.Verdict != Dissent {
		t.Errorf("two different titles were called one release: %s (%s)", got.Verdict, got.Observation)
	}
}

// Some audiobook managers put the author in the MIDDLE of a file name, and taking it out
// of there would rewrite every audio stem in the library to no purpose — they
// already agree with each other. Only a leading or trailing affix comes off.
func TestTheAuthorInTheMiddleOfAnAudioStemIsLeftAlone(t *testing.T) {
	const name = "1 - Dark Tales - Bram Stoker - 1601 (2013) (7).mp3"
	if got := releaseStem(name, "Bram Stoker"); got != "Dark Tales - Bram Stoker - 1601" {
		t.Errorf("stem = %q, want the author left in place", got)
	}
}

// FiledAuthor reads the folder a book is filed under. Ingest uses it when a
// sidecar names nobody, so an odd path has to give a sensible answer.
func TestFiledAuthorReadsTheParentAndNotTheBook(t *testing.T) {
	for _, tc := range []struct{ dir, want string }{
		{"Edgar Rice Burroughs/The Monster Men/1 - The Monster Men - GraphicAudio (2007)", "Edgar Rice Burroughs"},
		{"L. M. Montgomery/The Blue Castle", "L. M. Montgomery"},
		// A book loose at the root is by "nobody", not by its own title:
		// crediting The Blue Castle to The Blue Castle is worse than no author.
		{"The Blue Castle", ""},
		{"The Blue Castle/", ""},
		{"", ""},
	} {
		if got := FiledAuthor(tc.dir); got != tc.want {
			t.Errorf("FiledAuthor(%q) = %q, want %q", tc.dir, got, tc.want)
		}
	}
}

// IsEdition is the vocabulary ingest borrows to spot a studio wearing an
// author's clothes. It recognises the decoration WITHOUT swallowing people.
func TestTheEditionVocabularyDoesNotEatPeople(t *testing.T) {
	for _, s := range []string{"GraphicAudio", "Dramatized Adaptation", "Draft version", "Reissue"} {
		if !IsEdition(s) {
			t.Errorf("IsEdition(%q) = false, want true", s)
		}
	}
	for _, s := range []string{
		"Edgar Rice Burroughs", "Bram Stoker", "L. M. Montgomery", "Jack London",
		"Sam Carter", "Burroughs, Edgar Rice",
	} {
		if IsEdition(s) {
			t.Errorf("IsEdition(%q) = true — the vocabulary is eating real names", s)
		}
	}
}

// TestFormatSiblingsConfirmWithoutAHuman: one book in several ebook containers
// confirms on its own. Four of the seven signals are STRUCTURALLY silent for an
// EPUB (no album tag, codec, track number or stated runtime), so the most an
// ebook can score is release_naming 0.30 + directory 0.10 + mtime 0.05 = 0.45,
// under the 0.50 EvidenceFloor. Format siblings are exempt from the floor.
func TestFormatSiblingsConfirmWithoutAHuman(t *testing.T) {
	a := Assemble(ebookSiblings(t))
	if a.FloorApplied {
		t.Error("the floor still caps a set of format siblings")
	}
	if a.Disposition != DispositionConfirm {
		t.Errorf("disposition = %s (confidence %.2f, evidence %.2f); one book in "+
			"three containers is not a question for a person",
			a.Disposition, a.Confidence, a.EvidenceWeight)
	}
}

// TestADissentStillReachesAPerson falsifies the exemption above: it removes the
// FLOOR, not the signals, so a set of siblings that something disagrees about
// still goes to a person.
func TestADissentStillReachesAPerson(t *testing.T) {
	c := ebookSiblings(t)
	// An ALBUM disagreement, because for a single-directory sibling set
	// nothing else can speak: naming agreeing is what makes them siblings, the
	// runtime check stands down on a named release, and an EPUB carries no
	// codec and no track number.
	c.Files[0].Tags.Album = "The Blue Castle"
	c.Files[1].Tags.Album = "The Story Girl"

	a := Assemble(c)
	var dissented bool
	for _, s := range a.Signals {
		if s.Verdict == Dissent {
			dissented = true
		}
	}
	if !dissented {
		t.Fatal("the case this test rests on produced no dissent; it is not " +
			"testing what it claims to")
	}
	if a.Disposition == DispositionConfirm {
		t.Errorf("confirmed a book something disagreed about (confidence %.2f) — "+
			"the sibling exemption is a blanket pass, not a floor exemption",
			a.Confidence)
	}
}

// TestMtimeSaysNothingAboutFormatSiblings: "one acquisition at one moment" is an
// AUDIO assumption. A rip arrives as a unit; a format sibling arrives whenever
// it was found, so the EPUB and the MOBI of one book can be years apart.
func TestMtimeSaysNothingAboutFormatSiblings(t *testing.T) {
	files := []File{
		{Path: "/b/L. M. Montgomery/The Blue Castle/The Blue Castle.epub", ModTime: time.Unix(1_600_000_000, 0)},
		{Path: "/b/L. M. Montgomery/The Blue Castle/The Blue Castle.mobi", ModTime: time.Unix(1_800_000_000, 0)},
	}
	// Six years apart, and the same two files either way — only the caller's
	// claim about what they ARE changes.
	if got := mtimeSignal(files, true); got.Verdict != Silent {
		t.Errorf("verdict = %s across format siblings, want silent: %s",
			got.Verdict, got.Observation)
	}
	// FALSIFICATION: the same span must still dissent when the files are not
	// siblings, or this is not a narrowing — it is the signal switched off.
	if got := mtimeSignal(files, false); got.Verdict != Dissent {
		t.Errorf("verdict = %s for a non-sibling set six years apart, want "+
			"dissent — the mtime signal has stopped working entirely", got.Verdict)
	}
}

// TestFormatSiblingsIsNotJustOneDirectory: sharing a folder alone does not
// make files format siblings.
func TestFormatSiblingsIsNotJustOneDirectory(t *testing.T) {
	const author = "L. M. Montgomery"
	for _, tc := range []struct {
		name  string
		files []File
		want  bool
	}{
		{"one book, three containers", []File{
			{Path: "/b/The Blue Castle/The Blue Castle.epub"},
			{Path: "/b/The Blue Castle/The Blue Castle.mobi"},
			{Path: "/b/The Blue Castle/The Blue Castle.pdf"},
		}, true},
		// The author as an affix, in one folder: releaseStem collapses these,
		// so they are siblings.
		{"the same book named twice", []File{
			{Path: "/b/The Blue Castle/The Blue Castle.epub"},
			{Path: "/b/The Blue Castle/The Blue Castle - L. M. Montgomery.epub"},
		}, true},
		// TWO DIFFERENT BOOKS in one folder: the case the floor exists for.
		{"two books in one folder", []File{
			{Path: "/b/Montgomery/The Blue Castle.epub"},
			{Path: "/b/Montgomery/The Story Girl.epub"},
		}, false},
		// The same name in TWO folders. Two copies filed in two
		// places, and calling them one book is a decision with a real answer —
		// the no-cost argument only holds for files sitting side by side.
		{"one name, two folders", []File{
			{Path: "/b/Montgomery/The Blue Castle/The Blue Castle.epub"},
			{Path: "/b/Montgomery/The Blue Castle (2)/The Blue Castle.epub"},
		}, false},
		// AUDIO. Files sharing a stem are PARTS, which have an order to get
		// wrong, so the floor stays.
		{"audio parts", []File{
			{Path: "/a/Lilliput/Lilliput (1).mp3"},
			{Path: "/a/Lilliput/Lilliput (2).mp3"},
		}, false},
		// One audio file smuggled into an ebook set is enough to disqualify it.
		{"mixed audio and ebook", []File{
			{Path: "/b/The Blue Castle/The Blue Castle.epub"},
			{Path: "/b/The Blue Castle/The Blue Castle.mp3"},
		}, false},
		{"a lone file has no siblings", []File{
			{Path: "/b/The Blue Castle/The Blue Castle.epub"},
		}, false},
	} {
		_, oneBook := readNames(tc.files, author, filepath.Dir(tc.files[0].Path))
		if got := formatSiblings(tc.files, oneBook); got != tc.want {
			t.Errorf("%s: formatSiblings = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// ebookSiblings is one book in three containers, with nothing else to go on —
// the shape most ebook review cards reduce to.
func ebookSiblings(t *testing.T) Candidate {
	t.Helper()
	now := time.Unix(1_700_000_000, 0)
	mk := func(ext string) File {
		return File{
			ID:          "id" + ext,
			Path:        "/media/books/L. M. Montgomery/The Blue Castle/The Blue Castle" + ext,
			SizeBytes:   1 << 20,
			ModTime:     now,
			ContentHash: "hash" + ext,
		}
	}
	return Candidate{
		Dir:   "L. M. Montgomery/The Blue Castle",
		Files: []File{mk(".epub"), mk(".mobi"), mk(".pdf")},
	}
}

// TestTheEpubIsTheReadCopy: the EPUB is the copy a reader opens, and the
// other formats are offered as downloads.
func TestTheEpubIsTheReadCopy(t *testing.T) {
	a := Assemble(ebookSiblings(t))
	if len(a.Roles) != len(a.Ordered) {
		t.Fatalf("roles = %v for %d files", a.Roles, len(a.Ordered))
	}
	var content, alternates int
	for i, role := range a.Roles {
		switch role {
		case RoleContent:
			content++
			if got := filepath.Ext(a.Ordered[i].Path); got != ".epub" {
				t.Errorf("the read copy is a %s; the epub is the copy to read", got)
			}
		case RoleAlternateFormat:
			alternates++
		default:
			t.Errorf("file %d has role %q", i, role)
		}
	}
	if content != 1 {
		t.Errorf("%d content files; a book has exactly one copy you read", content)
	}
	if alternates != 2 {
		t.Errorf("%d alternates, want 2 (the mobi and the pdf)", alternates)
	}
}

// TestPdfIsTheReadCopyWhenThereIsNoEpub: a PDF renders (PDF.js), so it is the
// read copy when there is no EPUB.
func TestPdfIsTheReadCopyWhenThereIsNoEpub(t *testing.T) {
	c := ebookSiblings(t)
	c.Files = []File{c.Files[1], c.Files[2]} // mobi, pdf
	a := Assemble(c)
	if len(a.Roles) != 2 {
		t.Fatalf("roles = %v", a.Roles)
	}
	for i, role := range a.Roles {
		ext := filepath.Ext(a.Ordered[i].Path)
		want := RoleAlternateFormat
		if ext == ".pdf" {
			want = RoleContent
		}
		if role != want {
			t.Errorf("%s got role %q, want %q", ext, role, want)
		}
	}
}

// TestAMobiOnlyBookHasNoReadCopy: MOBI and AZW3 are for converting and are
// never rendered, so a book holding only those has nothing to read. Everything
// stays content: an "alternate format" with no primary would say the book has
// a spare copy of something it does not have.
func TestAMobiOnlyBookHasNoReadCopy(t *testing.T) {
	c := ebookSiblings(t)
	c.Files = c.Files[1:2] // the mobi alone
	c.Files = append(c.Files, File{
		ID: "azw3", Path: "/media/books/L. M. Montgomery/The Blue Castle/The Blue Castle.azw3",
		SizeBytes: 1 << 20, ModTime: c.Files[0].ModTime, ContentHash: "hashazw3",
	})
	a := Assemble(c)
	if a.Roles != nil {
		t.Errorf("roles = %v; nothing here is readable, so nothing is an "+
			"alternate to anything", a.Roles)
	}
}

// TestRenderableIsTheServersAnswer. The API hands `readable` to the client so
// the client never owns this list — and MOBI being false is the policy, not an
// omission.
func TestRenderableIsTheServersAnswer(t *testing.T) {
	for path, want := range map[string]bool{
		"/b/The Blue Castle/The Blue Castle.epub": true,
		"/b/The Blue Castle/The Blue Castle.PDF":  true, // extensions are not case-sensitive on the shelf
		"/b/The Blue Castle/The Blue Castle.mobi": false,
		"/b/The Blue Castle/The Blue Castle.azw3": false,
		"/a/Lilliput/Lilliput.mp3":                false,
		"/b/The Blue Castle/The Blue Castle":      false,
	} {
		if got := Renderable(path); got != want {
			t.Errorf("Renderable(%q) = %v, want %v", path, got, want)
		}
	}
}

// TestAnAudiobookKeepsEveryFileAsContent falsifies the role mechanism: roles are
// nil (all content) for anything that is not a set of format siblings, so an
// audiobook's parts all reach the player.
func TestAnAudiobookKeepsEveryFileAsContent(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	var files []File
	for i := 1; i <= 3; i++ {
		files = append(files, File{
			ID:          fmt.Sprintf("id%d", i),
			Path:        fmt.Sprintf("/a/Bram Stoker/Dark Tales/Lilliput (%d).mp3", i),
			ModTime:     now,
			ContentHash: fmt.Sprintf("hash%d", i),
			Tags:        Tags{Album: "Lilliput", Track: fmt.Sprintf("%d/3", i)},
		})
	}
	a := Assemble(Candidate{Dir: "Bram Stoker/Dark Tales/4 - Lilliput (2020)", Files: files})
	if a.Roles != nil {
		t.Fatalf("an audiobook was assigned roles %v — its parts are not "+
			"alternate formats of each other", a.Roles)
	}
}

// TestTwoNamesForOnePayloadGetOneRole: the same file written twice under two
// names arrives as two Files sharing one ContentHash, and lands on ONE
// media_files row. Both get the same role, so the store is not told two things
// about one row, and the book's only file stays the copy you read.
func TestTwoNamesForOnePayloadGetOneRole(t *testing.T) {
	dir := "/media/books/Jules Verne/Journey to the Center of the Earth"
	files := []File{
		{ID: "a", Path: dir + "/Journey to the Center of the Earth.epub", ContentHash: "same"},
		{ID: "b", Path: dir + "/Jules Verne - Journey to the Center of the Earth.epub", ContentHash: "same"},
	}
	roles := containerRoles(files)
	if len(roles) != 2 {
		t.Fatalf("roles = %v", roles)
	}
	if roles[0] != roles[1] {
		t.Errorf("roles = %v; one payload cannot be both the read copy and an "+
			"alternate to itself — whichever write lands last decides, and the "+
			"book ends up with no content file", roles)
	}
	if roles[0] != RoleContent {
		t.Errorf("roles = %v, want both content: the only bytes here are the "+
			"copy you read", roles)
	}
}

// TestDistinctPayloadsStillSplit falsifies the test above: same bytes, same
// role; different bytes, ranked, so a MOBI beside an EPUB is an alternate.
func TestDistinctPayloadsStillSplit(t *testing.T) {
	dir := "/media/books/L. M. Montgomery/The Blue Castle"
	roles := containerRoles([]File{
		{ID: "a", Path: dir + "/The Blue Castle.epub", ContentHash: "h1"},
		{ID: "b", Path: dir + "/The Blue Castle.mobi", ContentHash: "h2"},
	})
	if len(roles) != 2 || roles[0] != RoleContent || roles[1] != RoleAlternateFormat {
		t.Errorf("roles = %v, want [content alternate_format]", roles)
	}
}

// A file the scanner has not hashed yet stands alone under its own path rather
// than joining every other unhashed file in one group — which is what keying on
// a shared empty string would do.
func TestUnhashedFilesAreNotAllTheSameFile(t *testing.T) {
	dir := "/media/books/L. M. Montgomery/The Blue Castle"
	roles := containerRoles([]File{
		{ID: "a", Path: dir + "/The Blue Castle.epub"},
		{ID: "b", Path: dir + "/The Blue Castle.mobi"},
	})
	if len(roles) != 2 || roles[0] != RoleContent || roles[1] != RoleAlternateFormat {
		t.Errorf("roles = %v, want [content alternate_format]", roles)
	}
}

// TestIsPlaceholder pins how narrow the placeholder rule is. The two spellings
// are the field's name and that name missing its first letter (what some
// versions of Lavf write), and nothing a real title could plausibly be.
func TestIsPlaceholder(t *testing.T) {
	for _, tc := range []struct {
		value, field string
		want         bool
	}{
		{"UBTITLE", "subtitle", true},
		{"SUBTITLE", "subtitle", true},
		{" ubtitle ", "subtitle", true},
		{"ERIES", "series", true},
		// Falsifiers: a truncation further than one letter, a longer value
		// containing the word, and nothing at all.
		{"BTITLE", "subtitle", false},
		{"A Subtitle", "subtitle", false},
		{"Alice's Adventures in Wonderland", "series", false},
		{"", "subtitle", false},
	} {
		if got := IsPlaceholder(tc.value, tc.field); got != tc.want {
			t.Errorf("IsPlaceholder(%q, %q) = %v, want %v", tc.value, tc.field, got, tc.want)
		}
	}
}

// TestSplitPeople: the separators sidecars use between people, and the name
// shapes that must NOT split.
func TestSplitPeople(t *testing.T) {
	for _, tc := range []struct {
		in   []string
		want []string
	}{
		{[]string{"Charles Darwin/Taylor Quinn/Alex Rowe"}, []string{"Charles Darwin", "Taylor Quinn", "Alex Rowe"}},
		{[]string{"Abbott, Edwin A.;"}, []string{"Abbott, Edwin A."}},
		// The comma is an inversion here, never a separator.
		{[]string{"Morris, William"}, []string{"Morris, William"}},
		{[]string{"Chatrian, Erckmann"}, []string{"Chatrian, Erckmann"}},
		// "&" and "and" belong to single names.
		{[]string{"Full Cast & Narrator"}, []string{"Full Cast & Narrator"}},
		// A list that is already a list is untouched, order kept.
		{[]string{"Taylor Quinn", "Morgan Ash"}, []string{"Taylor Quinn", "Morgan Ash"}},
		// One person in two spellings keeps the first.
		{[]string{"Burroughs, Edgar Rice", "Edgar Rice Burroughs"}, []string{"Burroughs, Edgar Rice"}},
		{[]string{" / ;", ""}, nil},
	} {
		got := SplitPeople(tc.in)
		if strings.Join(got, "|") != strings.Join(tc.want, "|") {
			t.Errorf("SplitPeople(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// Every disc starts again at track 1: a disc set is complete when
// each disc's run is, and a repeated number across discs is not a duplicate.
func TestTracksAreCountedPerDisc(t *testing.T) {
	f := func(path, track, disc string) File {
		return File{Path: path, Tags: Tags{Track: track, Disc: disc}}
	}
	byTag := []File{
		f("Book/a.mp3", "1", "1/2"), f("Book/b.mp3", "2", "1/2"),
		f("Book/c.mp3", "1", "2/2"), f("Book/d.mp3", "2", "2/2"),
	}
	if r := trackSignal(byTag); r.Verdict != Agree || !r.Complete {
		t.Errorf("disc tags: %v %q", r.Verdict, r.Observation)
	}
	byFolder := []File{
		f("Book/CD1/a.mp3", "1", ""), f("Book/CD2/b.mp3", "1", ""), f("Book/CD3/c.mp3", "1", ""),
	}
	if r := trackSignal(byFolder); r.Verdict != Agree {
		t.Errorf("disc folders: %v %q", r.Verdict, r.Observation)
	}
	gap := []File{
		f("Book/CD1/a.mp3", "1", ""), f("Book/CD1/b.mp3", "3", ""), f("Book/CD2/c.mp3", "1", ""),
	}
	if r := trackSignal(gap); r.Verdict != Dissent || !strings.Contains(r.Observation, "disc 1") {
		t.Errorf("a gap on one disc should dissent and name it: %v %q", r.Verdict, r.Observation)
	}
	// No disc anywhere: a repeated track number is a duplicate.
	flat := []File{f("Book/a.mp3", "1", ""), f("Book/b.mp3", "1", "")}
	if r := trackSignal(flat); r.Verdict != Dissent {
		t.Errorf("no discs: a repeated track should still dissent, got %v", r.Verdict)
	}
}

// A LEADING track number is an index too: "01 Frank Mildmay" …
// "04 Frank Mildmay" is one release, not four.
func TestALeadingTrackNumberIsNotPartOfTheReleaseName(t *testing.T) {
	var files []File
	for _, n := range []string{"01", "02", "03", "04"} {
		files = append(files, File{Path: "17 - Frank Mildmay [Privateer Tales Book 2] (Vol 4)/" + n + " Frank Mildmay.mp3"})
	}
	if got := namingSignal(files, "", ""); got.Verdict != Agree {
		t.Errorf("verdict = %s (%s), want one release", got.Verdict, got.Observation)
	}
	// Different titles behind the numbers are still different releases.
	files = []File{{Path: "Book/01 Frank Mildmay.mp3"}, {Path: "Book/02 Peter Simple.mp3"}}
	if got := namingSignal(files, "", ""); got.Verdict != Dissent {
		t.Errorf("verdict = %s (%s), want two releases", got.Verdict, got.Observation)
	}
}

// Files named only by a numbering word — "Chapter 2.33", "01 012" — name no
// release, so the signal abstains instead of dissenting.
func TestNumberedOnlyFilesNameNoRelease(t *testing.T) {
	for _, names := range [][]string{
		{"Chapter 1.01.mp3", "Chapter 2.33.mp3"},
		{"01 012.mp3", "02 013.mp3"},
	} {
		var files []File
		for _, n := range names {
			files = append(files, File{Path: "Book/" + n})
		}
		if got := namingSignal(files, "", ""); got.Verdict == Dissent {
			t.Errorf("%q: dissent (%s)", names, got.Observation)
		}
	}
}

// A part folder belongs to the book its parent names, unless it names a
// title of its own after the part.
func TestPartFoldersAreReadAgainstTheirParent(t *testing.T) {
	for _, tc := range []struct {
		name, parent string
		want         int
	}{
		{"Part 1", "The Beasts of Tarzan", 1},
		{"Part 03", "The Beasts of Tarzan", 3},
		{"The Monster Men Part 02", "The Monster Men GA", 2},
		{"The Outlaw of Torn Part 1", "The Monster Men GA", 0},
		{"1, part 2 - A Princess of Mars (2 of 3)", "Barsoom", 0},
	} {
		n, _ := PartOfFolder(tc.name, tc.parent)
		if n != tc.want {
			t.Errorf("PartOfFolder(%q, %q) = %d, want %d", tc.name, tc.parent, n, tc.want)
		}
	}
}

// Bonus files come after the book, as bonus, and are evidence of nothing.
func TestBonusFilesAreFiledAfterTheBookAndScoreNothing(t *testing.T) {
	files := []File{
		{Path: "Book/Supplement/outtakes.mp3", DurationSeconds: 60, Bonus: true, Tags: Tags{Album: "Outtakes"}},
		{Path: "Book/Chapter 1.mp3", DurationSeconds: 600, Tags: Tags{Album: "Book"}},
		{Path: "Book/Chapter 2.mp3", DurationSeconds: 600, Tags: Tags{Album: "Book"}},
	}
	a := Assemble(Candidate{Dir: "Book", Files: files})
	if len(a.Ordered) != 3 || a.Ordered[2].Path != "Book/Supplement/outtakes.mp3" {
		t.Fatalf("ordered = %+v", a.Ordered)
	}
	if strings.Join(a.Roles, ",") != "content,content,bonus" {
		t.Errorf("roles = %v", a.Roles)
	}
	for _, s := range a.Signals {
		if strings.Contains(s.Observation, "Outtakes") || strings.Contains(s.Observation, "3 files") {
			t.Errorf("%s read the bonus file: %s", s.Name, s.Observation)
		}
	}
	if got := len(Played(a.Ordered)); got != 2 {
		t.Errorf("played = %d", got)
	}
}

// "The files name different releases" is a choice the engine makes itself.
// The one-book shapes agree past their spelling; the two-book shapes do not.
func TestTheNamesOfOneBookAreReadPastTheirSpelling(t *testing.T) {
	in := func(dir string, names ...string) []File {
		var fs []File
		for _, n := range names {
			fs = append(fs, File{Path: "/lib/" + dir + "/" + n})
		}
		return fs
	}
	geminiCell := func(pre float64) []File {
		var fs []File
		add := func(name string, secs float64) {
			fs = append(fs, File{Path: "/lib/Edgar Wallace-The Four Just Men/" + name + ".mp3", DurationSeconds: secs})
		}
		add("Z00123_001_IN", 30)
		add("Z00123_002_PR", 900)
		add("Z00123_003_PR", 900)
		ch := 1
		for track := 4; track <= 31; track++ {
			add(fmt.Sprintf("Z00123_%03d_C%03d", track, ch), 1500)
			if track != 28 { // C025 runs across two tracks, 028 and 029
				ch++
			}
		}
		add("Z00123_PRE", pre)
		return fs
	}
	numbered := func(dir, tmpl string, n int) []File {
		var names []string
		for i := 1; i <= n; i++ {
			names = append(names, fmt.Sprintf(tmpl, i, n))
		}
		return in(dir, names...)
	}
	for _, tc := range []struct {
		name, author, dir string
		files             []File
		want              Verdict
		oneBook           bool
	}{
		{"punctuation", "Edward Bellamy", "Edward Bellamy/Graustark - The Eternal Savage",
			in("Edward Bellamy/Graustark - The Eternal Savage", "Graustark - The Eternal Savage.epub", "Graustark The Eternal Savage.mobi"), Agree, true},
		{"an apostrophe", "L. M. Montgomery", "L. M. Montgomery/Anne's House of Dreams",
			in("L. M. Montgomery/Anne's House of Dreams", "Anne's House of Dreams.epub", "Annes House of Dreams - L. M. Montgomery.pdf"), Agree, true},
		{"part numbering, N of M", "Abraham Merritt", "Abraham Merritt/The Moon Pool",
			numbered("Abraham Merritt/The Moon Pool", "Abraham Merritt - The Moon Pool - %02d of %d.mp3", 44), Agree, true},
		{"part numbering, N-M", "Edgar Rice Burroughs", "Edgar Rice Burroughs/The Land That Time Forgot",
			numbered("Edgar Rice Burroughs/The Land That Time Forgot", "Edgar Rice Burroughs - The Land That Time Forgot %d-%d.mp3", 5), Agree, true},
		{"numbered chapters", "Edgar Rice Burroughs", "Edgar Rice Burroughs/The Return of Tarzan",
			in("Edgar Rice Burroughs/The Return of Tarzan", "001 - Intro.mp3", "002 - Prologue - At Sea.mp3",
				"003 - Chapter 1 - The Castaway.mp3", "004 - Chapter 2 - The Ape.mp3", "015 - Interlude 1 - Kala.mp3",
				"107 - Glossary.mp3", "108 - Outro.mp3"), Agree, true},
		{"numbered chapters behind a shared prefix", "Jack London", "Jack London/Love of Life",
			in("Jack London/Love of Life", "London-Love_of_Life_00-Credits.mp3",
				"London-Love_of_Life_01-Chapter 1.mp3", "London-Love_of_Life_02-Chapter 2.mp3",
				"London-Love_of_Life_10-End Credits.mp3"), Agree, true},
		// A publisher's chapter codes, and a one-minute preview with no
		// number (The Four Just Men).
		{"publisher chapter codes and a short preview", "Edgar Wallace", "Edgar Wallace-The Four Just Men",
			geminiCell(60), Agree, true},
		// THE SAME FOLDER, but the unnumbered file is eight hours long: that
		// is not a preview, and the names stay a question.
		{"a long unnumbered file beside numbered chapters", "Edgar Wallace", "Edgar Wallace-The Four Just Men",
			geminiCell(8 * 3600), Dissent, false},
		// Named for the folder, one with a subtitle: one book by its names,
		// and the files' own metadata decides.
		{"an ebook with a subtitle", "Erckmann Chatrian", "Erckmann Chatrian/The States General",
			in("Erckmann Chatrian/The States General", "The States General.epub", "The States General A Romans Nationaux Novella.pdf",
				"Erckmann Chatrian - The States General A Romans Nationaux Novella.epub"), Silent, true},
		{"an ebook with a series bracket", "Arthur Conan Doyle", "Arthur Conan Doyle/The Green Flag",
			in("Arthur Conan Doyle/The Green Flag", "The Green Flag.epub", "The Green Flag (Sherlock Holmes).mobi"), Silent, true},
		// Calibre's export: the
		// author last-name-first at both ends, and a MOBI cut at forty.
		{"the author at both ends, last name first", "Ambrose Bierce", "Ambrose Bierce/Tales of Soldiers and Civilians",
			in("Ambrose Bierce/Tales of Soldiers and Civilians", "Bierce, Ambrose - Tales of Soldiers and Civilians - Bierce, Ambrose.epub",
				"Tales of Soldiers and Civilians - Ambrose Bierce.mobi"), Agree, true},
		{"a name cut short", "Frances Hodgson Burnett", "Frances Hodgson Burnett/The Secret Garden and the Lost Prince of Samavia",
			in("Frances Hodgson Burnett/The Secret Garden and the Lost Prince of Samavia",
				"The Secret Garden and the Lost Prince of Samavi - Frances Hodgson Burnett.mobi",
				"The Secret Garden and the Lost Prince of Samavia.epub"), Agree, true},
		// A short name is not cut, and does not agree as one.
		{"a short name beside a longer book", "Bram Stoker", "Bram Stoker/Dracula",
			in("Bram Stoker/Dracula", "Dracula.epub", "Dracula's Guest.epub"), Silent, true},

		// TWO BOOKS, and they stay two.
		{"a collection beside one of its stories", "Jack London", "Jack London/A Dog of Flanders",
			in("Jack London/A Dog of Flanders", "A Dog of Flanders.epub", "South Sea Tales.mobi"), Dissent, false},
		{"an omnibus beside a later book", "Jules Verne", "Jules Verne/Michael Strogoff",
			in("Jules Verne/Michael Strogoff", "Michael Strogoff.epub", "Voyages Extraordinaires #1-4 - Jules Verne.pdf"), Dissent, false},
		// Two RECORDINGS of one book: extra words in an audio folder are a
		// real question, not a subtitle.
		{"two recordings of one book", "Lewis Carroll", "Lewis Carroll/Maneaters of Tsavo",
			in("Lewis Carroll/Maneaters of Tsavo",
				"2 - Sylvie and Bruno - Lewis Carroll - The Man-Eaters of Tsavo (2021).mp3",
				"Maneaters of Tsavo.mp3"), Dissent, false},
		// Numbered, but books rather than chapters.
		{"numbered books in a series folder", "Arthur Conan Doyle", "Arthur Conan Doyle/Sherlock Holmes",
			in("Arthur Conan Doyle/Sherlock Holmes", "01 - A Study in Scarlet.mp3", "02 - The Sign of the Four.mp3", "03 - The Hound of the Baskervilles.mp3"), Dissent, false},
		// LibriVox numbers its chapter files inside the name.
		{"chapters numbered inside the name", "L. Frank Baum", "L. Frank Baum/The Wonderful Wizard of Oz",
			in("L. Frank Baum/The Wonderful Wizard of Oz", "wizardofoz_00_baum_64kb.mp3",
				"wizardofoz_01_baum_64kb.mp3", "wizardofoz_02_baum_64kb.mp3", "wizardofoz_03_baum_64kb.mp3"), Agree, true},
		// Numbered inside, but with a gap: not one run of chapters.
		{"inside numbers with a gap", "An Author", "An Author/A Shelf",
			in("An Author/A Shelf", "shelf_03_author.mp3", "shelf_07_author.mp3", "shelf_12_author.mp3"), Dissent, false},
		// Two numbers changing at once is not one track number.
		{"two inside numbers changing", "An Author", "An Author/A Shelf",
			in("An Author/A Shelf", "shelf_1_part_1_author.mp3", "shelf_2_part_2_author.mp3", "shelf_3_part_1_author.mp3"), Dissent, false},
		// A book whose title starts with the folder's, in an ebook folder, is
		// named-as-one; the files inside decide that one (TestTheFilesSay...).
	} {
		got, oneBook := readNames(tc.files, tc.author, tc.dir)
		if got.Verdict != tc.want || oneBook != tc.oneBook {
			t.Errorf("%s: %s oneBook=%v, want %s oneBook=%v (%s)",
				tc.name, got.Verdict, oneBook, tc.want, tc.oneBook, got.Observation)
		}
	}
}

// WHAT THE FILES SAY INSIDE. Where the names abstain, the titles the files
// state decide. A two-book folder is two books by this reading too, which is
// what lets the scan carry the stray out.
func TestTheFilesSayWhichBookTheyAre(t *testing.T) {
	file := func(name, title string) File {
		return File{Path: "/lib/x/" + name, Tags: Tags{Title: title}}
	}
	for _, tc := range []struct {
		name   string
		author string
		files  []File
		want   Verdict
	}{
		{"one title, decorated three ways", "Arthur Conan Doyle", []File{
			file("The Green Flag.epub", "The Green Flag"),
			file("The Green Flag (Sherlock Holmes).mobi", "The Green Flag (Sherlock Holmes)"),
			file("The Green Flag (Sherlock Holmes).pdf", "The Green Flag - Arthur Conan Doyle"),
		}, Agree},
		{"a subtitle after a colon", "Erckmann Chatrian", []File{
			file("The States General.epub", "The States General: A Romans Nationaux Novella"),
			file("The States General A Romans Nationaux Novella.pdf", "The States General"),
		}, Agree},
		{"a story beside its collection", "Jack London", []File{
			file("A Dog of Flanders.epub", "A Dog of Flanders"),
			file("South Sea Tales.mobi", "South Sea Tales"),
		}, Dissent},
		// Calibre titles a book after its author, last name first.
		{"a title led by its author, last name first", "Abraham Merritt", []File{
			file("Merritt, Abraham - The Metal Monster - Merritt, Abraham.epub", "Merritt, Abraham - The Metal Monster"),
			file("The Metal Monster.epub", "The Metal Monster"),
		}, Agree},
		// Only the folder's author comes off.
		{"a title led by somebody else", "Anna Katharine Green", []File{
			file("The Leavenworth Case.epub", "Wells, Carolyn - The Leavenworth Case"),
			file("The Leavenworth Case.mobi", "The Leavenworth Case"),
		}, Dissent},
		{"one file states nothing", "Jack London", []File{
			file("A Dog of Flanders.epub", "A Dog of Flanders"),
			file("South Sea Tales.mobi", ""),
		}, Silent},
	} {
		got := embeddedTitleSignal(tc.files, tc.author)
		if got.Verdict != tc.want {
			t.Errorf("%s: %s, want %s (%s)", tc.name, got.Verdict, tc.want, got.Observation)
		}
	}

	// Audio is never asked: a track's title names a chapter.
	c := Candidate{Dir: "Edgar Rice Burroughs/The Monster Men", Files: []File{
		{Path: "The Monster Men (1).mp3", Tags: Tags{Title: "Chapter 1"}},
		{Path: "The Monster Men (2).mp3", Tags: Tags{Title: "Chapter 2"}},
	}}
	for _, s := range assemble(c).Signals {
		if s.Name == "embedded_title" {
			t.Errorf("an audiobook was given an embedded_title check: %s", s.Observation)
		}
	}
}

// WHAT THE BOOKS SAY OF THEMSELVES ANSWERS WHAT THEIR NAMES SAY: ebooks whose
// files all state the folder's book confirm, however their names differ.
func TestEbooksThatAllStateOneBookAreOneBookWhateverTheirNames(t *testing.T) {
	ebook := func(name, title string) File {
		return File{Path: name, Tags: Tags{Title: title}}
	}
	for _, tc := range []struct {
		name, dir string
		files     []File
		want      Disposition
	}{
		{"Tales of Soldiers, and Tales of Soldiers and Civilians", "Ambrose Bierce/Tales of Soldiers and Civilians", []File{
			ebook("Ambrose Bierce/Tales of Soldiers and Civilians/Bierce, Ambrose - Tales of Soldiers and Civilians - Bierce, Ambrose.epub", "Bierce, Ambrose - Tales of Soldiers and Civilians"),
			ebook("Ambrose Bierce/Tales of Soldiers and Civilians/Tales of Soldiers and Civilians - Ambrose Bierce.mobi", "Tales of Soldiers and Civilians"),
			ebook("Ambrose Bierce/Tales of Soldiers and Civilians/Tales of Soldiers and Civilians.mobi", "Tales of Soldiers and Civilians"),
		}, DispositionConfirm},
		// A PDF named for an omnibus that states the folder's book.
		{"a copy named for the omnibus", "Jules Verne/Michael Strogoff", []File{
			ebook("Jules Verne/Michael Strogoff/Michael Strogoff.epub", "Michael Strogoff"),
			ebook("Jules Verne/Michael Strogoff/Voyages Extraordinaires #1-4 - Jules Verne.pdf", "Michael Strogoff"),
		}, DispositionConfirm},

		// Each must still ask.
		{"one file states nothing, so its name speaks for it", "Jules Verne/Michael Strogoff", []File{
			ebook("Jules Verne/Michael Strogoff/Michael Strogoff.epub", "Michael Strogoff"),
			ebook("Jules Verne/Michael Strogoff/Voyages Extraordinaires #1-4 - Jules Verne.pdf", ""),
		}, DispositionReview},
		{"names that differ over titles that differ", "Jack London/A Dog of Flanders", []File{
			ebook("Jack London/A Dog of Flanders/A Dog of Flanders.epub", "A Dog of Flanders"),
			ebook("Jack London/A Dog of Flanders/South Sea Tales.mobi", "South Sea Tales"),
		}, DispositionReview},
	} {
		a := Assemble(Candidate{Dir: tc.dir, Files: tc.files})
		if a.Disposition != tc.want {
			t.Errorf("%s: %s at %.2f, want %s", tc.name, a.Disposition, a.Confidence, tc.want)
			for _, s := range a.Signals {
				t.Logf("  %s %s: %s", s.Name, s.Verdict, s.Observation)
			}
		}
	}
}
