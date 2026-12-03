package grouping

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// Edition-flavour suffixes that describe the RELEASE rather than the work, and
// so must not make one book look like two.
//
// The need: an audiobook such as `5 - The Valley of the Moon` can carry both
// "The Valley of the Moon" and "The Valley of the Moon (Unabridged)" across its
// own files. Without
// stripping these the album-consistency signal dissents against itself and a
// perfectly ordinary book lands in the review queue.
var editionSuffix = regexp.MustCompile(
	`(?i)[\s\-–—]*[\[(]?\s*(un)?abridged\s*[\])]?$|` +
		`(?i)[\s\-–—]*[\[(]?\s*dramati[sz]ed(\s+adaptation)?\s*[\])]?$|` +
		`(?i)[\s\-–—]*[\[(]?\s*(audiobook|audio\s*book|full[\s-]?cast)\s*[\])]?$`)

var nonAlnum = regexp.MustCompile(`[^\p{L}\p{N}]+`)

// leading article, for sort-friendly comparison
var leadingArticle = regexp.MustCompile(`(?i)^(the|a|an)\s+`)

// NormalizeTitle folds a title or album to a comparison key.
//
// Deliberately aggressive, because it is only ever compared against another
// key — the original is what gets displayed, and provenance keeps it. It strips
// edition suffixes, then leading articles, then everything that is not a letter
// or a digit.
//
// The last step is what makes "Alice's Adventures in Wonderland" and
// "Alice’s Adventures in Wonderland" the same string: those two turn up as
// separate series directories in real libraries and differ only in a
// straight versus curly apostrophe.
func NormalizeTitle(s string) string {
	s = strings.TrimSpace(s)
	// Repeat: "The Outlaw of Torn (Unabridged) [Dramatized Adaptation]" carries two.
	for i := 0; i < 3; i++ {
		stripped := strings.TrimSpace(editionSuffix.ReplaceAllString(s, ""))
		if stripped == s || stripped == "" {
			break
		}
		s = stripped
	}
	s = leadingArticle.ReplaceAllString(s, "")
	s = nonAlnum.ReplaceAllString(strings.ToLower(s), "")
	return s
}

// A series position in front of a filed title: "1 - ", "11 - ", "1-2 - ",
// "1, part 2 - ", "0.3; 3.4; 3.5; 3.7; 3.8 - ".
//
// Two rules keep this from eating real titles, and both are load-bearing:
//
//  1. Everything before the separator must BE a position — digits with their
//     own punctuation, or the word "part" and a number, repeated. One letter
//     and the whole thing stops matching, which is what saves
//     "Sylvie and Bruno's Fairy Garden - GraphicAudio".
//  2. The separator is a SPACED dash. Without the spaces, "1-2 - Professor
//     Challenger" splits at the first hyphen and yields "2 - Professor Challenger" — a
//     series range is a real filing form and must survive as one.
//
// Stripping a title is worse than failing to strip decoration, so anything
// ambiguous is left alone.
var filedPosition = regexp.MustCompile(
	`(?i)^(?:\d[\d.,;\-]*|part\s*[\d.]+)` +
		`(?:[\s,;]+(?:\d[\d.,;\-]*|part\s*[\d.]+))*` +
		`\s+[-–—]\s+`)

// A year the directory is filed under: "(2012)".
var filedYear = regexp.MustCompile(`\s*\((?:1[89]|20)\d{2}\)\s*$`)

// StripFiling removes the decoration a FILED name carries and a title does not:
// a series position in front and a year behind.
//
//	"1 - The Monster Men (2012)"                    -> "The Monster Men"
//	"0.3; 3.4; 3.5 - Doctor Ox and Other Stories" -> "Doctor Ox and Other Stories"
//
// Returns a DISPLAY string — the original casing and punctuation are kept, so
// this is what a reader sees. NormalizeFiledTitle folds the result for
// comparison.
//
// NEVER STRIPS TO NOTHING. A title reduced to the empty string would compare
// equal to every other empty one, which is how everything merges with
// everything; the original comes back instead.
func StripFiling(s string) string {
	out := strings.TrimSpace(filedYear.ReplaceAllString(strings.TrimSpace(s), ""))
	out = strings.TrimSpace(filedPosition.ReplaceAllString(out, ""))
	if out == "" {
		return strings.TrimSpace(s)
	}
	return out
}

