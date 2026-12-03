package grouping

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

// A directory name is a RECORD, and it is the only copy.
//
// `1 - Sylvie and Bruno's Fairy Garden - GraphicAudio (2021)` states a
// series position, a title, an edition and a year. Today all four arrive as one
// undifferentiated string, so those facts exist on disk and nowhere else — and
// the moment anything renames the folder they exist nowhere at all. That is why
// this file has to come before any reshaping: the parse is what makes a rename
// survivable.
//
// It already costs us. `The Monster Men - GraphicAudio` is catalogued with
// `authors: ["GraphicAudio"]`, because an edition marker fused into a title
// reached the contributor reader as if it were a person.
//
// SHAPES BORROWED, not code. Audiobookshelf's server/utils/scandir.js parses
// the directory, which is exactly this problem, and its vocabulary is the
// starting point: an ASIN in square brackets, a narrator in braces, a
// `vol./volume/book N` sequence, a year, and a subtitle after the first " - ".
// Release-name parsers in other book managers contribute the idea of an
// EDITION VOCABULARY — a word list that tells a decoration from a title.
// Nothing here is copied from any of them, and the debt is recorded rather
// than absorbed.
//
// Where they stop being useful is real libraries' own names. Most end in a
// bracketed year, most open with a series position, and two of the shapes
// below appear in none of them:
//
//	1 - 1601 (2013)                          "1601" is the TITLE, not a position
//	0.3; 3.4; 3.5; 3.7; 3.8 - Stories …    five series positions on one book
//	The Monster Men (1 of 3) [Dramatized Adaptation]
//	The Outlaw of Torn (Draft version)             a parenthetical EDITION
//	The Hollow Needle (Inspector Arsène Lupin)   a parenthetical SERIES

// Name is one directory name taken apart.
//
// Every field is the text as it was FILED, not normalised. Normalising is
// NormalizeTitle's job and happens to a parsed title; doing it here would mean
// the components could no longer be put back together, and putting them back
// together is the only proof that nothing was lost.
type Name struct {
	// Position is the series position as filed: "1", "1-2", "0.3; 3.4; 3.5",
	// or a CJK volume marker. A STRING, because work_series.position being
	// numeric is a known defect and real directories carry positions no
	// numeric column can hold.
	Position string
	// LeadPart is the volume written beside the position, as filed: the
	// "part 3" of `1, part 3 - A Princess of Mars (3 of 3)`. It names the same
	// part the "(3 of 3)" marker does, and it is not part of the title. Which
	// part this is comes from Part; this is kept so the name round-trips.
	LeadPart string
	Title    string
	// Edition is what distinguishes one printing from another —
	// "GraphicAudio", "Dramatized Adaptation", "Draft version". It has no
	// column yet; capturing it is what makes adding one an informed decision.
	Edition string
	// EditionForm is which spelling it was filed in: "dash", "paren" or
	// "bracket". The FORM is information too, and dropping it kept real names
	// from round-tripping — `The Outlaw of Torn (Draft version)` came back as
	// `The Outlaw of Torn - Draft version`, which is a rename nobody asked for. A
	// canonical reshape may later choose one form on purpose; that is a
	// decision, and this is what makes it one rather than an accident.
	EditionForm string
	// Part is "1 of 3": one release split across several folders. NOT a series
	// position, and it must never be stored as one — three parts of one
	// audiobook filed as three series entries is a worse catalogue than none.
	Part string
	// PartFirst says the part marker was filed BEFORE the edition —
	// `The Monster Men (1 of 3) [Dramatized Adaptation]` — rather than after it. Order
	// is information for the same reason EditionForm is: real names carrying
	// both a part and an edition file the part first, and a parse that forgot
	// the order would render every one of them as a rename nobody asked for.
	// Only meaningful when both are present; false renders the edition first.
	PartFirst bool
	// Extra is a trailing parenthetical that is not a year, a part or a
	// recognised edition — "(Inspector Arsène Lupin)". Kept verbatim and
	// deliberately unclassified: guessing that it is a series would file
	// `The Outlaw of Torn (Draft version)` under a series called "Draft version".
	Extra string
	Year  string
}

