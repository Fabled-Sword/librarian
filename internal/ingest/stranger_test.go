package ingest

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/scanner"
)

// Another book in this book's folder. The first case is the shape the
// check exists for; every one after it is a folder that must keep its files.

const fiveChildrenDir = "/books/E. Nesbit/Five Children and It"

func TestBookTwoInBookOnesFolderIsCarriedOut(t *testing.T) {
	files := []scanner.MediaFile{
		ebook(fiveChildrenDir+"/Five Children and It.epub", "Five Children and It: A Psammead Story"),
		ebook(fiveChildrenDir+"/The Phoenix and the Carpet.epub",
			"The Phoenix and the Carpet: A Psammead Story (Five Children and It) Hardcover"),
	}
	got := strangersHere("/books", fiveChildrenDir, files, "E. Nesbit")
	want := "/books/E. Nesbit/The Phoenix and the Carpet/The Phoenix and the Carpet.epub"
	if len(got) != 1 || got[0].Path != files[1].Path || got[0].To != want {
		t.Fatalf("carried = %+v, want only the Phoenix file, to %s", got, want)
	}
}

// Every format of the other book goes together, and the folder's own book
// keeps both of its.
func TestEveryFormatOfTheOtherBookGoesTogether(t *testing.T) {
	files := []scanner.MediaFile{
		ebook(fiveChildrenDir+"/Five Children and It.epub", "Five Children and It"),
		ebook(fiveChildrenDir+"/Five Children and It.pdf", ""),
		ebook(fiveChildrenDir+"/The Phoenix and the Carpet.epub", "The Phoenix and the Carpet"),
		ebook(fiveChildrenDir+"/The Phoenix and the Carpet.mobi", "The Phoenix and the Carpet"),
	}
	got := strangersHere("/books", fiveChildrenDir, files, "E. Nesbit")
	if len(got) != 2 {
		t.Fatalf("carried = %+v, want both Phoenix files", got)
	}
	for _, c := range got {
		if c.Path != files[2].Path && c.Path != files[3].Path {
			t.Errorf("carried %s, which is the folder's own book", c.Path)
		}
	}
}

// Falsifiers. A rule that carried out any second name would pass
// both tests above.
func TestAFolderKeepsFilesThatAreNotProvablyAnotherBook(t *testing.T) {
	for _, c := range []struct {
		name  string
		here  string
		files []scanner.MediaFile
	}{
		{"a series folder: no release is named for it", "/books/Jules Verne/Voyages Extraordinaires",
			[]scanner.MediaFile{
				ebook("/books/Jules Verne/Voyages Extraordinaires/Five Weeks in a Balloon.epub", "Five Weeks in a Balloon"),
				ebook("/books/Jules Verne/Voyages Extraordinaires/Journey to the Center of the Earth.epub", "Journey to the Center of the Earth"),
			}},
		{"the other file states no title", fiveChildrenDir, []scanner.MediaFile{
			ebook(fiveChildrenDir+"/Five Children and It.epub", "Five Children and It"),
			ebook(fiveChildrenDir+"/The Phoenix and the Carpet.epub", ""),
		}},
		{"its name and its metadata disagree", fiveChildrenDir, []scanner.MediaFile{
			ebook(fiveChildrenDir+"/Five Children and It.epub", "Five Children and It"),
			ebook(fiveChildrenDir+"/The Phoenix and the Carpet.epub", "The Story of the Amulet"),
		}},
		{"its metadata names this folder's book as well", fiveChildrenDir, []scanner.MediaFile{
			ebook(fiveChildrenDir+"/Five Children and It.epub", "Five Children and It"),
			ebook(fiveChildrenDir+"/The Phoenix and the Carpet.epub", "Five Children and It"),
		}},
		{"one book in two formats", fiveChildrenDir, []scanner.MediaFile{
			ebook(fiveChildrenDir+"/Five Children and It.epub", "Five Children and It"),
			ebook(fiveChildrenDir+"/Five Children and It.pdf", "Five Children and It"),
		}},
		{"one book under two names", fiveChildrenDir, []scanner.MediaFile{
			ebook(fiveChildrenDir+"/Five Children and It.epub", "Five Children and It"),
			ebook(fiveChildrenDir+"/E. Nesbit - Five Children and It.epub", "Five Children and It"),
		}},
		{"a spare named for its role", fiveChildrenDir, []scanner.MediaFile{
			ebook(fiveChildrenDir+"/Five Children and It.epub", "Five Children and It"),
			ebook(fiveChildrenDir+"/Five Children and It (alternate format).pdf", "Five Children and It"),
		}},
		{"one file", fiveChildrenDir, []scanner.MediaFile{
			ebook(fiveChildrenDir+"/The Phoenix and the Carpet.epub", "The Phoenix and the Carpet"),
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := strangersHere("/books", c.here, c.files, "E. Nesbit"); len(got) != 0 {
				t.Errorf("carried %+v out of a folder that keeps them", got)
			}
		})
	}
}

