package grouping

import (
	"strings"
	"testing"
)

// --- DetectLanguage ---------------------------------------------------------
//
// One passage, written once and translated, so every case below differs ONLY in
// its language. Sharing a passage is what makes the comparisons mean something:
// a detector that scored English highest because the English sample happened to
// be longer would pass a suite of unrelated paragraphs.
//
// These pin the SHAPE of the answer — that prose in a language is read as that
// language, and that a sample too thin to support a verdict produces none. The
// THRESHOLDS are not pinned here on purpose: tuning them would otherwise be a
// test edit.
const (
	proseEN = "The house at the end of the road was empty for many years, and the " +
		"children who lived in the village would not go near it. There was a story " +
		"that the man who had built it never left, and that he waited in the dark " +
		"for someone to open the door. It was not a story anyone believed, but on " +
		"winter evenings with the wind in the trees they told it again."
	proseES = "La casa que estaba al final del camino se quedó vacía durante muchos " +
		"años, y los niños que vivían en el pueblo no se acercaban a ella. Se contaba " +
		"que el hombre que la había construido nunca se fue, y que esperaba en la " +
		"oscuridad a que alguien abriera la puerta. No era una historia que la gente " +
		"creyera, pero en las tardes de invierno con el viento entre los árboles la " +
		"contaban otra vez."
	prosePT = "A casa no fim da estrada estava vazia havia muitos anos, e as crianças " +
		"que moravam na aldeia não se aproximavam dela. Contava-se que o homem que a " +
		"construiu nunca foi embora, e que esperava no escuro para que alguém abrisse " +
		"a porta. Não era uma história em que as pessoas acreditassem, mas nas tardes " +
		"de inverno com o vento entre as árvores contavam-na outra vez."
	proseFR = "La maison au bout de la route est restée vide pendant de nombreuses " +
		"années, et les enfants qui vivaient dans le village ne voulaient pas s'en " +
		"approcher. On racontait que l'homme qui l'avait construite n'était jamais " +
		"parti, et qu'il attendait dans le noir que quelqu'un ouvre la porte. Ce " +
		"n'était pas une histoire que les gens croyaient, mais par les soirs d'hiver " +
		"avec le vent dans les arbres, on la racontait encore."
	prosePL = "Dom na końcu drogi stał pusty przez wiele lat i dzieci, które mieszkały " +
		"we wsi, nie chciały się do niego zbliżać. Mówiono, że człowiek, który go " +
		"zbudował, nigdy nie odszedł, i że czeka w ciemności, aż ktoś otworzy drzwi. " +
		"Nie była to historia, w którą ktokolwiek wierzył, ale w zimowe wieczory, gdy " +
		"wiatr szumiał w drzewach, opowiadano ją znowu."
	proseRU = "Дом в конце дороги много лет стоял пустым, и дети из деревни не " +
		"подходили к нему близко. Говорили, что человек, который его построил, так и " +
		"не ушёл, и что он ждёт в темноте, пока кто-нибудь не откроет дверь."
)

// FIVE LANGUAGES A MOSTLY-ENGLISH SHELF COMMONLY HOLDS, plus English: the ones
// the detector has word lists for. Each prose must come back as its own code,
// which also pins the pairs that are easy to confuse: Spanish and Portuguese
// share "que", "de", "para" and much grammar, and English must not be the
// answer for anything but English.
func TestDetectLanguageReadsTheProse(t *testing.T) {
	for _, tc := range []struct{ want, prose string }{
		{"en", proseEN},
		{"es", proseES},
		{"pt", prosePT},
		{"fr", proseFR},
		{"pl", prosePL},
		{"ru", proseRU},
	} {
		if got := DetectLanguage(tc.prose); got != tc.want {
			t.Errorf("DetectLanguage(%s prose) = %q, want %q", tc.want, got, tc.want)
		}
	}
}

// A SAMPLE TOO THIN TO MEAN ANYTHING PRODUCES NO ANSWER: silence, which every
// caller reads as no claim. A book whose front matter is all that could be
// reached is not called foreign on the strength of a copyright line.
func TestDetectLanguageIsSilentOnAThinSample(t *testing.T) {
	for _, thin := range []string{"", "   ", "The end.", "Chapter One", "Дом"} {
		if got := DetectLanguage(thin); got != "" {
			t.Errorf("DetectLanguage(%q) = %q, want no verdict", thin, got)
		}
	}
}

// Words that belong to no list produce no answer rather than the least-bad one.
// The sample is long enough to pass the token floor, so this pins the refusal
// and not the length — a detector that always named its highest scorer would
// answer here, and every name below is an author's name, not prose.
func TestDetectLanguageRefusesWhenNothingMatches(t *testing.T) {
	names := strings.Repeat("Burroughs Scott Wells London Montgomery Nesbit Weyman "+
		"Leblanc Gaskell Merritt Carroll Middleton ", 6)
	if got := DetectLanguage(names); got != "" {
		t.Errorf("DetectLanguage(proper nouns only) = %q, want no verdict", got)
	}
}

// Script decides where script decides, and KANA BEFORE HAN is the ordering that
// matters: Japanese prose is mostly Han by volume, so testing Han first files
// every Japanese book as Chinese.
func TestJapaneseIsNotReadAsChinese(t *testing.T) {
	const jp = "その家は道の終わりにあり、何年も空き家のままだった。村に住む子供たちは" +
		"近づこうとしなかった。建てた男は決して去らなかったという話があった。"
	if got := DetectLanguage(jp); got != "ja" {
		t.Errorf("DetectLanguage(Japanese prose) = %q, want \"ja\" — kana must be read before Han", got)
	}
}

// A DETECTED CODE HAS TO COMPARE AGAINST A STATED ONE, or the detector answers
// in a vocabulary nothing else here speaks. DetectLanguage returning "eng" or
// "Spanish" would fail here.
func TestADetectedCodeFoldsThroughTheSameNormaliser(t *testing.T) {
	for _, prose := range []string{proseEN, proseES, prosePT, proseFR, prosePL, proseRU} {
		got := DetectLanguage(prose)
		if got == "" {
			t.Fatalf("no verdict for %.30s… — the table above should have caught this", prose)
		}
		if NormalizeLanguage(got) != got {
			t.Errorf("DetectLanguage returned %q, which NormalizeLanguage folds to %q; "+
				"the detector must speak the same codes as the rest of this package",
				got, NormalizeLanguage(got))
		}
	}
}
