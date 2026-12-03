package grouping

import (
	"strings"
	"unicode"
)

// --- What language is a book actually WRITTEN in? ---------------------------
//
// A book's metadata CLAIMS a language; DetectLanguage reads it off the prose
// instead. An EPUB carries the book's text, so two cases that metadata alone
// cannot separate are separable without asking anybody:
//
//   - A tagging tool matched an English book to a foreign edition and wrote that
//     edition's metadata and cover over it. The prose is English, the claim is
//     not, and the CLAIM is what is wrong.
//   - The book really is in another language.
//
// Nothing external is needed: the answer is inside the file.

// languageMarkers are high-frequency function words, per language.
//
// CHOSEN FOR DISCRIMINATION: these are the words whose presence identifies a
// language, not the words a comparison could safely ignore.
//
// Words shared across neighbours — "de" in Spanish, French, Portuguese, Dutch
// and Swedish; "que" in Spanish, French, Portuguese and Italian — are kept in
// every language that uses them rather than assigned to one. A shared word
// raises both scores equally and so decides nothing; removing it from one side
// would bias that pair instead of separating it, which is worse. The
// distinctive words are what break the tie.
//
// Only the twelve languages NormalizeLanguage already folds are here, so a
// detected code compares against a stated one without a second vocabulary.
// Russian, Japanese and Chinese are decided by script below and
// need no list.
var languageMarkers = map[string][]string{
	"en": {"the", "and", "of", "to", "in", "is", "that", "it", "was", "for",
		"with", "as", "his", "he", "on", "but", "at", "not", "this", "have"},
	"es": {"que", "de", "la", "el", "en", "y", "los", "se", "del", "las",
		"por", "con", "para", "una", "su", "al", "lo", "como", "más", "pero"},
	"fr": {"le", "la", "les", "de", "des", "et", "est", "un", "une", "dans",
		"que", "pour", "qui", "pas", "sur", "ce", "il", "en", "au", "plus"},
	"de": {"der", "die", "das", "und", "ist", "nicht", "den", "ein", "zu", "mit",
		"sich", "auf", "für", "dem", "war", "eine", "als", "auch", "es", "an"},
	"it": {"che", "di", "la", "il", "non", "per", "una", "con", "sono", "del",
		"come", "alla", "nel", "gli", "sua", "ma", "si", "da", "in", "le"},
	"pt": {"que", "de", "não", "uma", "para", "com", "por", "os", "as", "do",
		"da", "em", "ele", "mais", "foi", "ao", "mas", "se", "um", "seu"},
	"nl": {"de", "het", "een", "en", "van", "is", "dat", "niet", "te", "ik",
		"op", "met", "voor", "zijn", "was", "hij", "aan", "er", "maar", "ook"},
	"sv": {"och", "att", "det", "som", "en", "på", "är", "av", "för", "med",
		"den", "till", "inte", "har", "om", "jag", "han", "de", "ett", "var"},
	"pl": {"nie", "się", "jest", "że", "do", "na", "to", "tak", "ale", "jak",
		"za", "tym", "czy", "być", "przez", "jego", "tylko", "już", "co", "po"},
}

// markerSets is languageMarkers as lookups, built once.
var markerSets = func() map[string]map[string]bool {
	out := make(map[string]map[string]bool, len(languageMarkers))
	for lang, words := range languageMarkers {
		set := make(map[string]bool, len(words))
		for _, w := range words {
			set[w] = true
		}
		out[lang] = set
	}
	return out
}()