// A folder named relative to its library carries nothing out: a
// destination built from it is resolved against the working directory.
func TestAFolderNamedRelativeToItsLibraryCarriesNothing(t *testing.T) {
	files := []scanner.MediaFile{
		ebook(fiveChildrenDir+"/Five Children and It.epub", "Five Children and It"),
		ebook(fiveChildrenDir+"/The Phoenix and the Carpet.epub", "The Phoenix and the Carpet"),
	}
	if got := strangersHere("/books", "E. Nesbit/Five Children and It", files, "E. Nesbit"); len(got) != 0 {
		t.Errorf("carried %+v from a relative folder", got)
	}
}

// packEbook is a file whose metadata states a title and its creators.
func packEbook(dir, name, title string, creators ...string) scanner.MediaFile {
	f := ebook(dir+"/"+name, title)
	f.Tags.Creators = creators
	return f
}

// A collection of many authors' books copied whole into Jack London/White Fang:
// each book goes into its own author's folder, not beside White Fang under Jack
// London.
func TestAPackInABooksFolderIsFiledBookByBook(t *testing.T) {
	const here = "/books/Jack London/White Fang"
	files := []scanner.MediaFile{
		packEbook(here, "Jack London - Wolf 02 - White Fang # (v5.0).epub", "White Fang", "Jack London"),
		packEbook(here, "Jack London - [The Iron Heel 02] - White Fang (retail) (epub).epub", "White Fang: A Novel of the Near Future", "Jack London"),
		packEbook(here, "Rudyard Kipling - Just So Stories 03 - How the Leopard Got His Spots (epub).epub", "How the Leopard Got His Spots", "Rudyard Kipling"),
		packEbook(here, "Rudyard Kipling - Just So Stories 03 - How the Leopard Got His Spots (mobi).mobi", "How the Leopard Got His Spots", "Rudyard Kipling"),
		packEbook(here, "Robert Louis Stevenson & Lloyd Osbourne - The Wrong Box # (v5.0).epub", "The Wrong Box", "Robert Louis Stevenson", "Lloyd Osbourne"),
		packEbook(here, "Arthur Quiller-Couch - [Cornish Tales 03] - Dead Man's Rock (retail) (epub).epub", "Dead Man's Rock (The Cornish Tales Book 3)", "Arthur Quiller-Couch"),
		packEbook(here, "Jules Verne - Voyages Extraordinaires 02 - Journey to the Center of the Earth.epub", "Journey to the Center of the Earth", "Verne, Jules"),
	}
	got := map[string]string{}
	for _, c := range strangersHere("/books", here, files, "Jack London") {
		got[c.Path] = c.To
	}
	want := map[string]string{
		files[2].Path: "/books/Rudyard Kipling/How the Leopard Got His Spots/" + filepath.Base(files[2].Path),
		files[3].Path: "/books/Rudyard Kipling/How the Leopard Got His Spots/" + filepath.Base(files[3].Path),
		files[4].Path: "/books/Robert Louis Stevenson/The Wrong Box/" + filepath.Base(files[4].Path),
		files[5].Path: "/books/Arthur Quiller-Couch/Dead Man's Rock/" + filepath.Base(files[5].Path),
		files[6].Path: "/books/Jules Verne/Journey to the Center of the Earth/" + filepath.Base(files[6].Path),
	}
	if len(got) != len(want) {
		t.Errorf("carried %d files, want %d: %v", len(got), len(want), got)
	}
	for from, to := range want {
		if got[from] != to {
			t.Errorf("%s went to %q, want %q", filepath.Base(from), got[from], to)
		}
	}
	for _, f := range files[:2] {
		if _, ok := got[f.Path]; ok {
			t.Errorf("carried %s, which is the folder's own book", filepath.Base(f.Path))
		}
	}
}

// A pack's Romans Nationaux books in The Bells's folder: a leading
// [series] tag and a trailing year are neither the title nor the author.
func TestASeriesPackLeavesTheFolderItsOwnBook(t *testing.T) {
	const here = "/books/Erckmann-Chatrian/The Bells"
	files := []scanner.MediaFile{
		packEbook(here, "Erckmann-Chatrian - [Romans Nationaux 1.1] The Bells - 2019.epub", "The Bells", "Erckmann-Chatrian"),
		packEbook(here, "Erckmann-Chatrian - [Romans Nationaux 0.0] Drive - 2012.epub", "Drive", "Erckmann-Chatrian"),
		packEbook(here, "Erckmann-Chatrian - [Romans Nationaux 0.0] Drive - 2012.mobi", "Drive (Romans Nationaux)", "Erckmann-Chatrian"),
		packEbook(here, "Erckmann-Chatrian - [Romans Nationaux 8.0] The Invasion of France.epub", "The Invasion of France", "Erckmann-Chatrian"),
	}
	got := strangersHere("/books", here, files, "Erckmann-Chatrian")
	if len(got) != 3 {
		t.Fatalf("carried %+v, want Drive twice and The Invasion of France", got)
	}
	for _, c := range got {
		dir := filepath.Dir(c.To)
		if dir != "/books/Erckmann-Chatrian/Drive" && dir != "/books/Erckmann-Chatrian/The Invasion of France" {
			t.Errorf("%s went to %s", filepath.Base(c.Path), dir)
		}
	}
}