var (
	// Anchored at the end, which is where all 73 of them sit.
	trailingYear = regexp.MustCompile(`\s*\((1[89]\d{2}|20\d{2})\)\s*$`)
	// "(1 of 3)", "(2 of 3)". Some audiobook managers' marker for one release split across folders.
	partOfN = regexp.MustCompile(`\s*\((\d+)\s+of\s+(\d+)\)`)
	// A trailing [bracketed] decoration: "[Dramatized Adaptation]".
	bracketed = regexp.MustCompile(`\s*\[([^\]]+)\]\s*$`)
	// A trailing (parenthetical) of any kind, once the year and part are gone.
	parenthetical = regexp.MustCompile(`\s*\(([^)]+)\)\s*$`)
	// A leading series position followed by " - ".
	//
	// Digits, dots, commas, semicolons, hyphens and spaces only — so
	// "0.3; 3.4; 3.5; 3.7; 3.8 - Doctor Ox and Other Stories" is one position and
	// "Sylvie and Bruno - GraphicAudio" is not. A position is a NUMBER or a list of
	// them; anything else leading is part of the title.
	leadingPosition = regexp.MustCompile(`^([\d]+[\d.,;\s-]*?)\s+-\s+`)
	// A series position and the volume's part: "1, part 3 - ". The separators
	// are matched exactly, because Render writes them back exactly; a name
	// spaced any other way keeps the prefix in its title, as before.
	leadingPositionPart = regexp.MustCompile(`^(\d[\d.]*), ((?i:part) \d+) - `)
)

// editionWords are the words that make a decoration a decoration.
//
// The idea is borrowed (see the top of this file). It is a word list rather
// than a rule because `The Outlaw of Torn (Draft version)` and `The Hollow Needle (Inspector Arsène Lupin)`
// are the SAME SYNTAX meaning different things, and only a vocabulary tells
// them apart. An unrecognised parenthetical stays unclassified rather than
// being guessed at — see Name.Extra.
//
// Lowercase; matched against a lowercased candidate.
var editionWords = []string{
	"graphicaudio", "dramatized", "dramatised", "adaptation", "full cast",
	"unabridged", "abridged", "version", "edition", "anniversary",
	"remastered", "deluxe", "special", "bonus", "reissue", "draft",
}

// IsEdition asks the vocabulary whether a string is a decoration.
//
// Exported because the parse is not the only thing that meets an edition
// marker. Audiobookshelf splits the same directory names we do, and where it
// read `1 - The Monster Men - GraphicAudio (2007)` it wrote `authors: ["GraphicAudio"]`
// into the sidecar — so the marker arrives a second time dressed as a person,
// and ingest needs the same vocabulary to recognise it.
func IsEdition(s string) bool {
	low := strings.ToLower(s)
	for _, w := range editionWords {
		if strings.Contains(low, w) {
			return true
		}
	}
	return false
}

// qualifierWords are the words a folder may be named with and nothing else
// when it holds one recording of the book named by the folder above it:
// `Captain Blood/Abridged`, `Captain Blood/Unabridged`. The
// edition vocabulary less "bonus" and "draft" — a Bonus folder holds bonus
// material, not the book, and must not become a second edition of it.
var qualifierWords = map[string]bool{
	"graphicaudio": true, "dramatized": true, "dramatised": true, "adaptation": true,
	"full": true, "cast": true, "unabridged": true, "abridged": true, "version": true,
	"edition": true, "anniversary": true, "remastered": true, "deluxe": true,
	"special": true, "reissue": true,
}

// IsQualifierFolder says a folder's WHOLE name is an edition qualifier —
// "Abridged", "[Unabridged]", "Full Cast" — so the book it holds is named by
// its parent, and this name is only the edition.
func IsQualifierFolder(name string) bool {
	words := strings.FieldsFunc(strings.ToLower(name), func(r rune) bool {
		return !unicode.IsLetter(r)
	})
	if len(words) == 0 {
		return false
	}
	for _, w := range words {
		if !qualifierWords[w] {
			return false
		}
	}
	return true
}

