// Package filing names the standard place a book belongs, as a path:
//
//	<Author>/<Title>
//
// Librarian moves nothing there. A book read in another book's folder is
// catalogued under this name (ingest), and CommonDir finds the folder a
// book's files share.
//
// The name is pure: no database, no disk, no configuration, so it is tested
// against the awkward names real libraries hold. There is no series level:
// most EPUBs state no series at all, and series lives in the catalogue.
package filing

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/Fabled-Sword/librarian/internal/grouping"
)

// Book is what the standard needs to know, and nothing else.
//
// The fields are the CATALOGUE's values — not what the folder currently says.
// That direction is the whole design: filing from a name read off the disk
// would write a bad folder name back out as the standard and then publish a
// sidecar vouching for it. The caller is responsible for having checked
// provenance; this function cannot, because it cannot see the database.
type Book struct {
	// Author is the first credited author, in the catalogue's spelling.
	// Co-authors are a catalogue relationship, never a second folder.
	Author string
	Title  string
	// Year is written into the folder only when Disambiguate is set. A year
	// on every folder would be one more thing to parse back out, and would
	// make the path churn the day a provider corrects a publication date.
	Year int
	// Disambiguate says this author has two DIFFERENT books of this title, so
	// the title alone does not name a folder.
	//
	// It is the caller's to decide because it is a fact about the whole
	// catalogue rather than about this book — a pure function looking at one
	// book cannot know it, and guessing would give one of the two books a year
	// and not the other.
	Disambiguate bool

	// Marker is what this edition IS — "Dramatized Adaptation",
	// "GraphicAudio" — and Distinguish says the work has another edition in
	// this library, so the folder has to say which one this is.
	//
	// GUARDED, exactly as Year is, and for a sharper reason. Few editions carry
	// a marker, and most of those are "First
	// Electronic Edition", "Limited Edition" or "Deluxe Hardcover" — nothing a
	// folder name is better for holding. Writing them unconditionally would
	// put back the decoration the standard had just finished taking out:
	// `The Mucker (First Electronic Edition)` became `The Mucker`, and that was
	// the improvement, not the loss.
	//
	// So the marker earns its place only when there is a sibling to tell
	// apart. The cost is that this folder's name depends on what else is on
	// the shelf: a book filed as `Five Weeks in a Balloon` needs renaming the day its
	// dramatized sibling arrives. That is correct — the name was unambiguous
	// until it wasn't — and it is why Survey reports a rename rather than
	// discovering one mid-apply.
	Marker      string
	Distinguish bool
}

// The refusals. StandardPath is TOTAL: every book gets a path or one of these,
// never a guess.
var (
	// ErrNoAuthor — nothing to name the top level after. Filing under
	// "Unknown" would gather unrelated books into one folder that then looks
	// like an author, which is worse than leaving them where they are.
	ErrNoAuthor = errors.New("filing: the catalogue has no author for this book")
	// ErrNoTitle — the title is empty, or is entirely characters a filesystem
	// cannot hold. A book titled "///" is a real possibility on a shelf whose
	// metadata came from file tags.
	ErrNoTitle = errors.New("filing: the catalogue has no usable title for this book")
	// ErrNoRoot — a relative or empty root. The caller passes a library's root
	// folder; anything else would produce a path relative to the working
	// directory of whatever process is running.
	ErrNoRoot = errors.New("filing: the library root must be an absolute path")
)

// maxSegment bounds one path component, in BYTES.
//
// NAME_MAX is 255 bytes on ext4 and on a typical NFS export —
// bytes, not runes, so a title in a non-Latin script hits it sooner than its
// length suggests. The budget here is smaller than 255 on purpose: the title
// segment is reused as the FILE name, which then carries a part suffix and an
// extension (" - Part 01.m4b" is 14 more bytes). A title that fits the
// directory and not the file inside it would be a book that cannot be filed
// for a reason nobody could see by looking at the folder.
const maxSegment = 200

// StandardPath is the directory this book belongs in.
//
// root is the library's root folder; the returned path is always under it.
func StandardPath(root string, b Book) (string, error) {
	if !filepath.IsAbs(root) {
		return "", ErrNoRoot
	}
	author := Segment(grouping.PersonDisplay(b.Author), maxSegment)
	if author == "" {
		return "", ErrNoAuthor
	}
	title := Segment(b.Title, maxSegment)
	if title == "" {
		return "", ErrNoTitle
	}
	if b.Disambiguate && b.Year > 0 {
		// Re-cleaned rather than concatenated, so a title truncated to the
		// byte budget does not push the year past it.
		title = Segment(fmt.Sprintf("%s (%d)", trimTo(title, maxSegment-7), b.Year), maxSegment)
	}
	if b.Distinguish {
		if marker := Segment(b.Marker, maxSegment/2); marker != "" {
			// Same re-clean as the year above, and the same reason: the budget
			// is the whole segment's, so the title yields to fit the marker
			// rather than the marker being cut off the end.
			title = Segment(
				fmt.Sprintf("%s (%s)", trimTo(title, maxSegment-len(marker)-3), marker),
				maxSegment)
		}
	}
	return filepath.Join(root, author, title), nil
}