// Falsifiers for the author: a pack file the metadata does not
// vouch for stays where it is, and so does one whose name states no author
// when its metadata credits somebody other than the folder's.
func TestAFileWhoseAuthorIsNotWitnessedStays(t *testing.T) {
	const here = "/books/Jack London/White Fang"
	own := packEbook(here, "Jack London - Wolf 02 - White Fang # (v5.0).epub", "White Fang", "Jack London")
	for _, c := range []struct {
		name string
		f    scanner.MediaFile
	}{
		{"the metadata credits nobody, as a PDF's does",
			packEbook(here, "John Jacob Astor - Jupiter 01 - A Journey in Other Worlds # (keep) (v5.0).pdf", "A Journey in Other Worlds")},
		{"the metadata credits somebody else",
			packEbook(here, "Anthologies - Weird Tales 01 - The Monkey's Paw # Various (ed) (shift).epub", "The Monkey's Paw", "Jacobs, W. W.", "Machen, Arthur")},
		{"the packer's note names somebody the metadata does not",
			packEbook(here, "Allan Quatermain - Haggardverse 02 - King Solomon's Mines # H. Rider Haggard (v5.0).epub", "King Solomon's Mines", "Somebody Else")},
		{"no author in the name, and the metadata is not the folder's",
			packEbook(here, "Roughing It.epub", "Roughing It", "Mark Twain")},
		{"the title the name states is not the metadata's",
			packEbook(here, "Rudyard Kipling - Just So Stories 03 - How the Leopard Got His Spots.epub", "The Cat That Walked by Himself", "Rudyard Kipling")},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := strangersHere("/books", here, []scanner.MediaFile{own, c.f}, "Jack London"); len(got) != 0 {
				t.Errorf("carried %+v", got)
			}
		})
	}
}

// What a file's name states, on the shapes packs and downloads use.
func TestAFileNameStatesItsAuthorAndTitle(t *testing.T) {
	for _, c := range []struct{ name, author, title string }{
		{"The Phoenix and the Carpet.epub", "", "The Phoenix and the Carpet"},
		{"E. Nesbit - Five Children and It.epub", "E. Nesbit", "Five Children and It"},
		{"Five Children and It (alternate format).pdf", "", "Five Children and It"},
		{"Jules Verne - Voyages Extraordinaires 02 - Journey to the Center of the Earth.epub", "Jules Verne", "Journey to the Center of the Earth"},
		{"William Hope Hodgson - Carnacki 02 - The Night Land # (US) (v5.0).epub", "William Hope Hodgson", "The Night Land"},
		{"Arthur Quiller-Couch - [Cornish Tales 03] - Dead Man's Rock (retail) (epub).epub", "Arthur Quiller-Couch", "Dead Man's Rock"},
		{"Erckmann-Chatrian - [Romans Nationaux 1.1] The Bells - 2019.mobi", "Erckmann-Chatrian", "The Bells"},
		{"Erckmann-Chatrian - [Romans Nationaux 9.0] The Blockade.epub", "Erckmann-Chatrian", "The Blockade"},
		{"An Author - 1899.epub", "An Author", "1899"},
		// Calibre's export repeats the author at the end.
		{"Montgomery, L. M. - Anne of Green Gables 05 - Anne of the Island - Montgomery, L. M..epub", "Montgomery, L. M.", "Anne of the Island"},
		{"Hope, Anthony - Ruritania 02 - Rupert of Hentzau - Hope, Anthony_.epub", "Hope, Anthony", "Rupert of Hentzau"},
		{"Le Fanu, Sheridan - Carmilla - Le Fanu, Sheridan.epub", "Le Fanu, Sheridan", "Carmilla"},
		// A place in a series in front is not the author; what is left is
		// read either way round by provenBook.
		{"3 - Uncle Silas - Sheridan Le Fanu.mobi", "Uncle Silas", "Sheridan Le Fanu"},
	} {
		if a, title := releaseName("/books/x/" + c.name); a != c.author || title != c.title {
			t.Errorf("releaseName(%q) = %q, %q; want %q, %q", c.name, a, title, c.author, c.title)
		}
	}
}

// The library folder is the folder on disk less its path inside the library.
func TestALibraryRootIsTheFolderLessItsPath(t *testing.T) {
	for _, c := range []struct {
		abs, rel, want string
	}{
		{"/media/books/Jack London/White Fang", "Jack London/White Fang", "/media/books"},
		{"/media/books/Jack London/White Fang/", "Jack London/White Fang", "/media/books"},
		{"/media/books/Jack London/White Fang", "Jules Verne/White Fang", ""},
		{"Jack London/White Fang", "Jack London/White Fang", ""},
		{"/media/books", ".", ""},
	} {
		if got := libraryRoot(scanner.DirectoryScan{AbsDir: c.abs, Dir: c.rel}); got != c.want {
			t.Errorf("libraryRoot(%s, %s) = %q, want %q", c.abs, c.rel, got, c.want)
		}
	}
}

// romansNationauxFolder is The Bells's folder holding Drive too.
func romansNationauxFolder() scanner.DirectoryScan {
	const here = "/books/Erckmann-Chatrian/The Bells"
	own := packEbook(here, "Erckmann-Chatrian - [Romans Nationaux 1.1] The Bells - 2019.epub",
		"The Bells", "Erckmann-Chatrian")
	drive := packEbook(here, "Erckmann-Chatrian - [Romans Nationaux 0.0] Drive - 2012.epub", "Drive", "Erckmann-Chatrian")
	own.SizeBytes, drive.SizeBytes = 100, 100
	return scanner.DirectoryScan{Dir: "Erckmann-Chatrian/The Bells", AbsDir: here,
		Ebooks: []scanner.MediaFile{own, drive}}
}

