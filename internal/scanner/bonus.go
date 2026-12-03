package scanner

import (
	"fmt"
	"path/filepath"
	"regexp"
)

// A BONUS FOLDER IS THE BOOK'S, NOT A BOOK.
//
//	The Rectory Umbrella/
//	    Chapter 1 - The Walrus.mp3 …
//	    Supplement/Chapter 3 supplement - Mark's notes.mp3 …
//	    Supplement/Lewis Carroll - outtakes.mp3
//
// Read a folder at a time, that is two books, the second called "Supplement".
// So a folder named only for extra material, sitting beside a book, is folded
// into that book here, its files marked Bonus: filed with the book under the
// bonus role, listed on its page, and never played, timed or grouped as it.
//
// Only beside a book — a parent that holds book files of its own, or became a
// book by folding its discs. A "Bonus" folder anywhere else is left as found.
var bonusFolder = regexp.MustCompile(`(?i)^[\s\[\(]*(?:supplements?|supplementary(?:\s+material)?|bonus(?:\s+(?:material|content|tracks?|features?|discs?))?|extras?|outtakes|companion(?:\s+material)?)[\s\]\)]*$`)

// IsBonusFolder says a folder's name is only a bonus-material word.
func IsBonusFolder(name string) bool {
	return bonusFolder.MatchString(name)
}

func foldBonus(byDir map[string]*DirectoryScan, root string) {
	for dir, ds := range byDir {
		if !IsBonusFolder(filepath.Base(dir)) {
			continue
		}
		parent := filepath.Dir(dir)
		if filepath.Clean(parent) == filepath.Clean(root) {
			continue
		}
		book, ok := byDir[parent]
		if !ok || (len(book.Audio) == 0 && len(book.Ebooks) == 0) {
			continue
		}
		leaf := filepath.Base(dir)
		// Bonus files of the book's own kind join it as bonus members. The
		// other kind — a PDF beside an audiobook — is kept as a file of the
		// book's folder, exactly as it would be sitting in the folder itself.
		for _, m := range ds.Audio {
			if len(book.Audio) == 0 {
				book.OtherFiles = append(book.OtherFiles, filepath.Join(leaf, filepath.Base(m.Path)))
				continue
			}
			m.Bonus = true
			book.Audio = append(book.Audio, m)
		}
		for _, m := range ds.Ebooks {
			if len(book.Ebooks) == 0 {
				book.OtherFiles = append(book.OtherFiles, filepath.Join(leaf, filepath.Base(m.Path)))
				continue
			}
			m.Bonus = true
			book.Ebooks = append(book.Ebooks, m)
		}
		book.Images = append(book.Images, ds.Images...)
		for _, o := range ds.OtherFiles {
			book.OtherFiles = append(book.OtherFiles, filepath.Join(leaf, o))
		}
		for _, w := range ds.Warnings {
			book.Warnings = append(book.Warnings, fmt.Sprintf("%s: %s", leaf, w))
		}
		delete(byDir, dir)
	}
}
