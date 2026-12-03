package enrich

import (
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
)

func part(lib byte, author, title string, index, count int32, marker string) dbq.ListShelfPartsRow {
	r := dbq.ListShelfPartsRow{
		LibraryID: pgtype.UUID{Bytes: [16]byte{lib}, Valid: true}, Format: "audiobook", AuthorID: author,
		Title: title, PartIndex: index, PartCount: count, Marker: marker, RuntimeSeconds: 100,
	}
	r.EditionID = pgtype.UUID{Bytes: [16]byte{lib, byte(index), byte(len(title))}, Valid: true}
	return r
}

// A set is the same book's parts: one library, one author, one marker, one
// count, one title once the part is taken out — and every part once.
func TestOnlyAWholeSetOfOneBooksPartsIsASet(t *testing.T) {
	ga := "GraphicAudio"
	whole := []dbq.ListShelfPartsRow{
		part(1, "a", "1, part 2 - A Princess of Mars", 2, 3, ga),
		part(1, "a", "1, part 1 - A Princess of Mars", 1, 3, ga),
		part(1, "a", "1, part 3 - A Princess of Mars", 3, 3, ga),
	}
	sets := partSets(whole)
	if len(sets) != 1 || len(sets[0]) != 3 || sets[0][0].PartIndex != 1 || sets[0][2].PartIndex != 3 {
		t.Fatalf("sets = %+v, want the three parts in order", sets)
	}
	if got := partSets([]dbq.ListShelfPartsRow{
		part(1, "a", "The Monster Men (1 of 2)", 1, 2, ""), part(1, "a", "The Monster Men (2 of 2)", 2, 2, ""),
	}); len(got) != 1 {
		t.Errorf("The Monster Men (1 of 2) and (2 of 2) are not one set: %+v", got)
	}

	// Falsifiers: each changes one thing about a whole set.
	for name, rows := range map[string][]dbq.ListShelfPartsRow{
		"a part missing":  {whole[0], whole[1]},
		"a part twice":    {whole[0], whole[1], whole[2], part(1, "a", "1, part 2 - A Princess of Mars", 2, 3, ga)},
		"another author":  {whole[0], whole[1], part(1, "b", "1, part 3 - A Princess of Mars", 3, 3, ga)},
		"another library": {whole[0], whole[1], part(2, "a", "1, part 3 - A Princess of Mars", 3, 3, ga)},
		"another marker":  {whole[0], whole[1], part(1, "a", "1, part 3 - A Princess of Mars", 3, 3, "")},
		"another book":    {whole[0], whole[1], part(1, "a", "2, part 3 - The Gods of Mars", 3, 3, ga)},
		"another count":   {whole[0], whole[1], part(1, "a", "1, part 3 - A Princess of Mars", 3, 4, ga)},
		"no author":       {part(1, "", "X (1 of 2)", 1, 2, ""), part(1, "", "X (2 of 2)", 2, 2, "")},
	} {
		if got := partSets(rows); len(got) != 0 {
			t.Errorf("%s: joined %+v", name, got)
		}
	}
}

// Parts named two ways are one set when they share a place in a series, and
// a shared place does not join two books at different places.
func TestPartsSharingASeriesPlaceAreOneSet(t *testing.T) {
	ga := "GraphicAudio"
	placed := func(r dbq.ListShelfPartsRow, places ...string) dbq.ListShelfPartsRow {
		r.SeriesPlaces = places
		return r
	}
	whole := []dbq.ListShelfPartsRow{
		placed(part(1, "a", "1, part 1 - A Princess of Mars", 1, 3, ga), "barsoom#1"),
		placed(part(1, "a", "Barsoom: A Princess of Mars", 2, 3, ga), "barsoom#1", "omnibus#4"),
		placed(part(1, "a", "A Princess of Mars", 3, 3, ga), "barsoom#1"),
	}
	if sets := partSets(whole); len(sets) != 1 || len(sets[0]) != 3 {
		t.Fatalf("sets = %+v, want the three parts as one set", sets)
	}
	for name, rows := range map[string][]dbq.ListShelfPartsRow{
		"no series":        {whole[0], part(1, "a", "Barsoom: A Princess of Mars", 2, 3, ga), whole[2]},
		"another position": {whole[0], placed(part(1, "a", "Barsoom: The Gods of Mars", 2, 3, ga), "barsoom#2"), whole[2]},
		"a part twice": {whole[0], whole[1], whole[2],
			placed(part(1, "a", "Barsoom: A Princess of Mars, again", 2, 3, ga), "barsoom#1")},
	} {
		if got := partSets(rows); len(got) != 0 {
			t.Errorf("%s: joined %+v", name, got)
		}
	}
}

// What stops a whole set being joined, said in words a card can carry.
func TestAWholeSetSaysWhyItWasNotJoined(t *testing.T) {
	set := partSet{part(1, "a", "X (1 of 2)", 1, 2, ""), part(1, "a", "X (2 of 2)", 2, 2, "")}
	if why := set.whyNotJoined(); why != "" {
		t.Errorf("a plain set was refused: %s", why)
	}
	set[0].HandEdited = true // part 1 is kept, so its correction survives
	if why := set.whyNotJoined(); why != "" {
		t.Errorf("a correction on the part kept refused the join: %s", why)
	}
	for name, change := range map[string]func(s partSet){
		"a correction on a part that goes": func(s partSet) { s[1].HandEdited = true },
		"a part with no running time":      func(s partSet) { s[1].RuntimeSeconds = 0 },
		"an ebook's parts":                 func(s partSet) { s[0].Format = "ebook" },
	} {
		s := partSet{part(1, "a", "X (1 of 2)", 1, 2, ""), part(1, "a", "X (2 of 2)", 2, 2, "")}
		change(s)
		if why := s.whyNotJoined(); why == "" {
			t.Errorf("%s: joined", name)
		}
	}
}