// The folder is not catalogued while it holds another book: the other book is
// carried out, it leaves the book catalogued as this folder, and the full
// rescan the carry asks for catalogues what is left.
func TestAFolderHoldingAnotherBookWaitsWhileItMoves(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)
	in.Target.Format = "ebook"
	d := romansNationauxFolder()
	own, drive := d.Ebooks[0], d.Ebooks[1]

	// Catalogued as this folder, both files: the shelf's grouping edd8db67.
	g := dbq.BookGrouping{ID: q.id(), EditionID: q.id(), Status: "needs_review", DecidedBy: "auto"}
	q.existing = map[string]dbq.BookGrouping{own.ContentHash: g, drive.ContentHash: g}
	for _, f := range d.Ebooks {
		id := q.id()
		if q.fileIDs == nil {
			q.fileIDs = map[string]pgtype.UUID{}
			q.mediaPaths = map[pgtype.UUID][]string{}
		}
		q.fileIDs[f.ContentHash] = id
		q.mediaPaths[id] = []string{f.Path}
		q.members = append(q.members, dbq.AddGroupingMemberParams{GroupingID: g.ID, MediaFileID: id})
	}

	res := mustIngest(t, in, d)
	if !res.Skipped || len(q.editions) != 0 || len(q.rederived) != 0 {
		t.Fatalf("skipped=%v editions=%d rederived=%d: the folder was catalogued with another book in it",
			res.Skipped, len(q.editions), len(q.rederived))
	}
	if len(res.OtherBooks) != 1 || res.OtherBooks[0].Path != drive.Path ||
		res.OtherBooks[0].To != "/books/Erckmann-Chatrian/Drive/"+filepath.Base(drive.Path) {
		t.Errorf("strangers = %+v, want Drive into Erckmann-Chatrian/Drive", res.OtherBooks)
	}
	if res.Root != "/books" {
		t.Errorf("root = %q, want /books", res.Root)
	}

	// Falsifier: a person confirmed this folder as one book, so nothing moves
	// and it is catalogued as it stands.
	q.existing[own.ContentHash] = dbq.BookGrouping{ID: g.ID, EditionID: g.EditionID, Status: "confirmed", DecidedBy: "human"}
	q.existing[drive.ContentHash] = q.existing[own.ContentHash]
	res = mustIngest(t, in, d)
	if len(res.OtherBooks) != 0 || res.Skipped {
		t.Errorf("moved %+v out of a folder a person confirmed as one book (skipped=%v)", res.OtherBooks, res.Skipped)
	}
}

// Bytes already in their book's own folder are a copy of that book here, not
// a new book: kept out of this folder's book, and not founded again.
func TestAnotherBookAlreadyInItsFolderIsACopyOfIt(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)
	in.Target.Format = "ebook"
	d := romansNationauxFolder()
	drive := d.Ebooks[1]
	kept := "/books/Erckmann-Chatrian/Drive/Drive.epub"
	id := q.id()
	q.fileIDs = map[string]pgtype.UUID{drive.ContentHash: id}
	q.mediaPaths = map[pgtype.UUID][]string{id: {kept}}

	res := mustIngest(t, in, d)
	if len(res.OtherBooks) != 0 {
		t.Errorf("other books = %+v, want none: its bytes are already its book's", res.OtherBooks)
	}
	if len(res.Spares) != 1 || res.Spares[0] != drive.Path {
		t.Errorf("spares = %v, want this folder's Drive", res.Spares)
	}
}

// The author folder the shelf already has is the one a carried book joins:
// "Erckmann Chatrian" and "Erckmann-Chatrian" are one person.
func TestACarriedBookJoinsTheAuthorFolderTheShelfHas(t *testing.T) {
	shelved := map[string][]string{"erckmannchatrian": {"Erckmann-Chatrian"}}
	got := intoShelvedAuthor("/books", "/books/Erckmann Chatrian/Drive/x.mobi", shelved)
	if got != "/books/Erckmann-Chatrian/Drive/x.mobi" {
		t.Errorf("went to %s, want the shelf's Erckmann-Chatrian folder", got)
	}
	// Falsifiers: another person, and a path that is not author/title/file.
	if got := intoShelvedAuthor("/books", "/books/James Smith/Drive/x.mobi", shelved); got != "/books/James Smith/Drive/x.mobi" {
		t.Errorf("another person's book went to %s", got)
	}
	if got := intoShelvedAuthor("/books", "/books/Erckmann Chatrian/x.mobi", shelved); got != "/books/Erckmann Chatrian/x.mobi" {
		t.Errorf("a path with no title folder was rewritten to %s", got)
	}
	// An accent one spelling leaves off is the same person.
	intoShelvedAuthor("/books", "/books/Jose Rizal/Noli Me Tangere/a.epub", shelved)
	if got := intoShelvedAuthor("/books", "/books/José Rizal/Last Shot/b.epub", shelved); got != "/books/Jose Rizal/Last Shot/b.epub" {
		t.Errorf("the accented spelling went to %s, want the first's folder", got)
	}
	// Two spellings of a new author in one pass make one folder.
	intoShelvedAuthor("/books", "/books/Robert W Chambers/The King in Yellow/a.epub", shelved)
	if got := intoShelvedAuthor("/books", "/books/Robert W. Chambers/The King in Yellow/b.epub", shelved); got != "/books/Robert W Chambers/The King in Yellow/b.epub" {
		t.Errorf("the second spelling went to %s, want the first's folder", got)
	}
}

