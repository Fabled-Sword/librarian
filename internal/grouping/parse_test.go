package grouping

import (
	"strings"
	"testing"
)

// TestAwkwardNamesRoundTrip is the safety argument for ever renaming a
// folder.
//
// Parse each directory name, put it back together from the components, and
// compare. **Anything that does not round-trip is information a rename would
// destroy** — because after the rename, what the old name said exists only in
// whatever this parse captured.
//
// The names are one of each shape libraries file under: a series position in
// every form it takes, editions in each of their three spellings (a dash,
// parentheses, brackets, which a render must not swap), a part marker before
// and after an edition, a year, a trailing note the parser keeps without
// classifying, and names with no structure at all.
//
// It NAMES the failures and refuses to report a rate: the names that fail are
// the ones carrying something unusual, exactly the ones worth not losing.
func TestAwkwardNamesRoundTrip(t *testing.T) {
	names := []string{
		// Series positions: whole, range, list, part of one, and a CJK volume.
		"1 - Looking Backward (2008)",
		"1 - 1601 (2013)",
		"1-2 - Professor Challenger (2018)",
		"0.3; 3.4; 3.5; 3.7; 3.8 - Doctor Ox and Other Stories, Volume 2 (2015)",
		"1, part 2 - A Princess of Mars (2 of 3) (2014)",
		"下 - The Time Machine (2021)",
		"2 - The Man-Eaters of Tsavo Sylvie and Bruno 2 (2024)",
		// Editions, as a dash, in parentheses and in brackets, with and
		// without a part.
		"1 - The Monster Men - GraphicAudio (2007)",
		"The Monster Men (1 of 3) [Dramatized Adaptation]",
		"The Son of Tarzan (1 of 6) [Dramatized Adaptation]",
		"Five Weeks in a Balloon (Dramatized Adaptation)",
		"The Outlaw of Torn (Draft version)",
		"The Coral Island (Reissue)",
		"Martin Eden (First, First Edition)",
		"The Gods of Mars (10th Anniversary Edition)",
		// Trailing notes that are not editions, and a year alone.
		"The Hollow Needle (Inspector Arsène Lupin)",
		"The Green Flag (Sherlock Holmes)",
		"Zenda Sophy (Ruritanian Romances, #1) (amazon.ch)",
		"THE SECRET GARDEN (Classic Book) With illustration",
		"Summer (2018)",
		"Dead Men Tell No Tales and Other Stories (2017)",
		// Dashes that are part of the title, and no structure at all.
		"Sea Trader - Books 4-6",
		"Sea Trader Box Set - Books 4 - 6",
		"Doctor Ox and Other Stories Volume 2 - The Dead City & The Dark Earth Below",
		"Tarzan Series (Book 4 & 5) by Edgar Rice Burroughs 2 Books Collection Set",
		"Kilmeny of the Orchard A Novel",
	}

	var lost []string
	for _, leaf := range names {
		if got := ParseName(leaf).Render(); got != leaf {
			lost = append(lost, "\n  was: "+leaf+"\n  got: "+got)
		}
	}
	if len(lost) > 0 {
		t.Fatalf("%d of %d directory names do not survive a parse. Each one is "+
			"something a rename would erase:%s",
			len(lost), len(names), strings.Join(lost, ""))
	}
}

// TestTheRoundTripGuardCanFail falsifies the guard above.
//
// A check that passes on broken input is worse than no check, because it reads
// as coverage. So: drop a component on the floor and confirm the comparison
// notices. If this test ever passes with the line commented out, the guard it
// vouches for is decorative.
func TestTheRoundTripGuardCanFail(t *testing.T) {
	const leaf = "1 - The Monster Men - GraphicAudio (2007)"
	n := ParseName(leaf)
	if n.Render() != leaf {
		t.Fatalf("the case this test is built on does not round-trip: %q", n.Render())
	}

	// Exactly what a parser that had never heard of editions would produce.
	n.Edition, n.EditionForm = "", ""
	if n.Render() == leaf {
		t.Fatal("a Name with its edition removed still rendered the original; " +
			"the round-trip comparison cannot detect a dropped component")
	}

	// And an ORDER dropped rather than a component: a Dramatized Adaptation
	// folder coming back with its part and edition swapped.
	const both = "The Monster Men (1 of 3) [Dramatized Adaptation]"
	m := ParseName(both)
	if m.Render() != both {
		t.Fatalf("the order case does not round-trip: %q", m.Render())
	}
	m.PartFirst = !m.PartFirst
	if m.Render() == both {
		t.Fatal("a Name with its part and edition order flipped still rendered the original; " +
			"the round-trip comparison cannot detect a lost order")
	}
}

