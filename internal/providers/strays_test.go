package providers

import (
	"slices"
	"testing"
	"time"
)

// Stray records, in the shapes found on a real catalogue: Arthur Conan Doyle's
// author page carried "Book 01.0 - A Study in Scarlet" and
// "16.0 His Last Bow" beside the real records, and Lewis Carroll's carried
// "Chat.on.MSNetwork", a copy of nothing.

func TestAStrayCopyIsFoldedIntoTheBookItCopies(t *testing.T) {
	holmes := []Series{{Name: "Sherlock Holmes", Position: "1", Provider: "hardcover"}}
	isbn := []Identifier{{Scheme: "isbn13", Value: "9780000000118"}}
	books := []CatalogueBook{
		{ID: "1", Title: "A Study in Scarlet", Readers: 5200, Series: holmes, Identifiers: isbn},
		{ID: "2", Title: "His Last Bow", Readers: 3100, Released: time.Date(2020, 7, 14, 0, 0, 0, 0, time.UTC)},
		{ID: "10", Title: "Book 01.0 - A Study in Scarlet"},
		{ID: "11", Title: "16.0 His Last Bow"},
		// A copy that kept the title as it is.
		{ID: "12", Title: "A Study in Scarlet"},
		// A copy of nothing: left for the pass to set aside, not folded.
		{ID: "13", Title: "Chat.on.MSNetwork"},
		// Nobody reads it, but it has a date: a real book, not a copy.
		{ID: "14", Title: "A Study in Scarlet", Released: time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)},
		// Hardcover's own duplicate mark is left as Hardcover set it.
		{ID: "15", CanonicalID: "2", Title: "His Last Bow"},
	}
	if n := FoldStrays(books); n != 3 {
		t.Errorf("folded %d, want 3", n)
	}
	want := map[string]string{"1": "", "2": "", "10": "1", "11": "2", "12": "1", "13": "", "14": "", "15": "2"}
	for _, b := range books {
		if b.CanonicalID != want[b.ID] {
			t.Errorf("%s %q: canonical %q, want %q", b.ID, b.Title, b.CanonicalID, want[b.ID])
		}
	}
	if !books[5].Hollow() || books[6].Hollow() || books[2].Hollow() {
		t.Error("hollow: a copy of nothing is hollow; a dated record and a folded copy are not")
	}
}

func TestAStrayIsFoldedIntoTheMostReadNamesake(t *testing.T) {
	books := []CatalogueBook{
		{ID: "1", Title: "Changes", Readers: 40},
		{ID: "2", Title: "Changes", Readers: 9000},
		{ID: "3", Title: "Book 12.0 - Changes"},
	}
	FoldStrays(books)
	if books[2].CanonicalID != "2" {
		t.Errorf("folded into %q, want the most-read record 2", books[2].CanonicalID)
	}
}

func TestTheSearchOffersTheRealBookNotItsCopies(t *testing.T) {
	doyle := []string{"Arthur Conan Doyle"}
	hits := []BookHit{
		{ID: "2308927", Title: "The Maracot Deep"},
		{ID: "468898", Title: "The Maracot Deep", Authors: doyle, Readers: 72, Series: "Sherlock Holmes"},
		{ID: "2305959", Title: "The Maracot Deep"},
		{ID: "2734674", Title: "Book 00.1 - The Maracot Deep", Authors: doyle},
		// A book nobody has shelved yet, with no namesake here: offered.
		{ID: "9", Title: "The Lost World", Authors: doyle},
		// Somebody else's book of the same name is not a copy of Doyle's.
		{ID: "8", Title: "The Maracot Deep", Authors: []string{"Somebody Else"}},
	}
	var ids []string
	for _, h := range DropStrayHits(hits) {
		ids = append(ids, h.ID)
	}
	if want := []string{"468898", "9", "8"}; !slices.Equal(ids, want) {
		t.Errorf("offered %v, want %v", ids, want)
	}
}
