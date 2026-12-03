package providers

import (
	"regexp"
	"strings"
)

// STRAY RECORDS. Hardcover holds records that copy a real book and
// carry nothing else: no readers, no ratings, no date, no series, and an
// edition with no ISBN or ASIN. A fair share of the books on Arthur Conan
// Doyle's author page were these — "Book 01.0 - A Study in Scarlet",
// "16.0 His Last Bow" — each beside the real record of the same book, and a
// search for "The Maracot Deep" returned one real record and eleven
// copies with no author at all. Somebody's import on Hardcover's side made
// them; Librarian writes no books there.
//
// Hardcover marks a duplicate it knows about with canonical_id, and those
// were already folded into their book. These have none, so each became a book
// of its own in the catalogue, and the title rules cannot see the copy
// either: TitleAgreement refuses "Book 01.0 - A Study in Scarlet" against "A
// Study in Scarlet" because their numbers differ, which is right for "Book 2"
// against "Book 3" and wrong here.

// strayPosition is the reading position a stray record wears in front of its
// title: "Book 00.1 - ", "16.0 ", "#3: ". Only read on a record already known
// to carry nothing, so "1601: Conversation as It Was" losing its number can at worst
// fold a hollow copy into a real book of the same name by the same author.
var strayPosition = regexp.MustCompile(`(?i)^(?:(?:book|vol(?:ume)?|part)\s*)?#?\d+(?:\.\d+)?(?:\s*[-–—:]\s*|\s+)`)

// Hollow says a record carries nothing but a title and its credits: no
// readers, no ratings, no date, no series and no identifier. Not a judgment
// that it is wrong — a real book nobody has shelved yet can look like this —
// only that it cannot be told apart from its namesake by anything but its id.
func (b CatalogueBook) Hollow() bool {
	return b.CanonicalID == "" && b.Readers == 0 && b.RatingsCount == 0 && b.Released.IsZero() &&
		len(b.Series) == 0 && len(b.Identifiers) == 0
}

// FoldStrays marks each hollow record in one author's bibliography that copies
// a real book of theirs as a duplicate of it, the way Hardcover's own
// canonical_id would have, and says how many it marked. The bibliography pass
// then treats it as it treats every duplicate: no book of its own, and a
// book already made from it folded into the real one.
//
// The real book is the most-read record whose title agrees with the stray's,
// taken as it stands or with its reading position off. A hollow record with
// no namesake is left alone: it may be a real book nobody has shelved yet,
// and there is nothing to fold it into.
func FoldStrays(books []CatalogueBook) int {
	n := 0
	for i := range books {
		b := &books[i]
		if !b.Hollow() {
			continue
		}
		bare := strings.TrimSpace(strayPosition.ReplaceAllString(b.Title, ""))
		var best *CatalogueBook
		for j := range books {
			c := &books[j]
			if i == j || c.CanonicalID != "" || c.Readers == 0 {
				continue
			}
			if TitleAgreement(bare, c.Title) == TitleDiffers && TitleAgreement(b.Title, c.Title) == TitleDiffers {
				continue
			}
			if best == nil || c.Readers > best.Readers || (c.Readers == best.Readers && c.ID < best.ID) {
				best = c
			}
		}
		if best != nil {
			b.CanonicalID, b.Stray = best.ID, true
			n++
		}
	}
	return n
}

// HollowHit says a search hit is a record with nothing to go on: no author
// and nobody reading it. Most of the hits for a title
// can be these. Offered, one is a book with no author to find it by
// and no way to tell it from the real one — so the search does not offer it.
func (h BookHit) HollowHit() bool {
	return len(h.Authors) == 0 && h.Readers == 0
}

// DropStrayHits removes from one page of search hits every hollow hit, and
// every hit that is a stray copy of another hit on the page: nobody reading
// it, no year and no series, by the same first author as a hit with readers
// whose title agrees with it. The real book stays, in its place.
func DropStrayHits(hits []BookHit) []BookHit {
	out := hits[:0:0]
	for i, h := range hits {
		if h.HollowHit() || strayHit(h, hits, i) {
			continue
		}
		out = append(out, h)
	}
	return out
}

func strayHit(h BookHit, hits []BookHit, at int) bool {
	if h.Readers > 0 || h.Year > 0 || h.Series != "" || len(h.Authors) == 0 {
		return false
	}
	bare := strings.TrimSpace(strayPosition.ReplaceAllString(h.Title, ""))
	for j, c := range hits {
		if j == at || c.Readers == 0 || len(c.Authors) == 0 || !strings.EqualFold(c.Authors[0], h.Authors[0]) {
			continue
		}
		if TitleAgreement(bare, c.Title) != TitleDiffers || TitleAgreement(h.Title, c.Title) != TitleDiffers {
			return true
		}
	}
	return false
}
