package grouping

import (
	"path"
	"regexp"
	"strconv"
	"strings"
)

// A DISC FOLDER is one CD of a book ripped disc by disc:
//
//	Lewis Carroll - A Tangled Tale [FLAC]/
//	    A Tangled Tale [CD1]/Knots & Answers [CD1].flac
//	    A Tangled Tale [CD2]/…
//
// The book is the PARENT; each disc is one stretch of it. Read one folder at a
// time, that release was catalogued as five books called "CD1" to "CD5", and a
// reader found CD4 and CD5 side by side on their Continue shelf.
//
// Only CD, Disc and Disk, standing at the END of the folder name. "Part" is
// not one of them: `1, part 2 - A Princess of Mars (2 of 3)` is a separately
// published volume. A part folder is read by
// PartOfFolder instead, which needs the parent to be the book it names.
var discFolder = regexp.MustCompile(`(?i)(?:^|[\s\[\(_.-])(?:cd|dis[ck])[\s_.-]*0*(\d{1,3})(?:\s*(?:of|/)\s*\d{1,3})?[\]\)]?\s*$`)

// DiscOfFolder is the disc number a folder's name gives it, when the name is a
// disc folder's.
func DiscOfFolder(name string) (int, bool) {
	m := discFolder.FindStringSubmatch(name)
	if m == nil {
		return 0, false
	}
	n, err := strconv.Atoi(m[1])
	if err != nil || n == 0 {
		return 0, false
	}
	return n, true
}

// partFolder is `Part 3`, `Part 03`, or a title with the part after it:
// `The Monster Men Part 01`.
var partFolder = regexp.MustCompile(`(?i)^(.*?)[\s_.-]*\bpart[\s_.-]*0*(\d{1,3})\s*$`)

// PartOfFolder is the part number a folder's name gives it, when the folder is
// one stretch of the book its PARENT names: `The Beasts of Tarzan/Part 1`…
// `Part 5`, or `The Monster Men GA/The Monster Men Part 01`. Real downloads carry both.
//
// Only when the name says nothing but the part — or repeats the parent's
// title before it. `Barsoom/1, part 2 - A Princess of Mars (2 of 3)` is a
// separately published volume that names its own title after the part, and it
// stays a book of its own; that is why discs were folded long before parts.
func PartOfFolder(name, parent string) (int, bool) {
	m := partFolder.FindStringSubmatch(strings.TrimSpace(name))
	if m == nil {
		return 0, false
	}
	n, err := strconv.Atoi(m[2])
	if err != nil || n == 0 {
		return 0, false
	}
	if head := NormalizeTitle(m[1]); head != "" && !strings.Contains(NormalizeTitle(parent), head) {
		return 0, false
	}
	return n, true
}

// StretchOfFolder is the disc or part number a folder's name gives it within
// the book its parent names.
func StretchOfFolder(name, parent string) (int, bool) {
	if n, ok := DiscOfFolder(name); ok {
		return n, true
	}
	return PartOfFolder(name, parent)
}

// discOf is the disc a file belongs to: its disc tag, and failing that the
// folder it sits in. Zero when neither says.
func discOf(f File) int {
	if n, _ := parseTrack(f.Tags.Disc); n > 0 {
		return n
	}
	dir := path.Dir(f.Path)
	if n, ok := StretchOfFolder(path.Base(dir), path.Base(path.Dir(dir))); ok {
		return n
	}
	return 0
}