// A shelf holding both spellings already sends the book to the spelling that
// has its folder, not to whichever sorts first (The Blockade under
// "Erckmann Chatrian", Friend Fritz under "Erckmann-Chatrian").
func TestACarriedBookJoinsTheSpellingThatHoldsItsFolder(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"Erckmann Chatrian/The Blockade", "Erckmann-Chatrian/Friend Fritz"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	shelved := authorFolders(root)
	if got := shelved["erckmannchatrian"]; len(got) != 2 {
		t.Fatalf("spellings = %v, want both", got)
	}
	from := filepath.Join(root, "Erckmann Chatrian", "Friend Fritz", "x.mobi")
	if got, want := intoShelvedAuthor(root, from, shelved), filepath.Join(root, "Erckmann-Chatrian", "Friend Fritz", "x.mobi"); got != want {
		t.Errorf("went to %s, want %s", got, want)
	}
	// Falsifier: a book neither spelling holds goes to the first.
	from = filepath.Join(root, "Erckmann-Chatrian", "The Invasion of France", "x.mobi")
	if got, want := intoShelvedAuthor(root, from, shelved), filepath.Join(root, "Erckmann Chatrian", "The Invasion of France", "x.mobi"); got != want {
		t.Errorf("went to %s, want %s", got, want)
	}
}

// A carried book joins the folder its author's shelf already has for it,
// spelled however the shelf spells it: `Edgar Allan Poe/The fall of the house of usher`
// was made beside `The Fall of the House of Usher`, and books were split in two.
func TestACarriedBookJoinsTheFolderItsShelfHasForIt(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"Edgar Allan Poe/The Fall of the House of Usher", "Edgar Allan Poe/Ligeia", "Sheridan Le Fanu/Uncle Silas"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	books := bookFolders{}
	for _, c := range []struct{ to, want string }{
		{"Edgar Allan Poe/The fall of the house of usher/a.epub", "Edgar Allan Poe/The Fall of the House of Usher/a.epub"},
		{"Edgar Allan Poe/LIGEIA/b.mobi", "Edgar Allan Poe/Ligeia/b.mobi"},
		{"Sheridan Le Fanu/Unclesilas/c.epub", "Sheridan Le Fanu/Uncle Silas/c.epub"},
		// Falsifiers: another book stays its own, and a book the
		// shelf does not hold keeps the name it came with — which the next
		// spelling of it then joins.
		{"Edgar Allan Poe/The Fall of the House of Usher 2/d.epub", "Edgar Allan Poe/The Fall of the House of Usher 2/d.epub"},
		{"Edgar Allan Poe/Berenice/e.epub", "Edgar Allan Poe/Berenice/e.epub"},
		{"Edgar Allan Poe/BERENICE/f.mobi", "Edgar Allan Poe/Berenice/f.mobi"},
	} {
		if got, want := books.into(root, filepath.Join(root, c.to)), filepath.Join(root, c.want); got != want {
			t.Errorf("%s went to %s, want %s", c.to, got, want)
		}
	}
}

// The other shapes packs name their files in:
// a subtitle joined by a hyphen or "--", an editor's "(ed)", an
// accent one side leaves off, and a franchise named first with the author in
// the packer's note.
func TestAPackFileIsReadTheWayItsPackerWroteIt(t *testing.T) {
	const here = "/books/Jack London/White Fang"
	own := packEbook(here, "Jack London - Wolf 02 - White Fang # (v5.0).epub", "White Fang", "Jack London")
	for _, c := range []struct {
		f    scanner.MediaFile
		want string
	}{
		{packEbook(here, "Garrett P. Serviss - A Columbus of Space-A Novel # (v5.0).epub", "A Columbus of Space", "Serviss, Garrett P."),
			"/books/Garrett P. Serviss/A Columbus of Space"},
		{packEbook(here, "Frank R. Stockton - Rudder Grange 08 - Pomona 01-The Lady or the Tiger # (v5.0).epub", "The Lady or the Tiger", "Frank R. Stockton"),
			"/books/Frank R. Stockton/The Lady or the Tiger"},
		{packEbook(here, "Dorothy Scarborough (ed) - Modern Ghosts.epub", "Modern Ghosts--New horror stories by masters of the genre", "Dorothy Scarborough"),
			"/books/Dorothy Scarborough/Modern Ghosts"},
		{packEbook(here, "Jose Rizal - Philippine Novels 02.5 - Noli Me Tangere # SS (v5.0).epub", "Noli Me Tangere", "José Rizal"),
			"/books/Jose Rizal/Noli Me Tangere"},
		{packEbook(here, "Gothic Theatre - Mercy # play by Frank Norris (v5.0).epub", "Mercy", "Frank Norris"),
			"/books/Frank Norris/Mercy"},
		{packEbook(here, "Philippine Tales - Last Shot-A Crisostomo and Elias Novel # Jose Rizal (v5.0).epub", "Last Shot (Philippine Tales)", "José Rizal"),
			"/books/José Rizal/Last Shot"},
		// Name and metadata agree outright.
		{packEbook(here, "Edward Page Mitchell - Exchanging Their Souls # (v5.0).epub", "Exchanging Their Souls", "Edward Page Mitchell"),
			"/books/Edward Page Mitchell/Exchanging Their Souls"},
		{packEbook(here, "Fitz-James O'Brien & Ralph Adams Cram - Black Spirits 02 - The Diamond Lens # (v5.0).epub", "The Diamond Lens", "Fitz-James O'Brien"),
			"/books/Fitz-James O'Brien/The Diamond Lens"},
	} {
		got := strangersHere("/books", here, []scanner.MediaFile{own, c.f}, "Jack London")
		if len(got) != 1 || filepath.Dir(got[0].To) != c.want {
			t.Errorf("%s: carried %+v, want into %s", filepath.Base(c.f.Path), got, c.want)
		}
	}
}

