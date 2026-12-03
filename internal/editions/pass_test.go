package editions

import (
	"testing"
	"time"

	"github.com/Fabled-Sword/librarian/internal/dupes"
)

// Pairs offers every two copies of one book in one format, earlier first, and
// never a pair across formats.
func TestPairsAreOneBookInOneFormatEarlierFirst(t *testing.T) {
	now := time.Date(2026, 9, 28, 0, 0, 0, 0, time.UTC)
	copies := []dupes.Copy{
		{EditionID: "late", Format: "ebook", Title: "The Warlord of Mars", Catalogued: now},
		{EditionID: "audio", Format: "audiobook", Title: "The Warlord of Mars", Catalogued: now.Add(-48 * time.Hour)},
		{EditionID: "early", Format: "ebook", Title: "The Warlord of Mars", Catalogued: now.Add(-24 * time.Hour)},
		{EditionID: "other", Format: "ebook", Title: "The Gods of Mars", Catalogued: now},
	}
	got := Pairs(copies)
	if len(got) != 1 {
		t.Fatalf("pairs = %v, want exactly the two ebooks of one title", got)
	}
	if copies[got[0][0]].EditionID != "early" || copies[got[0][1]].EditionID != "late" {
		t.Errorf("pair = %s, %s; want the earlier copy first",
			copies[got[0][0]].EditionID, copies[got[0][1]].EditionID)
	}
}
