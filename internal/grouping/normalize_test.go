package grouping

import "testing"

// SamePerson decides two things that matter: whether a folder's author agrees
// with a sidecar's credits, and whether two formats of one title are
// automatically one work. It is shared between this package and ingest
// for that reason, so its edges are pinned here rather than at either caller.
func TestSamePerson(t *testing.T) {
	for _, tc := range []struct {
		name string
		a, b string
		want bool
		why  string
	}{
		{"identical", "Edgar Rice Burroughs", "Edgar Rice Burroughs", true,
			"the ordinary case"},
		{"inverted", "Burroughs, Edgar Rice", "Edgar Rice Burroughs", true,
			"ebook sidecars often write the author surname-first"},
		{"punctuation and case", "harriet e. beecher  stowe", "Harriet E. Beecher Stowe", true,
			"normalisation strips both"},
		{"dropped middle name", "John Cooke", "John Esten Cooke", true,
			"an audiobook tree and an ebook tree disagree about exactly this"},
		{"dropped middle names", "Harriet Stowe", "Harriet E. Beecher Stowe", true,
			"and about this"},
		{"role welded on", "Maurice Leblanc", "Maurice Leblanc - translator", true,
			"a directory name carrying a role still names the person"},

		// The floor, which is the subtle half. A surname alone is not a person.
		{"surname only", "Twain", "Kathryn Twain", false,
			"a bare surname must not claim every Twain on the shelf"},
		{"given name only", "Edgar", "Edgar Rice Burroughs", false,
			"nor a bare given name"},
		{"one word each", "Burroughs", "Burroughs", true,
			"but two identical single words are still equal"},

		// Absence, and genuine difference.
		{"both empty", "", "", false, "unknown is not an agreement"},
		{"one empty", "H. G. Wells", "", false, "nor is half-unknown"},
		{"different people", "Edgar Rice Burroughs", "L. M. Montgomery", false,
			"a cross-format card that should be raised"},
		{"same surname", "Edgar Rice Burroughs", "Dan Burroughs", false,
			"a shared surname is a family, not a person"},
		{"reversed halves", "Bram Stoker", "Stoker Bram", true,
			"word order carries no information once the words agree"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := SamePerson(tc.a, tc.b); got != tc.want {
				t.Errorf("SamePerson(%q, %q) = %v, want %v — %s", tc.a, tc.b, got, tc.want, tc.why)
			}
			// Symmetry is not decoration: the two callers pass their arguments
			// in opposite orders, so an asymmetric answer would make the folder
			// author agree with a credit while the credit disagreed with the
			// folder.
			if got := SamePerson(tc.b, tc.a); got != tc.want {
				t.Errorf("SamePerson(%q, %q) = %v, want %v — not symmetric", tc.b, tc.a, got, tc.want)
			}
		})
	}
}
