package grouping

import "testing"

// Names the engine has to read right before it can answer "is this one book?"
// itself, each with its falsifier.

func TestOneBooksPartsAreOneAlbum(t *testing.T) {
	for _, albums := range [][]string{
		{"Edgar Rice Burroughs - Barsoom 02 - The Gods of Mars  pt 1",
			"Edgar Rice Burroughs - Barsoom 02 - The Gods of Mars  pt 2",
			"Edgar Rice Burroughs - Barsoom 02 - The Gods of Mars  pt 3"},
		{"Tarzan 2: The Return of Tarzan (2 of 5)",
			"Tarzan 2: The Return of Tarzan (3 of 5)"},
		{"The Return of Tarzan Part 1", "The Return of Tarzan Part 2"},
	} {
		var files []File
		for _, a := range albums {
			files = append(files, File{Path: a + ".mp3", Tags: Tags{Album: a}})
		}
		if r := albumSignal(files); r.Verdict != Agree {
			t.Errorf("%q: %v — %s", albums, r.Verdict, r.Observation)
		}
	}
	// A placeholder is no album at all, however many times it is written.
	placeholders := []File{
		{Path: "1.mp3", Tags: Tags{Album: "Unknown Album (7/9/2013 5:21:15 PM)"}},
		{Path: "2.mp3", Tags: Tags{Album: "Unknown Album (7/9/2013 5:27:43 PM)"}},
	}
	if r := albumSignal(placeholders); r.Verdict != Silent {
		t.Errorf("placeholders: %v — %s", r.Verdict, r.Observation)
	}
	// The falsifier: two books of one series are still two albums.
	two := []File{
		{Path: "a.mp3", Tags: Tags{Album: "Barsoom 01 - A Princess of Mars"}},
		{Path: "b.mp3", Tags: Tags{Album: "Barsoom 02 - The Gods of Mars"}},
	}
	if r := albumSignal(two); r.Verdict != Dissent {
		t.Errorf("two books read as one album: %s", r.Observation)
	}
}

func TestNOfMNumberingIsOneRelease(t *testing.T) {
	for _, pair := range [][2]string{
		{"Abraham Merritt - The Moon Pool - 01 of 44.mp3", "Abraham Merritt - The Moon Pool - 02 of 44.mp3"},
		{"The Lost World - 1 of 8.mp3", "The Lost World - 2 of 8.mp3"},
		// A leading part code.
		{"BSW1-3 Edgar Rice Burroughs - The Outlaw of Torn.mp3", "BSW3-3 Edgar Rice Burroughs - The Outlaw of Torn.mp3"},
	} {
		a, b := releaseStem(pair[0], ""), releaseStem(pair[1], "")
		if a != b || a == "" {
			t.Errorf("%q -> %q, %q -> %q", pair[0], a, pair[1], b)
		}
	}
}

// The falsifiers for a part code: two books under codes are still two, and a
// "part" past its count is not a part code at all.
func TestAPartCodeIsNotAnyLeadingCode(t *testing.T) {
	if a, b := releaseStem("BSW1-3 The Outlaw of Torn.mp3", ""), releaseStem("BSE1-3 The Monster Men.mp3", ""); a == b {
		t.Errorf("two books under part codes read as one: %q", a)
	}
	if got := releaseStem("AB5-3 Some Book.mp3", ""); got != "AB5-3 Some Book" {
		t.Errorf("part 5 of 3 was taken off: %q", got)
	}
}