// Some MOBIs call themselves "Romans Nationaux 03 - Friend Fritz": a
// series position in front of the metadata's title is not the title.
func TestAStatedTitleLedByItsSeriesPositionIsStillTheTitle(t *testing.T) {
	const here = "/books/Erckmann-Chatrian/The Bells"
	own := packEbook(here, "Erckmann-Chatrian - [Romans Nationaux 1.1] The Bells - 2019.mobi",
		"The Bells", "Erckmann-Chatrian, Alexandre Chatrian")
	gate := packEbook(here, "Erckmann-Chatrian - [Romans Nationaux 3.0] Friend Fritz - 2013.mobi",
		"Romans Nationaux 03 - Friend Fritz", "Chatrian, Erckmann")
	got := strangersHere("/books", here, []scanner.MediaFile{own, gate}, "Erckmann-Chatrian")
	if len(got) != 1 || filepath.Dir(got[0].To) != "/books/Erckmann-Chatrian/Friend Fritz" {
		t.Errorf("carried %+v, want Friend Fritz into its own folder", got)
	}
	// Falsifier: the name and the metadata name different books.
	other := packEbook(here, "Erckmann-Chatrian - [Romans Nationaux 5.0] The Plebiscite - 2015.mobi",
		"Romans Nationaux 03 - Friend Fritz", "Chatrian, Erckmann")
	if got := strangersHere("/books", here, []scanner.MediaFile{own, other}, "Erckmann-Chatrian"); len(got) != 0 {
		t.Errorf("carried %+v, whose name and metadata disagree", got)
	}
}

// A MOBI carried into its book's folder joins the book: Friend Fritz is a
// book a person confirmed, so nothing re-derives it, and without this
// "1 file(s) appeared beside an already-decided book" would be the only thing
// anyone heard about it. The falsifiers: a second copy in a format the book already holds,
// a file whose name and metadata name another book, and two different files
// of one new format, which is a question rather than an answer.
func TestAnotherFormatCarriedBesideItsBookJoinsIt(t *testing.T) {
	const here = "/books/Erckmann-Chatrian/Friend Fritz"
	epub := packEbook(here, "Friend Fritz.epub", "Friend Fritz", "Erckmann-Chatrian")
	pdf := packEbook(here, "Friend Fritz.pdf", "Friend Fritz", "Erckmann-Chatrian")
	members := map[string]bool{epub.ContentHash: true, pdf.ContentHash: true}
	titles := []string{"Friend Fritz", "Friend Fritz"}
	mobi := packEbook(here, "Erckmann-Chatrian - [Romans Nationaux 3.0] Friend Fritz - 2013.mobi",
		"Romans Nationaux 03 - Friend Fritz", "Chatrian, Erckmann")

	got := otherFormatsOf(titles, "Erckmann-Chatrian", []scanner.MediaFile{epub, pdf, mobi}, members)
	if len(got) != 1 || got[0].Path != mobi.Path {
		t.Fatalf("joined %v, want the MOBI", got)
	}

	second := packEbook(here, "Erckmann-Chatrian - Friend Fritz.epub", "Friend Fritz", "Erckmann-Chatrian")
	if got := otherFormatsOf(titles, "Erckmann-Chatrian", []scanner.MediaFile{epub, pdf, second}, members); len(got) != 0 {
		t.Errorf("joined %v, a second EPUB beside the EPUB", got)
	}
	nemesis := packEbook(here, "Erckmann-Chatrian - [Romans Nationaux 5.0] The Plebiscite - 2015.mobi",
		"The Plebiscite", "Chatrian, Erckmann")
	if got := otherFormatsOf(titles, "Erckmann-Chatrian", []scanner.MediaFile{epub, pdf, nemesis}, members); len(got) != 0 {
		t.Errorf("joined %v, another book", got)
	}
	again := packEbook(here, "Friend Fritz.mobi", "Friend Fritz", "Erckmann-Chatrian")
	if got := otherFormatsOf(titles, "Erckmann-Chatrian", []scanner.MediaFile{epub, pdf, mobi, again}, members); len(got) != 0 {
		t.Errorf("joined %v, one of two different MOBIs", got)
	}
}

