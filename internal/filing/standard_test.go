package filing

import (
	"errors"
	"strings"
	"testing"
)

// The standard, tested against the names real libraries hold.
//
// Every fixture below with a citation is a real naming shape, not an
// invented awkward case. The invented ones are the limits —
// a title of 400 characters, a title that is nothing but punctuation — and
// they are here because a function that must be TOTAL has to be shown
// answering at its edges rather than asserted to.

const root = "/media/books"

func path(t *testing.T, b Book) string {
	t.Helper()
	p, err := StandardPath(root, b)
	if err != nil {
		t.Fatalf("StandardPath(%+v) refused: %v", b, err)
	}
	return p
}

// The ordinary case, and the one the whole standard is for.
func TestABookGoesUnderItsAuthorAndItsTitle(t *testing.T) {
	got := path(t, Book{Author: "E. Nesbit", Title: "Five Children and It"})
	want := "/media/books/E. Nesbit/Five Children and It"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// "Burroughs, Edgar Rice" and "Edgar Rice Burroughs" are one person, and a
// shelf can file both. Unless the catalogue's spelling wins, that person has two
// folders, which is what the author level exists to prevent.
//
// The assertion is deliberately on the INVERSION rather than on
// NormalizePerson agreeing: the fold returns "edgarriceburroughs", and a folder
// called that is not a standard.
func TestAnInvertedAuthorIsWrittenTheWayPeopleWriteIt(t *testing.T) {
	inverted := path(t, Book{Author: "Burroughs, Edgar Rice", Title: "The Monster Men"})
	plain := path(t, Book{Author: "Edgar Rice Burroughs", Title: "The Monster Men"})
	if inverted != plain {
		t.Errorf("two spellings of one author file apart:\n  %q\n  %q", inverted, plain)
	}
	if !strings.HasSuffix(inverted, "/Edgar Rice Burroughs/The Monster Men") {
		t.Errorf("got %q, want it under Edgar Rice Burroughs", inverted)
	}
}

// A suffix is not a given name. "Ford, Jr., Henry" is a rare shape, but
// "Smith, Jr." is the shape NormalizePerson already refuses to
// invert, and the standard must refuse it the same way or the two disagree
// about who an author is.
func TestASuffixIsNotInverted(t *testing.T) {
	got := path(t, Book{Author: "Burroughs, Jr.", Title: "The Monster Men"})
	if !strings.Contains(got, "/Burroughs, Jr./") {
		t.Errorf("got %q, want the name left alone", got)
	}
}

// A library can file "Twain, Mark - Tom Sawyer 05" — a
// series welded onto an author. NormalizePerson drops that tail so it compares
// equal to "Mark Twain"; the folder must lose it too, or
// every book in that series gets its own author.
func TestASeriesWeldedOntoAnAuthorIsDropped(t *testing.T) {
	got := path(t, Book{Author: "Twain, Mark - Tom Sawyer 05", Title: "Tom Sawyer Abroad"})
	want := "/media/books/Mark Twain/Tom Sawyer Abroad"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// A role tail is NOT a series tail, and keeping it is what stops the name
// being read as an inversion.
func TestARoleTailSurvives(t *testing.T) {
	got := path(t, Book{Author: "Maurice Leblanc, Alexander Teixeira de Mattos - translator", Title: "Arsène Lupin"})
	if !strings.Contains(got, "Leblanc") || !strings.Contains(got, "translator") {
		t.Errorf("got %q, want the role kept", got)
	}
}

// A slash in a title would invent a directory level, and "../.." would climb
// out of the library root entirely. This is the one character class that is
// about safety rather than tidiness.
func TestNoTitleCanInventADirectoryOrEscapeTheRoot(t *testing.T) {
	for _, title := range []string{
		"Zenda/Rupert of Hentzau",
		"../../etc",
		"..",
		".hidden",
		"Back\\slash",
		"null\x00byte",
	} {
		got, err := StandardPath(root, Book{Author: "Somebody", Title: title})
		if err != nil {
			continue // A refusal is a fine answer; escaping is not.
		}
		if !strings.HasPrefix(got, root+"/") {
			t.Errorf("%q produced %q, which is outside the root", title, got)
		}
		rest := strings.TrimPrefix(got, root+"/")
		if strings.Count(rest, "/") != 1 {
			t.Errorf("%q produced %q — the standard is exactly two levels", title, rest)
		}
		if strings.Contains(rest, "..") {
			t.Errorf("%q produced %q, which contains a climb", title, rest)
		}
	}
}

// NAME_MAX is 255 BYTES, so a long title is cut, at a word.
func TestALongTitleIsCutToFitTheFileInsideIt(t *testing.T) {
	long := strings.Repeat("Waverley Novels Tales of My Landlord Old Mortality ", 12)
	b := Book{Author: "Walter Scott", Title: long}
	got := path(t, b)
	seg := got[strings.LastIndexByte(got, '/')+1:]
	if len(seg) > maxSegment {
		t.Errorf("directory segment is %d bytes, over the %d budget", len(seg), maxSegment)
	}
	// Whole words, not a cut through the middle of one.
	if strings.HasSuffix(seg, " ") || strings.HasSuffix(seg, "-") {
		t.Errorf("segment %q ends mid-cut", seg)
	}
}

// A multi-byte title must not be cut through the middle of a character: the
// result would not be valid UTF-8 and would render as a replacement glyph in
// every listing.
func TestALongTitleIsNeverCutThroughARune(t *testing.T) {
	got := path(t, Book{Author: "Somebody", Title: strings.Repeat("日本語のタイトル", 40)})
	seg := got[strings.LastIndexByte(got, '/')+1:]
	for i, r := range seg {
		if r == '�' {
			t.Fatalf("segment %q holds a broken rune at %d", seg, i)
		}
	}
}

// THE REFUSALS. StandardPath is total, so each of these has to come back as a
// named reason rather than as a path built from nothing.
func TestItRefusesRatherThanGuesses(t *testing.T) {
	for _, tc := range []struct {
		name string
		root string
		book Book
		want error
	}{
		{"no author", root, Book{Title: "The Monster Men"}, ErrNoAuthor},
		{"author is punctuation", root, Book{Author: "///", Title: "The Monster Men"}, ErrNoAuthor},
		{"author is a dot", root, Book{Author: ".", Title: "The Monster Men"}, ErrNoAuthor},
		{"no title", root, Book{Author: "Edgar Rice Burroughs"}, ErrNoTitle},
		{"title is punctuation", root, Book{Author: "Edgar Rice Burroughs", Title: "///"}, ErrNoTitle},
		{"title is control characters", root, Book{Author: "Edgar Rice Burroughs", Title: "\x01\x02"}, ErrNoTitle},
		{"relative root", "media/books", Book{Author: "A", Title: "B"}, ErrNoRoot},
		{"no root", "", Book{Author: "A", Title: "B"}, ErrNoRoot},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := StandardPath(tc.root, tc.book)
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v (path %q), want %v", err, got, tc.want)
			}
			if got != "" {
				t.Errorf("a refusal also returned a path: %q", got)
			}
		})
	}
}