// NormalizeFiledTitle folds a DIRECTORY name for comparison against a title.
//
// The reason this exists: across the sidecar-bearing directories of a real
// library, comparing with NormalizeTitle alone almost never agreed. The check
// that used it was written to reject the sidecars that name a different book
// and was instead rejecting nearly all of them, including every honest one — so a sidecar's ASIN and ISBN were never trusted
// by anything. With the decoration stripped most agree, and the ones that
// still do not are genuinely different strings ("The Cave Girl Part 1",
// "BK 13 The Valley of Fear Disc 03") that SHOULD be rejected.
func NormalizeFiledTitle(s string) string {
	return NormalizeTitle(StripFiling(s))
}

// NormalizeSubject folds a genre or tag label to a comparison key.
//
// Case and punctuation only. Deliberately NOT NormalizeTitle, which strips
// edition suffixes and would reduce the real genre value "Audiobook" — common
// in audiobook tags — to the empty string, collapsing it onto every other label
// that normalised to nothing.
//
// And deliberately not braver than this. "Science Fiction And Fantasy" stays
// separate from "Science Fiction & Fantasy": they are different strings from
// different sources, and deciding they mean one thing is a vocabulary judgement
// that belongs to a provider, not to a fold.
func NormalizeSubject(s string) string {
	return nonAlnum.ReplaceAllString(strings.ToLower(strings.TrimSpace(s)), "")
}

// NormalizePerson folds a contributor name to a comparison key, handling the
// "Lastname, Firstname" inversion.
//
// Both forms turn up in a library's own metadata, sometimes for
// the same person: "Burroughs, Edgar Rice" beside "Edgar Rice Burroughs", "Merritt, Abraham"
// beside "Abraham Merritt". Cross-library work matching has to go through names —
// an audiobook and an ebook of one book rarely share an ISBN or ASIN — so
// this is load-bearing rather than cosmetic.
//
// A spaced-dash TAIL that is not a role is dropped first: a library may
// file "Twain, Mark - Tom Sawyer 05", a series welded onto the
// author, and without this it never compares equal to "Mark Twain" — the
// same author, as Hardcover confirmed. A tail that IS a role
// ("Maurice Leblanc, Alexander Teixeira de Mattos - translator") is kept, and keeps that name
// from being read as an inversion.
func NormalizePerson(s string) string {
	return nonAlnum.ReplaceAllString(strings.ToLower(PersonDisplay(s)), "")
}

// PersonDisplay is NormalizePerson's first half, stopping before the fold to a
// comparison key: the same tail-strip, the same inversion, still readable.
//
// SPLIT OUT FOR filing.StandardPath, which needs the writable form of
// exactly the name NormalizePerson would have folded. A folder called
// "edgarriceburroughs" is not a standard, and the alternative — a second
// inversion written next to this one — is how two derivations of one rule
// drift apart. NormalizePerson now calls this, so there is one
// place where "Burroughs, Edgar Rice" becomes "Edgar Rice Burroughs" and the fold
// cannot disagree with the folder name.
//
// Whitespace is collapsed here rather than left to the fold, which removed it
// along with every other non-alphanumeric: "Agnes  Ward", with two spaces
// in a FLAC composer tag, is a real shape, and a directory would
// keep both.
func PersonDisplay(s string) string {
	s = strings.TrimSpace(s)
	if m := personTail.FindStringSubmatchIndex(s); m != nil && !roleTail.MatchString(s[m[2]:m[3]]) {
		s = strings.TrimSpace(s[:m[0]])
	}
	if i := strings.Index(s, ","); i > 0 {
		last, rest := s[:i], strings.TrimSpace(s[i+1:])
		// Only invert when the tail looks like given names, not when it is a
		// suffix ("Jr.", "III") or a role the directory name welded on
		// ("Maurice Leblanc, Alexander Teixeira de Mattos - translator").
		if rest != "" && !strings.Contains(rest, "-") && len(strings.Fields(rest)) <= 3 &&
			!isNameSuffix(rest) {
			s = rest + " " + last
		}
	}
	return strings.Join(strings.Fields(s), " ")
}

// SplitPeople takes apart list entries that hold several people in one string.
//
// A sidecar's people fields are LISTS, and most writers use them as lists — but
// not all. `Phantasmagoria` states one narrator, "Charles Darwin/Taylor
// Quinn/Alex Rowe", and the catalogue showed a single person by that name.
// `Flatland` states "Abbott, Edwin A.;" with a trailing separator.
//
// SLASH AND SEMICOLON ONLY, and the comma is left alone on purpose: in a
// library a comma means "Lastname, Firstname" — ebook sidecars often write
// authors that way — and splitting "Morris, William" would invent two people. "&" and
// "and" are left alone for the same reason: "Full Cast & Narrator" and a
// studio named "Simon and Schuster" are single names.
//
// Order is kept, because ordinal 0 is the primary credit, and a name repeated
// across entries — the same person in two spellings — keeps its first place.
func SplitPeople(entries []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, entry := range entries {
		for _, name := range strings.FieldsFunc(entry, func(r rune) bool { return r == '/' || r == ';' }) {
			name = strings.TrimSpace(name)
			key := NormalizePerson(name)
			if key == "" || seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, name)
		}
	}
	return out
}