// A large pack, unpacked whole into Arthur Conan Doyle/The Parasite: calibre
// names with the author at both ends, and "Title - Author" names. Each is
// carried to its own book's folder when its metadata bears the reading out.
func TestAPacksNamesAreReadBothWaysRound(t *testing.T) {
	const here = "/books/Arthur Conan Doyle/The Parasite"
	files := []scanner.MediaFile{
		packEbook(here, "Doyle, Arthur Conan - Sherlock Holmes 06 - The Parasite.mobi", "The Parasite", "Arthur Conan Doyle"),
		packEbook(here, "Montgomery, L. M. - Anne of Green Gables 05 - Anne of the Island - Montgomery, L. M..epub", "Anne of the Island", "L. M. Montgomery"),
		packEbook(here, "Varney the Vampire - Mary Lamb.mobi", "Varney the Vampire", "Mary Lamb"),
		packEbook(here, "Doyle, Arthur Conan - Sherlock Holmes 07 - The Lost Special - Doyle, Arthur Conan.epub", "The Lost Special", "Doyle, Arthur Conan"),
	}
	got := map[string]string{}
	for _, c := range strangersHere("/books", here, files, "Arthur Conan Doyle") {
		got[filepath.Base(c.Path)] = filepath.Dir(c.To)
	}
	want := map[string]string{
		filepath.Base(files[1].Path): "/books/L. M. Montgomery/Anne of the Island",
		filepath.Base(files[2].Path): "/books/Mary Lamb/Varney the Vampire",
		filepath.Base(files[3].Path): "/books/Arthur Conan Doyle/The Lost Special",
	}
	if len(got) != len(want) {
		t.Errorf("carried %v, want %v", got, want)
	}
	for name, dir := range want {
		if got[name] != dir {
			t.Errorf("%s went to %q, want %q", name, got[name], dir)
		}
	}
}

// Falsifiers: either way round, the metadata must bear the
// reading out. A swap that "fixed" every two-part name would carry these.
func TestATitleFirstNameTheMetadataDoesNotBearOutStays(t *testing.T) {
	const here = "/books/Arthur Conan Doyle/The Parasite"
	own := packEbook(here, "Doyle, Arthur Conan - Sherlock Holmes 06 - The Parasite.mobi", "The Parasite", "Arthur Conan Doyle")
	for _, c := range []struct {
		name string
		f    scanner.MediaFile
	}{
		{"the metadata credits somebody else",
			packEbook(here, "Varney the Vampire - Mary Lamb.mobi", "Varney the Vampire", "Somebody Else")},
		{"the metadata states another title",
			packEbook(here, "Varney the Vampire - Mary Lamb.mobi", "The Vampyre", "Mary Lamb")},
		{"the metadata credits nobody",
			packEbook(here, "Varney the Vampire - Mary Lamb.mobi", "Varney the Vampire")},
		{"the series stands where the title should",
			packEbook(here, "Dunsany, Lord - Pegana 02 - Dunsany, Lord.epub", "Time and the Gods", "Lord Dunsany")},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := strangersHere("/books", here, []scanner.MediaFile{own, c.f}, "Arthur Conan Doyle"); len(got) != 0 {
				t.Errorf("carried %+v", got)
			}
		})
	}
}

// A folder of many authors' ebooks: thousands of files, nearly every epub
// stating its title as "Author - Title", and the MOBIs named with the
// article at the end, a series place in front, "by" between, or cut at forty
// characters. Each shape, as the pack wrote it, goes to its own book's folder.
func TestWhatTheFirstCarryOutLeftIsReadAsThePackWroteIt(t *testing.T) {
	const here = "/books/Arthur Conan Doyle/The Parasite"
	files := []scanner.MediaFile{
		packEbook(here, "Doyle, Arthur Conan - Sherlock Holmes 06 - The Parasite.mobi", "The Parasite", "Arthur Conan Doyle"),
		packEbook(here, "Green, Anna Katharine - The Leavenworth Case - Green, Anna Katharine.epub",
			"Green, Anna Katharine - The Leavenworth Case", "Green, Anna Katharine"),
		packEbook(here, "Montgomery, L. M. - Anne of Green Gables 05 - Anne of the Island - Montgomery, L. M..epub",
			"Montgomery, L. M. - Anne of Green Gables 05 - Anne of the Island", "Montgomery, L. M."),
		packEbook(here, "Great God Pan, The - Arthur Machen.mobi", "The Great God Pan", "Arthur Machen"),
		packEbook(here, "3 - Uncle Silas - Sheridan Le Fanu.mobi", "Uncle Silas", "Sheridan Le Fanu"),
		packEbook(here, "Jude the Obscure by Thomas Hardy.epub", "Jude the Obscure", "Thomas Hardy"),
		packEbook(here, "A Connecticut Yankee in King Arthur's Co - Mark Twain.mobi",
			"A Connecticut Yankee in King Arthur's Court", "Mark Twain"),
	}
	got := map[string]string{}
	for _, c := range strangersHere("/books", here, files, "Arthur Conan Doyle") {
		got[filepath.Base(c.Path)] = filepath.Dir(c.To)
	}
	want := map[string]string{
		filepath.Base(files[1].Path): "/books/Anna Katharine Green/The Leavenworth Case",
		filepath.Base(files[2].Path): "/books/L. M. Montgomery/Anne of the Island",
		filepath.Base(files[3].Path): "/books/Arthur Machen/The Great God Pan",
		filepath.Base(files[4].Path): "/books/Sheridan Le Fanu/Uncle Silas",
		filepath.Base(files[5].Path): "/books/Thomas Hardy/Jude the Obscure",
		filepath.Base(files[6].Path): "/books/Mark Twain/A Connecticut Yankee in King Arthur's Court",
	}
	if len(got) != len(want) {
		t.Errorf("carried %v, want %v", got, want)
	}
	for name, dir := range want {
		if got[name] != dir {
			t.Errorf("%s went to %q, want %q", name, got[name], dir)
		}
	}
}

