package grouping

import "testing"

// Shapes the file-title check meets, file title first, record title second.
// An empty title, or one of nothing but numbers or articles, says nothing.
func TestTitlesThatAreTheSameBookDoNotContradict(t *testing.T) {
	for _, c := range [][2]string{
		{"Jungle Tales: From the Tarzan", "Jungle Tales"},
		{"01 The Land That Time Forgot", "The Land That Time Forgot"},
		{"The Son of Tarzan (9780000000323)", "The Son of Tarzan"},
		{"Romans Nationaux 03 - Friend Fritz", "Friend Fritz"},
		{"Pirate Tales-Treasure Island", "Treasure Island"},
		{"Twenty Years After: The Three Musketeers Book 7", "Twenty Years After"},
		{"Chessmen of Mars : A Barsoom Novel (9780000000231)", "The Chessmen of Mars"},
		{"Through the Looking-Glass and What Alice Found There", "Through the Looking-Glass, and What Alice Found There: Alice's Adventures in Wonderland, Book 3"},
		{"Doctor Ox and Other Stories : Volume Two", "Doctor Ox and Other Stories, Volume 2"},
		{"Journey to the Center of the Earth--Voyages Extraordinaires", "Journey to the Center of the Earth"},
		{"Pellucidar versus the Mahars", "The Mahars"},
		{"Sea Trader Box Set - Books 4-6: Captain Kettle, The Cruise of the Cachalot, Sea Trader on the Spanish Main", "Sea Trader: Books 4-6"},
		{"The Marvelous Land of Oz", "The Marvelous Land of Oz: The Rise of the Gnome King: An Official Oz Novel"},
		{"TTM-03. The Vicomte de Bragelonne", "The Vicomte de Bragelonne"},
		// An accent, and a compound written with and without its hyphen,
		// either way round.
		{"My Antonia (Barnes & Noble Classics Series)", "My Ántonia"},
		{"The Man-Eaters of Tsavo", "Maneaters of Tsavo"},
		{"Maneaters of Tsavo", "The Man-Eaters of Tsavo"},
		{"The Man-Eaters of Tsavo", "The Man Eaters of Tsavo"},
		{"", "The Lost Princess"},
		{"01", "The Lost Princess"},
		{"The", "The Lost Princess"},
	} {
		if TitlesContradict(c[0], c[1]) {
			t.Errorf("%q and %q contradict; they are one book", c[0], c[1])
		}
	}
}

func TestTitlesOfDifferentBooksContradict(t *testing.T) {
	for _, c := range [][2]string{
		{"The Oakdale Affair", "The Lost Princess"},
		{"The Warlord of Mars", "The Moon Maid"},
		{"Twenty Years After: The Three Musketeers Book 7", "The Hunting of the Snark"},
		// Still two books after the folds: a manga or graphic-novel record
		// matched to a classic.
		{"Les Miserables (abridged) (Barnes & Noble Classics Series)", "Manga Classics: Les Miserables"},
		{"The Princess and the Goblin: A Fairy Tale", "The Princess and the Goblin: A Graphic Novel"},
		{"Man-Eaters Tales", "Manor Tales"},
	} {
		if !TitlesContradict(c[0], c[1]) {
			t.Errorf("%q and %q do not contradict; they are two books", c[0], c[1])
		}
	}
}

// Derived titles against their files.
func TestTitleWitnessed(t *testing.T) {
	for _, c := range []struct {
		title, file string
		want        bool
	}{
		{"The Son of Tarzan", "The Son of Tarzan (9780000000323)", true},
		{"South Sea Tales #8", "South Sea Tales #8: The Heathen", true},
		{"Romans Nationaux", "Romans Nationaux: Origins", true},
		{"The Iron Heel", "The Iron Heel", true},
		// The file does not vouch for the part marker the folder added.
		{"下 - The Time Machine", "The Time Machine", false},
		{"1, part 3 - A Princess of Mars", "A Princess of Mars", false},
		// A shop's collection listing holding book one.
		{"Tarzan Series (Book 4 & 5) by Edgar Rice Burroughs 2 Books Collection Set", "Tarzan of the Apes", false},
		{"The Iron Heel", "", false},
	} {
		if got := TitleWitnessed(c.title, c.file); got != c.want {
			t.Errorf("TitleWitnessed(%q, %q) = %v, want %v", c.title, c.file, got, c.want)
		}
	}
}