// The year appears ONLY when the caller says two books of this title exist,
// and never otherwise — a year on every folder is one more thing that would
// have to be parsed back out, and it would churn the path the day a provider
// corrected a publication date.
func TestTheYearIsWrittenOnlyToTellTwoBooksApart(t *testing.T) {
	plain := path(t, Book{Author: "Edgar Rice Burroughs", Title: "The Monster Men", Year: 2005})
	if strings.Contains(plain, "2005") {
		t.Errorf("got %q — a year with nothing to disambiguate", plain)
	}
	marked := path(t, Book{Author: "Edgar Rice Burroughs", Title: "The Monster Men", Year: 2005, Disambiguate: true})
	if !strings.HasSuffix(marked, "/The Monster Men (2005)") {
		t.Errorf("got %q, want the year appended", marked)
	}
	// Asking to disambiguate with no year to do it with must not produce
	// "The Monster Men ()" — a name that says a year was meant and lost.
	noYear := path(t, Book{Author: "Edgar Rice Burroughs", Title: "The Monster Men", Disambiguate: true})
	if !strings.HasSuffix(noYear, "/The Monster Men") {
		t.Errorf("got %q, want no empty parentheses", noYear)
	}
}

// Idempotence at the naming layer: the same book must name the same path every
// time, including after a round trip through the path it just produced, or
// one book would be read under two names on alternate scans.
func TestNamingTheSamePathTwiceAgrees(t *testing.T) {
	for _, b := range []Book{
		{Author: "Burroughs, Edgar Rice", Title: "The Monster Men"},
		{Author: "E. Nesbit", Title: "The Phoenix and the Carpet: A Psammead Story"},
		{Author: "Twain, Mark - Tom Sawyer 05", Title: "Tom Sawyer Abroad"},
		{Author: "Somebody", Title: strings.Repeat("Long ", 200)},
	} {
		first := path(t, b)
		if second := path(t, b); first != second {
			t.Errorf("%+v named two paths:\n  %q\n  %q", b, first, second)
		}
		// And the segment it produced must survive being fed back in.
		seg := first[strings.LastIndexByte(first, '/')+1:]
		if again := Segment(seg, maxSegment); again != seg {
			t.Errorf("segment %q cleans to %q on a second pass", seg, again)
		}
	}
}