func TestANameLedByItsSeriesNamesTheBookAfterIt(t *testing.T) {
	for name, want := range map[string]string{
		"Romans Nationaux 05 - The Plebiscite": "The Plebiscite",
		"Romans Nationaux 1.1 - The Bells":     "The Bells",
		"The Lost Continent. Tom 6. Atlantis":  "Atlantis",
		// Not led by a series: the name stands.
		"Voyages Extraordinaires #1-4":    "Voyages Extraordinaires #1-4",
		"Tales of Soldiers and Civilians": "Tales of Soldiers and Civilians",
		"Atlantis":                        "Atlantis",
	} {
		if got := SeriesLedTitle(name); got != want {
			t.Errorf("SeriesLedTitle(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestFilesNamingOneBookUnderItsSeriesAgree(t *testing.T) {
	files := []File{
		{Path: "The Lost Continent. Tom 6. Atlantis.epub"},
		{Path: "Atlantis.mobi"},
		{Path: "Atlantis.epub"},
	}
	if r, _ := readNames(files, "C. J. Cutcliffe Hyne", "C. J. Cutcliffe Hyne/The Lost Continent. Tom 6. Atlantis"); r.Verdict != Agree {
		t.Errorf("%v — %s", r.Verdict, r.Observation)
	}
	stated := []File{
		{Path: "a.mobi", Tags: Tags{Title: "Romans Nationaux 05 - The Plebiscite"}},
		{Path: "b.epub", Tags: Tags{Title: "The Plebiscite"}},
	}
	if r := embeddedTitleSignal(stated, "Erckmann-Chatrian"); r.Verdict != Agree {
		t.Errorf("embedded: %v — %s", r.Verdict, r.Observation)
	}
	// The falsifier: an omnibus beside a book is two releases.
	mixed := []File{{Path: "Michael Strogoff.epub"}, {Path: "Voyages Extraordinaires #1-4.epub"}}
	if r, _ := readNames(mixed, "Jules Verne", "Jules Verne/Michael Strogoff"); r.Verdict == Agree {
		t.Errorf("a book and an omnibus read as one release: %s", r.Observation)
	}
}

func TestASeriesAndAPlaceInItNamesNoBook(t *testing.T) {
	for title, series := range map[string]string{
		"Sherlock Holmes, Book 18":              "Sherlock Holmes",
		"Doctor Ox and Other Stories, Volume 2": "Doctor Ox and Other Stories",
		"Beyond Thirty, Vol. 2":                 "Beyond Thirty",
		"Romans Nationaux #3":                   "Romans Nationaux",
		"Waverley Novels Book Two":              "Waverley Novels",
	} {
		if got, ok := SeriesPosition(title); !ok || got != series {
			t.Errorf("SeriesPosition(%q) = %q, %v; want %q", title, got, ok, series)
		}
	}
	for _, title := range []string{"Tales of Soldiers and Civilians", "Ralph 124C 41+", "The Book of Wonder", "The Land of Mist",
		"Romans Nationaux 05 - The Plebiscite", "Volume 2", "The 39 Steps"} {
		if got, ok := SeriesPosition(title); ok {
			t.Errorf("SeriesPosition(%q) = %q: a book read as a position", title, got)
		}
	}
}

func TestTwoPeoplesBooksOfOneNameAreTwoBooks(t *testing.T) {
	ebook := func(id, author, title string) Subject {
		return Subject{
			ID: id, Dir: author + "/" + title, Format: "ebook", FilesComplete: true,
			Identity: Identity{Title: title, Authors: []string{author}},
			Files:    []File{{ID: id + "1", Path: title + ".epub", ContentHash: "bytes-" + id}},
		}
	}
	for _, pair := range [][2]Subject{
		{ebook("a", "Frederick Marryat", "The Wolf"), ebook("b", "Frank Norris", "Wolf")},
		{ebook("c", "Thomas Middleton", "The Changeling"), ebook("d", "Vernon Lee", "Changeling")},
	} {
		if got := Reconcile(pair[0], pair[1]); got.Relation != RelationDistinct {
			t.Errorf("%s / %s: %s at %.2f — %v", pair[0].Dir, pair[1].Dir, got.Relation, got.Confidence, got.Reasons)
		}
	}
	// The falsifiers. Two copies by one author are still a question about one
	// book; an author nobody filed is no disagreement; a shared identifier
	// says they are one book whoever is credited.
	same := Reconcile(ebook("e", "L. M. Montgomery", "Rilla of Ingleside"), ebook("f", "L. M. Montgomery", "Rilla of Ingleside"))
	loose := ebook("g", "", "The Wolf")
	loose.Identity.Authors = nil
	unknown := Reconcile(ebook("a", "Frederick Marryat", "The Wolf"), loose)
	x, y := ebook("h", "Frederick Marryat", "The Wolf"), ebook("i", "F. Marryat Estate", "The Wolf")
	x.Identity.ISBN, y.Identity.ISBN = "9780000000033", "9780000000033"
	shared := Reconcile(x, y)
	for name, got := range map[string]Proposal{"one author": same, "unfiled author": unknown, "shared ISBN": shared} {
		if got.Relation == RelationDistinct {
			t.Errorf("%s: answered distinct — %v", name, got.Reasons)
		}
	}

	// ACROSS TWO FORMATS the same: one author's audiobook and another's ebook
	// under one title are two books.
	audio := ebook("j", "C. J. Cutcliffe Hyne", "Ralph 124C 41+")
	audio.Format = "audiobook"
	if got := Reconcile(audio, ebook("k", "H. Rider Haggard", "Ralph 124C 41+")); got.Relation != RelationDistinct {
		t.Errorf("two people's books in two formats: %s — %v", got.Relation, got.Reasons)
	}
	// One author in two formats is still linked; an identifier shared across
	// two authors still asks.
	if got := Reconcile(audio, ebook("l", "C. J. Cutcliffe Hyne", "Ralph 124C 41+")); got.Relation != RelationVariant || !got.Auto {
		t.Errorf("one author in two formats: %s, auto %v — %v", got.Relation, got.Auto, got.Reasons)
	}
	audio.Identity.ISBN = "9781234567897"
	other := ebook("m", "H. Rider Haggard", "Ralph 124C 41+")
	other.Identity.ISBN = audio.Identity.ISBN
	if got := Reconcile(audio, other); got.Relation != RelationVariant || got.Auto {
		t.Errorf("a shared ISBN across two authors: %s, auto %v — %v", got.Relation, got.Auto, got.Reasons)
	}
}