// ParseName takes a directory leaf apart.
//
// ORDER IS THE DESIGN. The most anchored decorations come off first — a year
// can only be at the end, a part marker has a shape nothing else has — and the
// positional guesses come last, when there is least left to misread. Running
// the loose patterns first would let " - " inside a title eat a real word.
func ParseName(leaf string) Name {
	var n Name
	s := strings.TrimSpace(leaf)

	// 1. The year. Anchored, unambiguous, and always last in practice.
	if m := trailingYear.FindStringSubmatch(s); m != nil {
		n.Year = m[1]
		s = strings.TrimSpace(trailingYear.ReplaceAllString(s, ""))
	}

	// 2. The part marker. Its shape — "(N of N)" — belongs to nothing else, so
	// it can be lifted from anywhere in the name rather than only the end.
	//
	// Only the first one, and WHERE it sat is kept: an edition found after this
	// point that started at or beyond that spot was filed after the part. See
	// Name.PartFirst. A second marker, if a name ever carries one, stays in the
	// title — where the guard will see it — rather than vanishing.
	partAt := -1
	if loc := partOfN.FindStringSubmatchIndex(s); loc != nil {
		n.Part = s[loc[2]:loc[3]] + " of " + s[loc[4]:loc[5]]
		partAt = loc[0]
		s = strings.TrimSpace(s[:loc[0]] + s[loc[1]:])
	}

	// 3. A trailing [bracket] is a decoration — a book whose title ends in
	// one is vanishingly rare.
	if loc := bracketed.FindStringSubmatchIndex(s); loc != nil {
		n.Edition, n.EditionForm = strings.TrimSpace(s[loc[2]:loc[3]]), "bracket"
		n.PartFirst = partAt >= 0 && loc[0] >= partAt
		s = strings.TrimSpace(s[:loc[0]])
	}

	// 4. A trailing (parenthetical) is an edition only if it SAYS so. Anything
	// else is kept whole and unclassified rather than guessed at.
	if loc := parenthetical.FindStringSubmatchIndex(s); loc != nil {
		inner := strings.TrimSpace(s[loc[2]:loc[3]])
		if IsEdition(inner) && n.Edition == "" {
			n.Edition, n.EditionForm = inner, "paren"
			n.PartFirst = partAt >= 0 && loc[0] >= partAt
		} else {
			n.Extra = inner
		}
		s = strings.TrimSpace(s[:loc[0]])
	}

	// 5. The leading series position, with the volume's part beside it when
	// the name has one.
	if m := leadingPositionPart.FindStringSubmatch(s); m != nil {
		n.Position, n.LeadPart = m[1], m[2]
		s = strings.TrimSpace(s[len(m[0]):])
	} else if m := leadingPosition.FindStringSubmatch(s); m != nil {
		n.Position = strings.TrimRight(strings.TrimSpace(m[1]), " -")
		s = strings.TrimSpace(s[len(m[0]):])
	}

	// 6. What is left is the title, unless its LAST " - " segment names an
	// edition. Only the last, and only when the vocabulary recognises it:
	// "1 - Dark Tales - Bram Stoker - 1601" is an audio file stem whose
	// segments are all title and author, and splitting it here would be wrong
	// about every one of them.
	if n.Edition == "" {
		if i := strings.LastIndex(s, " - "); i > 0 {
			if tail := strings.TrimSpace(s[i+3:]); IsEdition(tail) {
				n.Edition, n.EditionForm = tail, "dash"
				s = strings.TrimSpace(s[:i])
			}
		}
	}
	n.Title = s
	return n
}

// PartNumbers splits "1 of 3" into its two integers, or zeroes.
//
// Parsed here rather than stored as two fields, because the round-trip guard
// compares STRINGS and a Name that carried both a text form and a numeric one
// could disagree with itself. The database gets the numbers; the parse keeps
// the text it read.
func (n Name) PartNumbers() (index, count int) {
	if n.Part == "" {
		return 0, 0
	}
	if _, err := fmt.Sscanf(n.Part, "%d of %d", &index, &count); err != nil {
		return 0, 0
	}
	if index < 1 || count < 1 || index > count {
		return 0, 0
	}
	return index, count
}

// Render puts a Name back together.
//
// The inverse of ParseName, and the entire safety argument for ever renaming a
// folder: if Render(ParseName(x)) is not x, then parsing x DROPPED something,
// and a rename would have destroyed it.
//
// Deliberately NOT a recording of the original string. Reassembling from the
// semantic fields is what makes the check able to fail — a Render that
// replayed captured substrings would round-trip by construction and prove
// nothing.
func (n Name) Render() string {
	var b strings.Builder
	if n.Position != "" {
		b.WriteString(n.Position)
		if n.LeadPart != "" {
			b.WriteString(", ")
			b.WriteString(n.LeadPart)
		}
		b.WriteString(" - ")
	}
	b.WriteString(n.Title)
	// Before the edition when that is how it was filed. A dash edition is not
	// preceded by a part in practice, so PartFirst is only ever set against
	// a bracket or a parenthetical.
	if n.Part != "" && n.PartFirst {
		b.WriteString(" (")
		b.WriteString(n.Part)
		b.WriteString(")")
	}
	if n.Edition != "" {
		// Back into the form it was filed in. "dash" is the default because it
		// is the dominant spelling in practice, and because a Name built by
		// hand — a future rename proposing an edition — should not have to
		// know the vocabulary of forms to render at all.
		switch n.EditionForm {
		case "bracket":
			b.WriteString(" [")
			b.WriteString(n.Edition)
			b.WriteString("]")
		case "paren":
			b.WriteString(" (")
			b.WriteString(n.Edition)
			b.WriteString(")")
		default:
			b.WriteString(" - ")
			b.WriteString(n.Edition)
		}
	}
	if n.Part != "" && !n.PartFirst {
		b.WriteString(" (")
		b.WriteString(n.Part)
		b.WriteString(")")
	}
	if n.Extra != "" {
		b.WriteString(" (")
		b.WriteString(n.Extra)
		b.WriteString(")")
	}
	if n.Year != "" {
		b.WriteString(" (")
		b.WriteString(n.Year)
		b.WriteString(")")
	}
	return b.String()
}