// CommonDir compares by SEGMENT, and this is the case that makes that
// necessary: a byte-wise prefix of two sibling folders is a directory neither
// file is in, and a title taken from it would be an invented folder name.
//
// Lived in internal/enrich until the filer needed the same answer. It moved
// rather than being copied: enrich takes this folder to re-derive a title from
// its leaf and the filer takes it to decide what to MOVE, so if the two
// ever disagreed about where a book lives, a rename would be computed against
// one folder and applied to another.
func TestCommonDir(t *testing.T) {
	cases := []struct {
		name string
		dirs []string
		want string
	}{
		{"one folder is its own answer", []string{"/books/The Monster Men"}, "/books/The Monster Men"},
		{"disc subfolders answer the folder above them",
			[]string{"/audio/The Monster Men/CD1", "/audio/The Monster Men/CD2"}, "/audio/The Monster Men"},
		{"a book with files at two depths answers the shallower",
			[]string{"/audio/The Monster Men", "/audio/The Monster Men/CD2"}, "/audio/The Monster Men"},
		{"siblings sharing a byte prefix are NOT one folder",
			[]string{"/books/The Monster Men", "/books/Monstermenvol2"}, "/books"},
		{"unrelated books share only the root, which is not a folder",
			[]string{"/a/One", "/b/Two"}, ""},
		{"nothing filed answers nothing", nil, ""},
		{"a trailing slash is not a segment",
			[]string{"/books/The Monster Men/", "/books/The Monster Men"}, "/books/The Monster Men"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := CommonDir(c.dirs); got != c.want {
				t.Errorf("CommonDir(%q) = %q, want %q", c.dirs, got, c.want)
			}
		})
	}
}

// The colon cannot reach a folder name: it is legal here and illegal on SMB,
// and the library is re-exported to desktops that would refuse the directory.
func TestASegmentCarriesNoCharacterWindowsRefuses(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"Zenda: Sophy", "Zenda - Sophy"},
		{"Barsoom:Under the Moons of Mars", "Barsoom-Under the Moons of Mars"},
		{`Who? What* "Why" <When> |How|`, "Who What Why When How"},
		// The replacement must not leave a run of spaces behind.
		{"A :  B", "A - B"},
	} {
		if got := Segment(tc.in, maxSegment); got != tc.want {
			t.Errorf("Segment(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