// personTail is " - anything" at the end of a name; roleTail says the anything
// names what the person did.
var (
	personTail = regexp.MustCompile(`\s+-\s+(.+)$`)
	roleTail   = regexp.MustCompile(`(?i)^(?:translat|narrat|read by|edit|illustrat|foreword|introduc|afterword|contribut|adapt)`)
)

func isNameSuffix(s string) bool {
	switch strings.ToLower(strings.TrimRight(s, ".")) {
	case "jr", "sr", "ii", "iii", "iv", "phd", "md":
		return true
	}
	return false
}

// partOfPattern matches the "(N of M)" token that distinguishes parts of one
// release from duplicates of it.
//
// This is the difference between merging and deleting. `A Princess of Mars
// (2 of 3)` and `(3 of 3)` share ASIN B0FAKE0006; a dedupe that trusted the
// identifier would throw away half the book.
var partOfPattern = regexp.MustCompile(`(?i)\b\(?\s*(\d+)\s*of\s*(\d+)\s*\)?`)

// PartOf reports the part number and total encoded in a name, if any.
func PartOf(name string) (part, total int, ok bool) {
	m := partOfPattern.FindStringSubmatch(name)
	if m == nil {
		return 0, 0, false
	}
	part = atoiSafe(m[1])
	total = atoiSafe(m[2])
	// "1 of 1" is not a part, it is a whole; and a part beyond the total is
	// nonsense we decline to interpret.
	if total < 2 || part < 1 || part > total {
		return 0, 0, false
	}
	return part, total, true
}

func atoiSafe(s string) int {
	n := 0
	for i := 0; i < len(s); i++ {
		if !isDigit(s[i]) {
			return 0
		}
		n = n*10 + int(s[i]-'0')
		if n > 1<<20 {
			return 0
		}
	}
	return n
}

// Three-letter and English-name forms of the languages a book library commonly
// holds, plus the handful anyone is likely to add next.
//
// A TABLE, not a dependency. golang.org/x/text/language parses BCP 47 properly
// and is the right answer for a system that must handle every tag; this one
// has to fold twelve observed values into a comparison key, and buying a
// module for that is not a trade worth making.
var languageAliases = map[string]string{
	"eng": "en", "english": "en",
	"spa": "es", "esp": "es", "spanish": "es", "castellano": "es",
	"fra": "fr", "fre": "fr", "french": "fr",
	"deu": "de", "ger": "de", "german": "de",
	"ita": "it", "italian": "it",
	"por": "pt", "portuguese": "pt",
	"rus": "ru", "russian": "ru",
	"nld": "nl", "dut": "nl", "dutch": "nl",
	"jpn": "ja", "japanese": "ja",
	"zho": "zh", "chi": "zh", "chinese": "zh",
	"swe": "sv", "swedish": "sv",
	"pol": "pl", "polish": "pl",
}

// NormalizeLanguage folds a stated language to a two-letter code, or "" when
// there is nothing usable.
//
// This field arrives from whatever Audiobookshelf, an audiobook manager or an ID3 tag happened to write: "en",
// "English", "eng", "en-US", "En", "en-GB" are all the same language and
// all turn up in one library. Nothing can filter or match until they are one string.
//
// The region is dropped. en-US and en-GB are the same language for every
// question this system asks — "is this book in the language this library
// expects" — and keeping the region would make two shelves of English books
// disagree with each other.
//
// "und" is the ISO 639-2 code for "undetermined" and means the same thing as
// blank: not a language, and never a mismatch.
func NormalizeLanguage(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	// Region and script subtags: en-US, zh-Hans, pt_BR.
	if i := strings.IndexAny(s, "-_"); i > 0 {
		s = s[:i]
	}
	s = nonAlnum.ReplaceAllString(s, "")
	if s == "" || s == "und" || s == "mul" || s == "zxx" {
		return ""
	}
	if code, ok := languageAliases[s]; ok {
		return code
	}
	// Already a two-letter code, or something we have no alias for. Returned
	// as-is rather than discarded: an unknown code that is CONSISTENT still
	// compares correctly against itself, and discarding it would silently turn
	// a real language into "unknown".
	return s
}