// The shapes, stated one at a time. The round-trip guard proves nothing was
// LOST; these prove the components mean what they say — a name can survive
// intact while every field is wrong.
func TestNamesComeApartCorrectly(t *testing.T) {
	for _, tc := range []struct {
		leaf string
		want Name
	}{
		// The most common shape.
		{"7 - The Polish Jew (2017)", Name{Position: "7", Title: "The Polish Jew", Year: "2017"}},

		// "1601" is the TITLE — not a sequence. A parser
		// that read trailing digits as a number would lose the book's name.
		{"1 - 1601 (2013)", Name{Position: "1", Title: "1601", Year: "2013"}},

		// Five series positions on one collection. work_series.position is
		// numeric and can hold none of this, which is why Position is a string.
		{"0.3; 3.4; 3.5; 3.7; 3.8 - Doctor Ox and Other Stories, Volume 2 (2015)",
			Name{Position: "0.3; 3.4; 3.5; 3.7; 3.8", Title: "Doctor Ox and Other Stories, Volume 2", Year: "2015"}},

		// One volume of a book sold in parts: the "part 2" beside the position
		// names the volume the "(2 of 3)" does, and neither is in the title.
		{"1, part 2 - A Princess of Mars (2 of 3) (2014)",
			Name{Position: "1", LeadPart: "part 2", Title: "A Princess of Mars", Part: "2 of 3", Year: "2014"}},

		// A range, which is also not a number.
		{"1-2 - Professor Challenger (2018)", Name{Position: "1-2", Title: "Professor Challenger", Year: "2018"}},

		// An edition marker in the place an author often sits.
		{"1 - The Monster Men - GraphicAudio (2007)",
			Name{Position: "1", Title: "The Monster Men", Edition: "GraphicAudio", EditionForm: "dash", Year: "2007"}},

		// Part-of-N and a bracketed edition together, part first, the usual
		// order.
		{"The Monster Men (1 of 3) [Dramatized Adaptation]",
			Name{Title: "The Monster Men", Part: "1 of 3", Edition: "Dramatized Adaptation", EditionForm: "bracket", PartFirst: true}},
		// And the other order. A parser that set PartFirst whenever both were
		// present fails here.
		{"The Monster Men [Dramatized Adaptation] (1 of 3)",
			Name{Title: "The Monster Men", Part: "1 of 3", Edition: "Dramatized Adaptation", EditionForm: "bracket"}},

		// THE PAIR THAT NEEDS A VOCABULARY. Same syntax, different meanings:
		// one is an edition, the other is the series the book is in. Guessing
		// would file The Outlaw of Torn under a series called "Draft version".
		{"The Outlaw of Torn (Draft version)",
			Name{Title: "The Outlaw of Torn", Edition: "Draft version", EditionForm: "paren"}},
		{"The Hollow Needle (Inspector Arsène Lupin)",
			Name{Title: "The Hollow Needle", Extra: "Inspector Arsène Lupin"}},

		// An audiobook manager's file stem: every " - " segment is title or author, and
		// none of them is an edition. Splitting on the last one would be wrong
		// about all of them.
		{"1 - Dark Tales - Bram Stoker - 1601 (2013)",
			Name{Position: "1", Title: "Dark Tales - Bram Stoker - 1601", Year: "2013"}},

		// Nothing to take off.
		{"The Story of a Peasant", Name{Title: "The Story of a Peasant"}},
	} {
		if got := ParseName(tc.leaf); got != tc.want {
			t.Errorf("ParseName(%q)\n  got  %+v\n  want %+v", tc.leaf, got, tc.want)
		}
	}
}
