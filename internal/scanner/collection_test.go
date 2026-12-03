package scanner

import (
	"reflect"
	"testing"
)

func book(dir string, artists ...string) DirectoryScan {
	d := DirectoryScan{Dir: dir}
	for _, a := range artists {
		d.Audio = append(d.Audio, MediaFile{Tags: Tags{Artist: a}})
	}
	return d
}

// `Adventure Classics/<era>/<book>` is a collection of several
// authors' books, not a book by "Adventure Classics".
func TestACollectionFolderIsNotAnAuthor(t *testing.T) {
	const top = "Adventure Classics"
	scans := []DirectoryScan{
		book(top+"/4 Second Empire Era/26 - The Fortune of the Rougons", "Mary E. Braddon-Maxwell", "Mary E. Braddon-Maxwell"),
		book(top+"/2 Restoration Era/20 - The Sea Hawk", "Rafael Sabatini"),
		book(top+"/4 Second Empire Era/20 - The Snare", "Anthony Hope"),
		book("Jack London/The Call of the Wild", "Morgan Blake"),
	}
	MarkCollections(scans, func(string) bool { return false })
	for _, d := range scans[:3] {
		if !d.CollectionTop || d.FiledAuthor() != "" || d.CollectionName() != top {
			t.Errorf("%s: collection=%v filed=%q", d.Dir, d.CollectionTop, d.FiledAuthor())
		}
	}
	if got := scans[0].TagAuthors(); !reflect.DeepEqual(got, []string{"Mary E. Braddon-Maxwell"}) {
		t.Errorf("tag authors = %q", got)
	}
	if scans[3].CollectionTop || scans[3].FiledAuthor() != "Jack London" {
		t.Error("one book's folder was taken for a collection")
	}
}

// An author folder whose ARTIST tags are all narrators is still the author's,
// when the catalogue knows them.
func TestAnAuthorTheCatalogueKnowsIsNotACollection(t *testing.T) {
	scans := []DirectoryScan{
		book("Jack London/The Call of the Wild", "Morgan Blake"),
		book("Jack London/The Sea-Wolf", "Morgan Blake"),
		book("Jack London/The Iron Heel", "Mary E. Wilkins"),
		book("Jack London/Burning Daylight", "Morgan Ash"),
	}
	MarkCollections(scans, func(name string) bool { return name == "Jack London" })
	for _, d := range scans {
		if d.CollectionTop {
			t.Errorf("%s was read as a collection", d.Dir)
		}
	}
}

// A folder its books' own tags name is an author, whatever else they say.
func TestAFolderItsBooksNameIsAnAuthor(t *testing.T) {
	scans := []DirectoryScan{
		book("Edgar Rice Burroughs/The Monster Men", "Edgar Rice Burroughs"),
		book("Edgar Rice Burroughs/The Outlaw of Torn", "Blair Fox"),
		book("Edgar Rice Burroughs/Barsoom", "Jamie Reed"),
		book("Edgar Rice Burroughs/The Land That Time Forgot", "Suzy Jackson"),
	}
	MarkCollections(scans, nil)
	if scans[0].CollectionTop {
		t.Error("an author's folder was read as a collection")
	}
}