// Falsifiers for each of those readings: "strip whatever leads",
// "any prefix will do" or "trust the by" would carry these.
func TestAPackReadingTheMetadataDoesNotBearOutStays(t *testing.T) {
	const here = "/books/Arthur Conan Doyle/The Parasite"
	own := packEbook(here, "Doyle, Arthur Conan - Sherlock Holmes 06 - The Parasite.mobi", "The Parasite", "Arthur Conan Doyle")
	for _, c := range []struct {
		name string
		f    scanner.MediaFile
	}{
		{"the stated title leads with somebody the metadata does not credit",
			packEbook(here, "Green, Anna Katharine - The Leavenworth Case - Green, Anna Katharine.epub",
				"Wells, Carolyn - The Leavenworth Case", "Green, Anna Katharine")},
		{"a short name is not cut, it is another book",
			packEbook(here, "Dracula - Bram Stoker.mobi", "Dracula's Guest", "Bram Stoker")},
		{"the metadata does not go on from where the name was cut",
			packEbook(here, "A Connecticut Yankee in King Arthur's Co - Mark Twain.mobi",
				"The Adventures of Tom Sawyer", "Mark Twain")},
		{"the metadata credits somebody else than the by",
			packEbook(here, "Jude the Obscure by Thomas Hardy.epub", "Jude the Obscure", "Somebody Else")},
		{"an article put back does not make another title this one",
			packEbook(here, "Great God Pan, The - Arthur Machen.mobi", "The Hill of Dreams", "Arthur Machen")},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := strangersHere("/books", here, []scanner.MediaFile{own, c.f}, "Arthur Conan Doyle"); len(got) != 0 {
				t.Errorf("carried %+v", got)
			}
		})
	}
}

func ebook(path, title string) scanner.MediaFile {
	f := scanner.MediaFile{Path: path, ContentHash: "hash-" + path}
	f.Tags.Title = title
	return f
}

// A folder holding another book splits into one scan per book over the files
// where they are: the folder's own book from what is left, each other book
// under the folder its name gives it, and a copy of a book already filed in
// its own folder in neither.
func TestAFolderHoldingOtherBooksIsReadBookByBook(t *testing.T) {
	d := scanner.DirectoryScan{Dir: "E. Nesbit/Five Children and It", AbsDir: "/books/E. Nesbit/Five Children and It",
		Ebooks: []scanner.MediaFile{
			ebook("/books/E. Nesbit/Five Children and It/Five Children and It.epub", "Five Children and It"),
			ebook("/books/E. Nesbit/Five Children and It/The Phoenix and the Carpet.epub", "The Phoenix and the Carpet"),
			ebook("/books/E. Nesbit/Five Children and It/The Phoenix and the Carpet.mobi", "The Phoenix and the Carpet"),
			ebook("/books/E. Nesbit/Five Children and It/The Railway Children.epub", "The Railway Children"),
		}}
	phoenix := "/books/E. Nesbit/The Phoenix and the Carpet/"
	books := []OtherBook{
		{Path: d.Ebooks[1].Path, To: phoenix + "The Phoenix and the Carpet.epub"},
		{Path: d.Ebooks[2].Path, To: phoenix + "The Phoenix and the Carpet.mobi"},
	}
	got := booksInPlace(d, "/books", books, []string{d.Ebooks[3].Path})

	if len(got) != 2 {
		t.Fatalf("%d scans, want the folder's own book and one other", len(got))
	}
	if len(got[0].Ebooks) != 1 || got[0].Ebooks[0].Path != d.Ebooks[0].Path || got[0].AbsDir != d.AbsDir {
		t.Errorf("own book = %+v, want only Five Children and It, in its folder", got[0])
	}
	other := got[1]
	if other.Dir != "E. Nesbit/The Phoenix and the Carpet" || other.AbsDir != "/books/E. Nesbit/The Phoenix and the Carpet" {
		t.Errorf("other book named %q at %q, want its own folder's name", other.Dir, other.AbsDir)
	}
	if len(other.Ebooks) != 2 || other.Ebooks[0].Path != d.Ebooks[1].Path || other.Ebooks[1].Path != d.Ebooks[2].Path {
		t.Errorf("other book's files = %+v, want both formats, where they are", other.Ebooks)
	}
}