// Segment keeps one path component to what every filesystem in the chain
// tolerates, bounded to limit BYTES.
//
// This is the repository's single cleaner for a name that is about to become a
// directory or a file. A path separator is the character that matters —
// a name containing a slash would invent a directory level, and one containing
// ".." would climb out of the library root entirely.
//
// Truncation prefers the last space inside the budget, so a long title loses
// whole words rather than ending mid-word. Nothing is appended to mark it: an
// ellipsis would be a character that is not in the title, and the sidecar
// carries the full string anyway.
func Segment(s string, limit int) string {
	// A COLON BECOMES " - " BEFORE ANYTHING ELSE. It is legal here and illegal
	// on Windows, which means illegal on an SMB share — and a media library on
	// NFS is very often re-exported to a desktop or a TV. The folders would be
	// created happily on this side and the breakage would appear somewhere
	// else, as files that cannot be copied.
	//
	// " - " rather than dropping it, because the colon is carrying the only
	// separation the name has: "Zenda - Sophy" reads, "Zenda Sophy" is what
	// the operator had already typed by hand and a worse name than either.
	s = strings.ReplaceAll(s, ": ", " - ")

	var b strings.Builder
	var lastSpace bool
	for _, r := range strings.TrimSpace(s) {
		switch {
		case r == '/', r == '\\', r == 0:
			continue
		case r < 32:
			continue
		// The rest of the characters Windows refuses. A colon that was not
		// followed by a space falls through to here rather than to the
		// replacement above, and a lone "-" in its place still reads.
		case r == ':':
			b.WriteRune('-')
			lastSpace = false
			continue
		case r == '?', r == '*', r == '"', r == '<', r == '>', r == '|':
			continue
		case r == ' ':
			// Collapsed rather than kept, so a name that lost characters does
			// not end up with a run of spaces where they were.
			if !lastSpace && b.Len() > 0 {
				b.WriteString(" ")
			}
			lastSpace = true
			continue
		default:
			b.WriteRune(r)
			lastSpace = false
		}
		// Deliberately OVERSHOOTS the budget before stopping, so trimTo below
		// has a word boundary to find. Stopping exactly at limit would cut
		// mid-word every time and the word-boundary logic would never run.
		if b.Len() >= limit+wordSlack {
			break
		}
	}
	out := trimTo(strings.TrimSpace(b.String()), limit)
	// A leading dot hides the folder from an ordinary listing, and "." or ".."
	// are not names at all.
	//
	// A TRAILING dot is left alone. It is legal on every filesystem in this
	// chain, and trimming it damages real names: "Burroughs, Jr." and a title
	// ending "Etc." are both things a library can hold, and neither is
	// improved by silently losing its last character.
	out = strings.TrimLeft(out, ".")
	return strings.TrimRight(strings.TrimSpace(out), " ")
}

// wordSlack is how far past the budget Segment reads before cutting, so a long
// name can lose a whole word rather than half of one.
const wordSlack = 16

// trimTo cuts a string to limit bytes, at the last space if there is one in
// the final quarter, and never inside a rune.
func trimTo(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	cut := limit
	for cut > 0 && !utf8Start(s[cut]) {
		cut--
	}
	if i := strings.LastIndexByte(s[:cut], ' '); i > limit*3/4 {
		cut = i
	}
	return strings.TrimRight(s[:cut], " ")
}

// utf8Start reports whether b begins a rune rather than continuing one.
func utf8Start(b byte) bool { return b&0xC0 != 0x80 }

// CommonDir is the longest directory prefix every path shares, compared by
// SEGMENT.
//
// Segments, not bytes: a byte-wise prefix of "/books/The Monster Men" and
// "/books/Monstermenvol2" is "/books/The Monster Men", which is a directory neither file
// is in. Returns "" when the paths share nothing but the root.
//
// Two callers, one derivation. internal/enrich takes the folder a
// book sits in to re-derive its title from the leaf; the filer takes
// the same folder to decide what to MOVE. If those two ever disagreed about
// where a book lives, a rename would be computed against one folder and applied
// to another.
func CommonDir(dirs []string) string {
	if len(dirs) == 0 {
		return ""
	}
	shared := strings.Split(strings.TrimSuffix(dirs[0], "/"), "/")
	for _, d := range dirs[1:] {
		parts := strings.Split(strings.TrimSuffix(d, "/"), "/")
		if len(parts) < len(shared) {
			shared = shared[:len(parts)]
		}
		for i := range shared {
			if parts[i] != shared[i] {
				shared = shared[:i]
				break
			}
		}
	}
	// A single leading empty segment is all that is left of "/" — not a folder.
	if len(shared) < 2 {
		return ""
	}
	return strings.Join(shared, "/")
}
