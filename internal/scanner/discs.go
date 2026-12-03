package scanner

import (
	"fmt"
	"path/filepath"
	"sort"

	"github.com/Fabled-Sword/librarian/internal/grouping"
)

// foldDiscs makes a book ripped disc by disc into ONE book.
//
//	Lewis Carroll - A Tangled Tale [FLAC]/   <- the book
//	    A Tangled Tale [CD1]/…flac
//	    …
//	    A Tangled Tale [CD5]/…flac
//	    Scans/Book_Front.jpg
//
// Read a folder at a time, that is five books called CD1 to CD5. So the disc
// folders are folded into their parent here, before anything groups them: the
// parent becomes the book, its content is every disc's audio, and the
// grouping engine orders it by path, where "[CD2]" comes before "[CD10]".
//
// Folded only when the parent holds no book file of its own. A parent with
// audio beside disc folders is not a disc set; nothing says which is the book,
// and each is left to stand as it was found. Two folders claiming the same
// disc are two copies, not one book, and are left alone too.
//
// The parent's image-only subfolders (Scans/, Artwork/) are folded in with
// the discs: their jackets are this book's, and on their own they are a
// folder with no book that nothing would ever read.
//
// Never into the library root: a disc folder sitting directly in the root has
// no parent book to belong to.
func foldDiscs(byDir map[string]*DirectoryScan, root string) {
	type disc struct {
		n  int
		ds *DirectoryScan
	}
	byParent := map[string][]disc{}
	for dir, ds := range byDir {
		if len(ds.Audio) == 0 {
			continue
		}
		parent := filepath.Dir(dir)
		// A disc, or a bare part: `The Beasts of Tarzan/Part 1`.
		n, ok := grouping.StretchOfFolder(filepath.Base(dir), filepath.Base(parent))
		if !ok {
			continue
		}
		if filepath.Clean(parent) == filepath.Clean(root) {
			continue
		}
		byParent[parent] = append(byParent[parent], disc{n, ds})
	}

	for parent, discs := range byParent {
		if p, ok := byDir[parent]; ok && (len(p.Audio) > 0 || len(p.Ebooks) > 0) {
			continue
		}
		seen := map[int]bool{}
		distinct := true
		for _, d := range discs {
			if seen[d.n] {
				distinct = false
				break
			}
			seen[d.n] = true
		}
		if !distinct {
			continue
		}
		sort.Slice(discs, func(i, j int) bool { return discs[i].n < discs[j].n })

		book := ensureDir(byDir, root, parent)
		book.Discs = true
		for _, d := range discs {
			leaf := filepath.Base(d.ds.AbsDir)
			book.Audio = append(book.Audio, d.ds.Audio...)
			book.Images = append(book.Images, d.ds.Images...)
			book.PackageFiles = append(book.PackageFiles, d.ds.PackageFiles...)
			book.CueSheets = append(book.CueSheets, d.ds.CueSheets...)
			for _, o := range d.ds.OtherFiles {
				book.OtherFiles = append(book.OtherFiles, filepath.Join(leaf, o))
			}
			for _, w := range d.ds.Warnings {
				book.Warnings = append(book.Warnings, fmt.Sprintf("%s: %s", leaf, w))
			}
			// A sidecar on a disc describes the book, and is the book's when
			// the parent has none of its own.
			if book.Sidecar == nil && d.ds.Sidecar != nil {
				book.Sidecar = d.ds.Sidecar
			}
			delete(byDir, d.ds.AbsDir)
		}

		// The discs' siblings that hold only pictures.
		for dir, ds := range byDir {
			if dir == parent || filepath.Dir(dir) != parent {
				continue
			}
			if len(ds.Audio) > 0 || len(ds.Ebooks) > 0 || ds.Sidecar != nil || len(ds.PackageFiles) > 0 {
				continue
			}
			book.Images = append(book.Images, ds.Images...)
			delete(byDir, dir)
		}
	}
}