// Audible browse categories that Audiobookshelf filed as if they were series.
//
// When its provider match failed, ABS wrote the store CATEGORY into the series
// slot, and libraries carry the result as real directories:
// `Ecology (Kindle Store)`, `Dystopian Fiction (Books)`, `Humorous Science
// Fiction (Books)`, `Teen & Young Adult Coming of Age Fantasy eBooks`. The
// position that comes with one is equally meaningless — `18 - Uncle Tom's Cabin`
// is an index into a browse list, not a place in a series.
//
// Matched on the store MARKER rather than on anything genre-shaped, because
// guessing at "is this a genre" would eventually eat a real series: `The
// Romans Nationaux graphic novels` and `Barsoom, Era 2 Thuvia & Carthoris` both read like
// categories and are not. One survivor is known and accepted — `Superhero
// Science Fiction` carries no marker, and filtering it would need a rule loose
// enough to be dangerous. It shows as a one-book series until the folder is
// renamed or a provider says otherwise.
var storeCategory = regexp.MustCompile(
	`(?i)\s*\(\s*(books|kindle store|audible[^)]*|e-?books?)\s*\)$|` +
		`(?i)\s+e-?books?$`)

// IsStoreCategory reports whether a series name is really a shop's shelf label.
func IsStoreCategory(s string) bool {
	return storeCategory.MatchString(strings.TrimSpace(s))
}

// Audiobookshelf writes a series as "Name #Position" in one string.
var seriesPosition = regexp.MustCompile(`^(.*?)\s*#\s*([^#]*)$`)

// A language tag ABS appends to a series name: "Zenda (en)", "The War in the Air (en)".
//
// Two letters, optionally with a region. Narrow on purpose: the same library
// files "The Outlaw of Torn [Dramatized Adaptation] (2 Parts)" and "Humorous Science
// Fiction (Books)", and only the former is a parenthetical this must leave
// alone — the latter is a store category, handled above.
var seriesLanguageTag = regexp.MustCompile(`\s*\(\s*[A-Za-z]{2}(?:[-_][A-Za-z]{2,4})?\s*\)\s*$`)

// PlaceholderSpellings is how a broken tag writer spells a field it had no value
// for: the field's own name, or that name missing its first letter.
//
// A real shape, not an imagined one. `Phantasmagoria` here was
// encoded by Lavf57.26.100, whose ID3v2.3 TXXX frames echo their own
// descriptions — SUBTITLE=UBTITLE, SERIES=ERIES, PART=A — and whatever wrote
// the book's metadata.json copied them in as `series: ["ERIES #A"]` and
// `subtitle: "UBTITLE"`. The book was filed in a series called ERIES.
//
// Exactly two spellings, both folded to lower case, because the rule has to be
// narrow enough never to eat a real value: no series is called "Eries" and no
// book is subtitled "Ubtitle", but loosening this to any truncation would reach
// real words. One place so the scanner and the catalogue repair cannot
// disagree about what a placeholder is.
func PlaceholderSpellings(field string) []string {
	f := strings.ToLower(strings.TrimSpace(field))
	if len(f) < 2 {
		return []string{f}
	}
	return []string{f, f[1:]}
}

// IsPlaceholder reports whether value is field's placeholder echo.
func IsPlaceholder(value, field string) bool {
	v := strings.ToLower(strings.TrimSpace(value))
	if v == "" {
		return false
	}
	for _, p := range PlaceholderSpellings(field) {
		if v == p {
			return true
		}
	}
	return false
}

// ParseSeries reads one of a sidecar's series strings.
//
//	"Romans Nationaux #7"     -> "Romans Nationaux", "7"
//	"Zenda (en) #9"       -> "Zenda", "9"
//	"Sylvie and Bruno"        -> "Sylvie and Bruno", ""
//	"Ecology (Kindle Store) #11" -> not a series
//
// ok is false for a store category, which ABS wrote into the series field the
// same way it wrote it into the directory tree — and for a placeholder echo,
// "ERIES #A", which is a tag writer's bug rather than a series. See
// PlaceholderSpellings. Rejecting it here is what lets the folder's own series
// through: the sidecar offering nothing is the condition SeriesEntries falls
// back on.
//
// The language tag is stripped from the DISPLAY name as well as from the
// comparison key: it is an artifact of whichever provider row ABS matched, not
// part of what the series is called, and "Zenda (en)" beside "Zenda" on a book
// page would read as two different things.
func ParseSeries(raw string) (name, position string, ok bool) {
	raw = strings.TrimSpace(raw)
	name = raw
	if m := seriesPosition.FindStringSubmatch(raw); m != nil {
		name, position = strings.TrimSpace(m[1]), strings.TrimSpace(m[2])
	}
	name = strings.TrimSpace(seriesLanguageTag.ReplaceAllString(name, ""))
	if name == "" || IsStoreCategory(name) || IsPlaceholder(name, "series") {
		return "", "", false
	}
	return name, position, true
}

