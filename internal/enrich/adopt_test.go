package enrich

import "testing"

// matchCatalogue is the decision that could put one book's files under
// another's title, so it is pinned without a database, as planOwned is.

func TestAnIdentifierListedByOneRecordDecides(t *testing.T) {
	candidates := []matchCandidate{{Record: "2", Title: "A Princess of Mars", Readers: 90000}}
	got, ok := matchCatalogue("1, part 3 - A Princess of Mars", []string{"9"}, candidates)
	if !ok || got != "9" {
		t.Errorf("got %v, %v; want the record listing our ISBN", got, ok)
	}
}

// An ISBN a provider lists under two records says nothing about which one this
// is, so the title decides instead.
func TestAnIdentifierListedByTwoRecordsFallsBackToTheTitle(t *testing.T) {
	candidates := []matchCandidate{{Record: "2", Title: "The Beasts of Tarzan", Readers: 70000}}
	got, ok := matchCatalogue("The Beasts of Tarzan", []string{"8", "9"}, candidates)
	if !ok || got != "2" {
		t.Errorf("got %v, %v; want the title's book", got, ok)
	}
}

func TestTheMostReadTitleWinsAndATieIsNoMatch(t *testing.T) {
	got, ok := matchCatalogue("The Beasts of Tarzan", nil, []matchCandidate{
		{Record: "1", Title: "The Beasts of Tarzan", Readers: 3},
		{Record: "2", Title: "The Beasts of Tarzan", Readers: 70000},
		{Record: "3", Title: "The Beasts of Tarzan", Readers: 3},
	})
	if !ok || got != "2" {
		t.Errorf("got %v, %v; want the most-read record", got, ok)
	}
	if got, ok := matchCatalogue("The Land That Time Forgot", nil, []matchCandidate{
		{Record: "4", Title: "The Land That Time Forgot", Readers: 10},
		{Record: "5", Title: "The Land That Time Forgot", Readers: 10},
	}); ok {
		t.Errorf("an ambiguous title matched %v", got)
	}
}

// THE TIER IS WHAT PROTECTS THE LOOSE CASE, so it is pinned here.
//
// `Barsoom Adventure Game: Thuvia, Maid of Mars` agrees with a shelf book called
// `Thuvia, Maid of Mars` once the franchise prefix comes off — and the game book is
// NOT the novel. Nothing in either string says so, which is why the guard is
// not a string rule: the novel's own record agrees as stated, and stated
// evidence outranks decorated whatever the reader counts say. Reversed too,
// because the answer must not depend on which order the candidates arrive in.
func TestAStatedTitleBeatsAMoreReadDecoratedOne(t *testing.T) {
	game := matchCandidate{Record: "1", Title: "Barsoom Adventure Game: Thuvia, Maid of Mars", Readers: 90000}
	novel := matchCandidate{Record: "2", Title: "Thuvia, Maid of Mars", Readers: 12}
	for _, candidates := range [][]matchCandidate{{game, novel}, {novel, game}} {
		got, ok := matchCatalogue("Thuvia, Maid of Mars", nil, candidates)
		if !ok || got != novel.Record {
			t.Errorf("got %v, %v; want the novel's own record despite the game book's readers", got, ok)
		}
	}
}

// And with no stated agreement to prefer, the decorated one is the answer: the
// shelf holds `A Princess of Mars` and Hardcover calls it `Barsoom: A Princess
// of Mars`, which is the whole point of the relaxed rule.
func TestADecoratedTitleMatchesWhenNothingAgreesAsStated(t *testing.T) {
	got, ok := matchCatalogue("A Princess of Mars", nil, []matchCandidate{
		{Record: "3", Title: "Barsoom: A Princess of Mars", Readers: 90000},
		{Record: "4", Title: "The Gods of Mars", Readers: 60000},
	})
	if !ok || got != "3" {
		t.Errorf("got %v, %v; want the franchise-prefixed record", got, ok)
	}
}

// FALSIFIER: the same author's similarly named book is not ours.
func TestASimilarTitleIsNoMatch(t *testing.T) {
	if got, ok := matchCatalogue("Barsoom: Under the Moons of Mars", nil, []matchCandidate{
		{Record: "6", Title: "Barsoom: A Princess of Mars", Readers: 90000},
		{Record: "7", Title: "The Gods of Mars", Readers: 60000},
	}); ok {
		t.Errorf("a different book matched: %v", got)
	}
}
