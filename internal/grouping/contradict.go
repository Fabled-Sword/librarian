package grouping

import (
	"strings"
	"unicode"
)

// TitlesContradict reports whether two titles cannot be the same book: the
// shorter one's words do not all appear in the longer.
//
// FOR A DETECTOR, NOT A MATCHER. providers.TitleAgreement decides whether a
// record may be ADOPTED, so it is strict, and any doubt reads as "differs" —
// the right way round when a wrong yes glues two books together. Asked the
// opposite question, "is this record describing some other book?", that
// strictness is noise: run that way it carded dozens of books, and nearly all
// of them were a file dressing its title up —
//
//	Jungle Tales: From the Tarzan   vs  Jungle Tales
//	01 The Land That Time Forgot                                vs  The Land That Time Forgot
//	The Son of Tarzan (9780000000323)             vs  The Son of Tarzan
//	Pirate Tales-Treasure Island vs Treasure Island
//	Twenty Years After: … Book 7            vs  Twenty Years After
//
// So this contradicts only when nothing is contained: numbers, articles and
// punctuation are ignored, and the shorter title must lose a word to be
// another book. The Lost Princess against The Oakdale Affair, or The Lad and
// the Lion against The Moon Maid, still contradict. A title with no words
// left says nothing, and contradicts nothing.
func TitlesContradict(a, b string) bool {
	x, y := titleWords(a), titleWords(b)
	if len(x) == 0 || len(y) == 0 {
		return false
	}
	if len(x) > len(y) {
		x, y = y, x
	}
	for w, compound := range x {
		if !holdsWord(y, w, compound) {
			return true
		}
	}
	return false
}

// ignoredWords carry no identity: articles, and numbers spelled out, which a
// file writes where a record writes the digit ("Volume Two", "Volume 2").
var ignoredWords = map[string]bool{
	"the": true, "a": true, "an": true, "and": true,
	"one": true, "two": true, "three": true, "four": true, "five": true,
	"six": true, "seven": true, "eight": true, "nine": true, "ten": true,
}

// titleWords is a title's words, each mapped to the compound it is half of:
// "" for none, and joinedOnly for a compound's joined form, which is never
// required itself ("Man-Eaters" against "Man Eaters" is the same two words).
//
// Accents are folded — "My Ántonia" is "My Antonia" — and a
// hyphenated compound counts both ways: "Man-Eaters" is "man" and "eaters", and
// is "maneaters" too, so it meets "Maneaters" (The Man-Eaters of
// Tsavo). A half is then excused wherever its compound is found whole.
func titleWords(s string) map[string]string {
	// Apostrophes join rather than split, straight or curly: "Anne's" and
	// "Anne’s" are one word.
	s = strings.NewReplacer("'", "", "’", "").Replace(strings.ToLower(FoldAccents(s)))
	out := map[string]string{}
	keep := func(w string) bool {
		return !ignoredWords[w] && strings.IndexFunc(w, func(r rune) bool { return !unicode.IsDigit(r) }) >= 0
	}
	notWord := func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' }
	for _, chunk := range strings.FieldsFunc(s, notWord) {
		parts := strings.FieldsFunc(chunk, func(r rune) bool { return r == '-' })
		joined := ""
		if len(parts) > 1 {
			joined = strings.Join(parts, "")
			if _, seen := out[joined]; !seen {
				out[joined] = joinedOnly
			}
		}
		for _, w := range parts {
			if keep(w) {
				if prev, seen := out[w]; !seen || prev == joinedOnly || joined == "" {
					out[w] = joined
				}
			}
		}
	}
	return out
}

// joinedOnly marks a hyphenated compound's joined form in titleWords.
const joinedOnly = "\x00"

// holdsWord says a title holds a word, or the compound the word is half of.
// A compound's joined form is only ever an excuse for its halves.
func holdsWord(words map[string]string, w, compound string) bool {
	if compound == joinedOnly {
		return true
	}
	_, ok := words[w]
	if !ok && compound != "" {
		_, ok = words[compound]
	}
	return ok
}

// TitleWitnessed reports whether a file's own title vouches for every word of
// a title — the stricter question a folder-derived title must answer before
// it is written back out as a folder name.
//
// EVERY WORD, not "does not contradict": `下 - The Time Machine` against a
// file saying `The Time Machine` does not contradict, but nothing vouches
// for the `下`, and filing by it would carve the folder's guess into the tree
// all the same. The file may say more — `South Sea Tales #8: The Sound of
// Rebellion` witnesses `South Sea Tales #8` — because a subtitle the folder
// left off is not a claim the folder made.
func TitleWitnessed(title, fileTitle string) bool {
	want, have := titleWords(title), titleWords(fileTitle)
	if len(want) == 0 || len(have) == 0 {
		return false
	}
	for w, compound := range want {
		if !holdsWord(have, w, compound) {
			return false
		}
	}
	return true
}

// FoldAccents takes the accents off the letters a name or title is most often
// written with, so "Ántonia" and "Antonia", "José" and "Jose" compare equal.
func FoldAccents(s string) string { return accentFold.Replace(s) }

var accentFold = strings.NewReplacer(
	"á", "a", "à", "a", "â", "a", "ä", "a", "ã", "a", "å", "a",
	"é", "e", "è", "e", "ê", "e", "ë", "e",
	"í", "i", "ì", "i", "î", "i", "ï", "i",
	"ó", "o", "ò", "o", "ô", "o", "ö", "o", "õ", "o", "ø", "o",
	"ú", "u", "ù", "u", "û", "u", "ü", "u",
	"ç", "c", "ñ", "n", "ý", "y",
	"Á", "A", "É", "E", "Í", "I", "Ó", "O", "Ú", "U", "Ç", "C", "Ñ", "N",
)
