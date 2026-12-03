package scanner

import (
	"os"
	"path/filepath"
	"strings"
)

// Witness is what a content file says about itself: the book it is and who
// wrote it.
type Witness struct {
	// Title is an EPUB's dc:title, or an audio file's album — never an audio
	// file's title tag, which names the track. Empty when the file does not say.
	Title string
	// Authors is every dc:creator of an EPUB, or an audio file's album artist,
	// falling back to its artist.
	Authors []string
}

// Embedded returns what a file says it is.
//
// THE FILE'S OWN WORD, and the only one left once a provider has been adopted.
// Adoption overwrites the catalogue's title and author and keeps no copy of
// what the tags said, so this is the one witness that can tell a misplaced
// file apart from a mis-matched record — `L. M. Montgomery/Anne of Avonlea` holding
// an EPUB whose creator is Edgar Rice Burroughs, against `Alexandre Dumas/Twenty
// Years After` whose EPUB says Alexandre Dumas while the catalogue says
// Lewis Carroll. Both look identical from the database.
//
// The TITLE is read alongside the authors because an author alone cannot tell
// a wrong record from a pen name: a file saying Mark Twain under a record
// saying Samuel Langhorne Clemens is the same book. A file that disagrees
// about the author AND the book is a different book.
//
// A zero Witness with a nil error means the file names nothing, which is the
// ordinary answer for an untagged rip and not a failure. A caller that needs a
// witness treats the two the same way: no witness.
func Embedded(path string) (Witness, error) {
	f, err := os.Open(path)
	if err != nil {
		return Witness{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return Witness{}, err
	}
	t, err := readTags(f, info.Size(), filepath.Ext(path))
	if err != nil {
		return Witness{}, err
	}
	return WitnessOf(filepath.Ext(path), t), nil
}

// titledByItself is the ebook containers whose title field is the book's own
// name, written by whoever made the book: an EPUB's OPF dc:title, and a MOBI
// or AZW3's full name and EXTH 503. Without MOBI and AZW3 here, a The Outlaw of Torn
// MOBI filed as L. M. Montgomery's Rilla of Ingleside would read as having no title at
// all, and so could not say which book it was.
//
// NOT a PDF. Its Title is whatever the software that printed it wrote —
// "Microsoft Word - draft.docx", "untitled" — and reading that as the book
// would card half the PDFs on a shelf as some other book.
var titledByItself = map[string]bool{".epub": true, ".mobi": true, ".azw3": true, ".azw": true}

// WitnessOf is Embedded's reading of tags already in hand — the scanner's own
// MediaFile.Tags — so a caller that has walked a directory need not open every
// file a second time. ext is the file's extension, dot included.
func WitnessOf(ext string, t Tags) Witness {
	// The ALBUM for audio, never its title: an audio file's title tag is the
	// track — "Chapter 01", "Part 3" — and reading it as the book would make
	// every audiobook disagree with its record.
	w := Witness{Title: strings.TrimSpace(t.Album)}
	if titledByItself[strings.ToLower(ext)] {
		w.Title = strings.TrimSpace(t.Title)
	}
	if len(t.Creators) > 0 {
		w.Authors = t.Creators
		return w
	}
	for _, s := range []string{t.AlbumArtist, t.Artist} {
		if s = strings.TrimSpace(s); s != "" {
			w.Authors = []string{s}
			break
		}
	}
	return w
}