// FiledPosition returns the series position a filed directory name carries.
//
// The other half of StripFiling, which throws this away: "7 - The Polish
// Jew (2017)" is book 7, and the number is the library's own filing rather
// than a guess. Empty when the name carries no position.
//
// Returned VERBATIM, because work_series.position is text on purpose — "1-2"
// and "0.3; 3.4; 3.5" are real values in libraries and a reader expects to
// see them rendered back rather than flattened to a number.
func FiledPosition(s string) string {
	s = strings.TrimSpace(filedYear.ReplaceAllString(strings.TrimSpace(s), ""))
	m := filedPosition.FindString(s)
	if m == "" {
		return ""
	}
	// Drop the separator the regex includes: "7 - " -> "7".
	return strings.TrimSpace(strings.TrimRight(strings.TrimSpace(m), "-–—"))
}

// A position's leading number, for ordering.
var leadingNumber = regexp.MustCompile(`^\d+(\.\d+)?`)

// PositionSort projects a position onto something sortable, or reports that it
// has none.
//
// "3" -> 3, "1, part 2" -> 1, "1-2" -> 1, "下" -> no value. The first number
// is the right answer for a range or a list: a collection filling slots 3.4
// through 3.8 belongs where 3.4 belongs, among the ordinary books rather than
// clumped at the end.
func PositionSort(position string) (float64, bool) {
	m := leadingNumber.FindString(strings.TrimSpace(position))
	if m == "" {
		return 0, false
	}
	f, err := strconv.ParseFloat(m, 64)
	if err != nil {
		return 0, false
	}
	return f, true
}

// SamePerson asks whether two written names denote one person.
//
// Three tests, weakest last, because the cheap ones settle nearly every real
// case: the normalised forms are equal, one contains the other, or one name is
// the other plus extra words in any order.
//
// THE WORD-SUBSET TEST IS LOAD-BEARING, not a nicety. NormalizePerson strips
// everything but letters and digits, so a dropped middle name breaks both
// equality and containment — "johnestencooke" does not contain
// "johncooke". An audiobook tree and an ebook tree often
// disagree about exactly that: `John Cooke` vs
// `John Esten Cooke`, and `Harriet Stowe` vs `Harriet E. Beecher Stowe`. Most
// cross-format author disagreements are this and nothing else.
//
// AND IT MUST NOT WIDEN FURTHER. The third disagreement is `Edgar Rice Burroughs`
// against `L. M. Montgomery` over a book titled The Monster Men, and that one is a real
// difference a person should rule on. A rule loose enough to admit it would be
// worse than no rule.
//
// Both names need two words for the subset test. One word carries no evidence
// containment has not already tried, and "Twain" alone must not be allowed to
// claim every Twain on the shelf.
func SamePerson(a, b string) bool {
	na, nb := NormalizePerson(a), NormalizePerson(b)
	if na == "" || nb == "" {
		return false
	}
	if na == nb {
		return true
	}
	// BOTH loose tests carry the same two-word floor, and containment needs it
	// just as much as the subset test does — which is the hole a falsifier
	// found here: `NormalizePerson` strips to bare alphanumerics, so
	// "kathryntwain" CONTAINS "twain" and a folder named `Twain` would
	// have claimed every Twain on the shelf. A surname on its own is not a
	// person.
	//
	// Containment is kept for the case it was for: one name written with
	// something extra welded on that normalisation does not strip, where both
	// sides still name a whole person.
	wa, wb := NameWords(a), NameWords(b)
	if len(wa) < 2 || len(wb) < 2 {
		return false
	}
	if strings.Contains(na, nb) || strings.Contains(nb, na) {
		return true
	}
	return oneNameHoldsTheOther(wa, wb)
}

// oneNameHoldsTheOther asks whether one name is the other plus extra words, in
// any order — so "Stoker, Bram" and "Bram Stoker" match, and so do "Walter
// Williams" and "John Esten Cooke".
func oneNameHoldsTheOther(a, b []string) bool {
	if len(a) < 2 || len(b) < 2 {
		return false
	}
	if len(a) > len(b) {
		a, b = b, a
	}
	for _, w := range a {
		if !slices.Contains(b, w) {
			return false
		}
	}
	return true
}

// NameWords is a name as its lowercase alphanumeric words.
func NameWords(name string) []string {
	var out []string
	for _, w := range strings.FieldsFunc(name, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		out = append(out, strings.ToLower(w))
	}
	return out
}