// The bar a verdict has to clear. PROVISIONAL: these are starting values chosen
// to be conservative, not measured ones. They are set properly in the commit
// that gives them an outcome, against a whole shelf of EPUBs — deliberately after this
// detector exists and while it still changes nothing, because a threshold tuned
// at the same time as the behaviour it drives invites reading the outcome as
// confirmation.
const (
	// minTokens is the sample below which nothing is claimed. A page of front
	// matter is not evidence about a novel.
	minTokens = 40
	// minMarkerRate is the share of tokens that must be the winner's markers.
	// Running prose in a language whose list is present sits far above this;
	// the floor exists to reject a sample that is mostly proper nouns, markup
	// leftovers or a language with no list here at all.
	minMarkerRate = 0.04
	// minMargin is how far the winner must beat the runner-up. Spanish and
	// Portuguese share a great deal, and a near-tie between them is exactly the
	// case where the honest answer is no answer rather than a coin flip.
	minMargin = 1.25
)

// DetectLanguage reads the language off a sample of a book's own prose.
//
// Returns a two-letter code that folds through NormalizeLanguage, or "" when the
// sample does not support a verdict. "" IS A REAL ANSWER and the common safe
// one: absence is not disagreement everywhere else in this package, and a
// detector that guesses under pressure would be worse than the claim it is
// meant to check.
func DetectLanguage(text string) string {
	if lang := byScript(text); lang != "" {
		return lang
	}
	tokens := tokenize(text)
	if len(tokens) < minTokens {
		return ""
	}
	best, runnerUp, bestLang := 0, 0, ""
	for lang, set := range markerSets {
		hits := 0
		for _, t := range tokens {
			if set[t] {
				hits++
			}
		}
		if hits > best {
			best, runnerUp, bestLang = hits, best, lang
		} else if hits > runnerUp {
			runnerUp = hits
		}
	}
	if bestLang == "" || float64(best)/float64(len(tokens)) < minMarkerRate {
		return ""
	}
	if runnerUp > 0 && float64(best) < float64(runnerUp)*minMargin {
		return ""
	}
	return bestLang
}

// tokenize splits prose into lowercase words.
//
// Diacritics are KEPT. "não", "más", "är" and "się" are among the most
// discriminating tokens available, and folding them away would throw out the
// signal to tidy the input.
func tokenize(text string) []string {
	return strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r)
	})
}

// byScript answers from the writing system, where the writing system answers.
//
// Far stronger than word frequency when it applies: a Cyrillic or Japanese book
// is not a close call, and no stop list is needed to see it. Only counted over
// LETTERS, so punctuation and digits — which look the same in every script —
// cannot dilute the share.
//
// A KNOWN AND DELIBERATE LIMIT: Cyrillic is read as Russian. Ukrainian,
// Bulgarian and Serbian are also Cyrillic, and telling them apart needs the kind
// of word list the languages above have. Russian is by far the most
// common Cyrillic language in a book library; when that stops being enough this is where the
// lists go, and the symptom will be a Ukrainian book reported as Russian rather
// than anything silently wrong.
func byScript(text string) string {
	var cyrillic, kana, han, hangul, letters int
	for _, r := range text {
		if !unicode.IsLetter(r) {
			continue
		}
		letters++
		switch {
		case unicode.Is(unicode.Cyrillic, r):
			cyrillic++
		case unicode.Is(unicode.Hiragana, r), unicode.Is(unicode.Katakana, r):
			kana++
		case unicode.Is(unicode.Han, r):
			han++
		case unicode.Is(unicode.Hangul, r):
			hangul++
		}
	}
	if letters < minTokens {
		return ""
	}
	// A third of the letters is a low bar on purpose. A translated novel carries
	// English proper nouns, a publisher's imprint and often an untranslated
	// copyright page, so a genuinely Russian book does not come close to 100%.
	const dominant = 0.33
	share := func(n int) bool { return float64(n)/float64(letters) >= dominant }
	switch {
	// Kana FIRST, and the order is the point: Japanese prose is mostly Han by
	// volume, so testing Han first would file every Japanese book as Chinese.
	// Any appreciable kana means Japanese.
	case float64(kana)/float64(letters) >= 0.05:
		return "ja"
	case share(cyrillic):
		return "ru"
	case share(hangul):
		return "ko"
	case share(han):
		return "zh"
	}
	return ""
}
