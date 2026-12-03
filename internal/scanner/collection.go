package scanner

import (
	"strings"

	"github.com/Fabled-Sword/librarian/internal/grouping"
)

// A COLLECTION IS NOT AN AUTHOR.
//
// The tree's top folder is read as the author: Author/Series/Book is how a
// library is filed, and the folder is the library's own filing, which cannot
// disagree with itself. A collection copied in whole breaks that:
// `Adventure Classics/<era>/<book>` would put every book on the shelf by an
// author called "Adventure Classics", and because the folder outranks a
// sidecar that disagrees with it, even the sidecars naming the real author
// would lose.
//
// A top folder is a collection when its books say so together:
//
//   - their files' ARTIST tags name at least three different people;
//   - none of those people is the folder;
//   - and the catalogue knows no author by the folder's name.
//
// The third is what keeps an author folder an author folder. An audiobook's
// ARTIST is often the narrator, so Jack London's folder can name Morgan Blake,
// Morgan Ash and three more — but London is an author the catalogue knows.
//
// ARTIST, not ALBUM_ARTIST: in such a collection ALBUM_ARTIST is often a
// narrator or the collection's own name, while ARTIST is the author.

// minCollectionPeople is how many different people a top folder's books must
// name before it can be a collection rather than an author.
const minCollectionPeople = 3

// MarkCollections sets CollectionTop on every scan under a top folder that is a
// collection. knownAuthor answers whether the catalogue knows an author by a
// name; nil knows nobody.
func MarkCollections(scans []DirectoryScan, knownAuthor func(name string) bool) {
	byTop := map[string][]int{}
	for i, d := range scans {
		top, rest, ok := strings.Cut(d.Dir, "/")
		if !ok || strings.TrimSpace(rest) == "" {
			continue
		}
		byTop[top] = append(byTop[top], i)
	}
	for top, idx := range byTop {
		people := map[string]bool{}
		folderNamed := false
		for _, i := range idx {
			for _, a := range scans[i].TagAuthors() {
				if grouping.SamePerson(a, top) {
					folderNamed = true
				}
				if k := grouping.NormalizePerson(a); k != "" {
					people[k] = true
				}
			}
		}
		if folderNamed || len(people) < minCollectionPeople {
			continue
		}
		if knownAuthor != nil && knownAuthor(strings.TrimSpace(top)) {
			continue
		}
		for _, i := range idx {
			scans[i].CollectionTop = true
		}
	}
}

// FiledAuthor is the author the tree files this book under, or "" when its top
// folder is a collection and not a person.
func (d DirectoryScan) FiledAuthor() string {
	if d.CollectionTop {
		return ""
	}
	return grouping.FiledAuthor(d.Dir)
}

// CollectionName is the top folder when it is a collection, "" otherwise — so
// a sidecar repeating it as an author can be told it is not one.
func (d DirectoryScan) CollectionName() string {
	if !d.CollectionTop {
		return ""
	}
	top, _, _ := strings.Cut(d.Dir, "/")
	return strings.TrimSpace(top)
}

// TagAuthors is who the book's files name as its author: an ebook's
// dc:creators, an audio file's ARTIST — the one most of its files agree on.
func (d DirectoryScan) TagAuthors() []string {
	count := map[string]int{}
	first := map[string][]string{}
	best, bestN := "", 0
	for _, f := range d.Content() {
		var names []string
		switch {
		case len(f.Tags.Creators) > 0:
			names = f.Tags.Creators
		case strings.TrimSpace(f.Tags.Artist) != "":
			names = grouping.SplitPeople([]string{f.Tags.Artist})
		default:
			continue
		}
		key := strings.ToLower(strings.Join(names, "|"))
		count[key]++
		if _, ok := first[key]; !ok {
			first[key] = names
		}
		if count[key] > bestN {
			best, bestN = key, count[key]
		}
	}
	if bestN == 0 {
		return nil
	}
	var out []string
	for _, n := range first[best] {
		if n = strings.TrimSpace(n); n != "" {
			out = append(out, n)
		}
	}
	return out
}
