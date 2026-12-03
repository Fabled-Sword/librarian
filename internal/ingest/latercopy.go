package ingest

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/grouping"
	"github.com/Fabled-Sword/librarian/internal/scanner"
)

// A SECOND COPY OF A BOOK, BESIDE IT, IN A FORMAT IT ALREADY HOLDS.
//
// `Middlemarch - George Eliot.mobi` (1.6 MB) sat beside the filed
// `Middlemarch.mobi` (2.7 MB): two printings of one book in one format, both
// naming George Eliot and ISBN 9780000000125 in their own metadata. Different
// bytes, so not a spare of the same file; the same extension, so
// not another format joinOtherFormats adds. It sat under "1 file(s) appeared
// beside an already-decided book", a card with nothing to press.
//
// The rule answers it in the catalogue: one copy per book per format. The file
// the book already holds is the first; the one beside it is the later, kept
// out of the book and left on disk, listed in Settings → Maintenance among the
// files no book holds.
//
// ONLY ON THE COPY'S OWN EVIDENCE, the duplicate rule's own test: two copies
// are distinct editions when what they say of themselves differs. So the later
// copy is told apart only when its metadata names the book's title and the folder's
// author (provenBook) AND an ISBN the kept copy's own metadata also names. A
// copy naming no ISBN, or another one, may be another edition, and stays on
// the card for a person.

// LaterCopy is a second copy of a book beside it, kept out of the book.
type LaterCopy struct {
	MediaFileID pgtype.UUID
	ContentHash string
	// Path is the later copy; Keep is the book's own copy, and Root the
	// library folder both are in.
	Path, Keep, Root string
}

// laterCopiesOf is the files beside a book that are a later copy of it in a
// format it already holds: one payload of that extension here, not the
// book's, proven the book by name and metadata, and sharing an ISBN with the
// book's own file of that extension.
func laterCopiesOf(titles []string, folderAuthor string, files []scanner.MediaFile, members map[string]bool) []LaterCopy {
	want := map[string]bool{}
	for _, t := range titles {
		if k := grouping.NormalizeTitle(t); k != "" {
			want[k] = true
		}
	}
	held := map[string]scanner.MediaFile{}
	beside := map[string]map[string]scanner.MediaFile{}
	for _, f := range files {
		if f.ContentHash == "" {
			continue
		}
		ext := strings.ToLower(filepath.Ext(f.Path))
		if members[f.ContentHash] {
			// The book's own copy of this format, the first by path when it
			// holds two, so the answer is the same on every scan.
			if k, ok := held[ext]; !ok || f.Path < k.Path {
				held[ext] = f
			}
			continue
		}
		if beside[ext] == nil {
			beside[ext] = map[string]scanner.MediaFile{}
		}
		beside[ext][f.ContentHash] = f
	}
	var out []LaterCopy
	for ext, payloads := range beside {
		keep, ok := held[ext]
		if !ok || len(payloads) != 1 {
			continue
		}
		for _, f := range payloads {
			_, t, proven := provenBook(f, folderAuthor)
			if !proven || !want[grouping.NormalizeTitle(t)] || !shareISBN(f, keep) {
				continue
			}
			out = append(out, LaterCopy{ContentHash: f.ContentHash, Path: f.Path, Keep: keep.Path})
		}
	}
	slices.SortFunc(out, func(a, b LaterCopy) int { return strings.Compare(a.Path, b.Path) })
	return out
}

// shareISBN says whether two files' own metadata name one ISBN between them.
func shareISBN(a, b scanner.MediaFile) bool {
	for _, x := range a.Tags.ISBNs {
		if x != "" && slices.Contains(b.Tags.ISBNs, x) {
			return true
		}
	}
	return false
}

// withoutLaterCopies is a folder's files and payloads with its later copies
// taken out, so nothing below adds one to the book — a full scan's re-decide
// would — or counts it as an arrival nobody has answered.
func withoutLaterCopies(files []scanner.MediaFile, byHash map[string]pgtype.UUID, later []LaterCopy) ([]scanner.MediaFile, map[string]pgtype.UUID) {
	if len(later) == 0 {
		return files, byHash
	}
	gone := map[string]bool{}
	for _, c := range later {
		gone[c.ContentHash] = true
	}
	kept := maps.Clone(byHash)
	for h := range gone {
		delete(kept, h)
	}
	return slices.DeleteFunc(slices.Clone(files), func(f scanner.MediaFile) bool { return gone[f.ContentHash] }), kept
}

// errNoRoot refuses a later copy whose library folder could not be told.
var errNoRoot = errors.New("the library folder could not be told")

// laterCopiesHere is laterCopiesOf for one decided ebook folder, with the
// payload ids and the library folder the removal needs.
func laterCopiesHere(d scanner.DirectoryScan, known *knownGrouping, files []scanner.MediaFile, byHash map[string]pgtype.UUID) ([]LaterCopy, error) {
	folderTitle, _ := titleFor(d)
	found := laterCopiesOf([]string{known.Title, folderTitle}, firstAuthor(d), files, known.members)
	if len(found) == 0 {
		return nil, nil
	}
	root := libraryRoot(d)
	if root == "" {
		return nil, fmt.Errorf("%s: %w", d.Dir, errNoRoot)
	}
	out := found[:0]
	for _, c := range found {
		id, ok := byHash[c.ContentHash]
		if !ok {
			continue
		}
		c.MediaFileID, c.Root = id, root
		out = append(out, c)
	}
	return out, nil
}
