// Package dupes decides when two copies on the shelf are the same book twice.
//
// ONE COPY PER BOOK PER FORMAT is what a library usually wants, and an edition
// exists only when the metadata supports that there actually is one. A pair
// judged the same book twice is listed under Settings → Maintenance, with the
// copy a person would usually keep; nothing is removed, because the files
// belong to the program that filed them.
//
// THE BETTER-MATCHED COPY BEFORE THE FIRST: when only one of the two named its
// Hardcover edition from its own ISBN, ASIN or a person's pick, that one is
// proven to be the book and is the one to keep, whichever came first.
// Otherwise it is the copy catalogued first.
//
// PURE. Nothing here reads the disk or the database: the library pass gathers
// the facts, and the answer is decided in one place where every falsifier can
// be pinned.
package dupes

import (
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Fabled-Sword/librarian/internal/grouping"
)

// Copy is one edition on the shelf, as far as this question needs it.
type Copy struct {
	EditionID string
	Format    string // audiobook | ebook
	LibraryID string

	// The Hardcover answer for this edition (hardcover_links): the book it is,
	// the edition when one was named, and how that was reached. Zero when the
	// edition is not linked.
	HardcoverBook    int32
	HardcoverEdition int32
	How              string // asin | isbn | default | book | person

	// The catalogue's title and every credited author, for a copy Hardcover
	// has not named.
	Title   string
	Authors []string

	// Marker is the edition marker the folder stated (editions.edition_marker):
	// "Dramatized Adaptation", "GraphicAudio".
	Marker string

	// Catalogued is when the edition was created: the first one kept wins.
	Catalogued time.Time

	// HandEdited: a person corrected this edition (edition_hand_edited).
	HandEdited bool

	// PartCount is how many parts the folder says the book is split into
	// (editions.part_count), 0 or 1 for a whole book.
	PartCount int

	// Containers is every container the copy's files are in: epub, mobi,
	// azw3, pdf. Empty when not known.
	Containers []string
}

// Verdict is what to do about a pair.
type Verdict int

const (
	// Distinct: they are not the same book twice. Both stay.
	Distinct Verdict = iota
	// SameBookTwice: the same book twice. Keep is the copy usually kept.
	SameBookTwice
	// LeaveBoth: something says they may differ, or a person has worked on
	// the later one, and the metadata cannot settle it.
	LeaveBoth
)

// Decision is the verdict, which copy to keep and which is the spare when the
// two are one book, and why.
type Decision struct {
	Verdict Verdict
	Keep    Copy
	Spare   Copy
	Why     string
}

// Judge decides what two copies are.
func Judge(a, b Copy) Decision {
	d := Decision{Verdict: Distinct}
	if a.EditionID == b.EditionID || a.Format == "" || a.Format != b.Format || a.LibraryID != b.LibraryID {
		d.Why = "not two copies of one format in one library"
		return d
	}

	// PARTS ARE HALVES, NOT COPIES. `A Princess of Mars (2 of 3)` and
	// `(3 of 3)` are one Hardcover book in one format, and letting either go
	// loses a third of the book. A part is never judged a copy.
	if a.PartCount > 1 || b.PartCount > 1 {
		d.Why = "a part of a book is not a copy of it"
		return d
	}

	same, why := sameBook(a, b)
	if !same {
		d.Why = why
		return d
	}

	// AN EDITION ONLY WHEN THE METADATA SAYS SO. Each copy named its own
	// Hardcover edition from its own evidence — its ISBN, its ASIN, or a
	// person's pick — and they differ. Hardcover's default edition for a book
	// is a guess made for a copy that said nothing, so it proves nothing here.
	if ownEvidence(a) && ownEvidence(b) && a.HardcoverEdition != b.HardcoverEdition {
		d.Why = "the metadata names two different editions"
		return d
	}

	// A DIFFERENCE THE FOLDER CLAIMS AND THE METADATA CANNOT CONFIRM is never
	// called a spare. A GraphicAudio recording with no identifiers is exactly
	// what this must not offer up.
	if marked(a) || marked(b) {
		d.Verdict = LeaveBoth
		d.Why = "a folder names an edition the metadata cannot confirm, so both may be wanted"
		return d
	}

	keep, spare := a, b
	if Earlier(b, a) {
		keep, spare = b, a
	}
	proven := ownEvidence(spare) && !ownEvidence(keep)
	if proven {
		keep, spare = spare, keep
	}
	// ANOTHER FORMAT IS NOT A SECOND COPY: both are kept, to have several
	// formats. An ebook copy holding a MOBI the other lacks is that MOBI's
	// only copy, and letting the whole edition go would take it.
	if extra := formatsOnlyIn(spare, keep); spare.Format == "ebook" && len(extra) > 0 {
		d.Verdict = LeaveBoth
		d.Why = "one copy holds a format the other does not (" + strings.Join(extra, ", ") + "), so both may be wanted"
		return d
	}
	// A PERSON'S WORK ON THE SPARE is not called spare by a rule. They
	// corrected it, so it mattered to them; which copy to keep is theirs.
	if spare.HandEdited {
		d.Verdict = LeaveBoth
		d.Why = "a person corrected the later copy, so which to keep is theirs"
		return d
	}
	d.Verdict = SameBookTwice
	d.Keep, d.Spare = keep, spare
	d.Why = why + ", and nothing says it is another edition: the earlier copy is the one usually kept"
	if proven {
		d.Why = why + ", and only one copy names its edition from its own ISBN or ASIN: that is the one usually kept"
	}
	return d
}

// sameBook: the same Hardcover book, or — when either copy is not linked —
// the same title by one credited author.
func sameBook(a, b Copy) (bool, string) {
	if a.HardcoverBook != 0 && b.HardcoverBook != 0 {
		if a.HardcoverBook == b.HardcoverBook {
			return true, "both are the same Hardcover book"
		}
		return false, "Hardcover names two different books"
	}
	ta, tb := grouping.NormalizeTitle(a.Title), grouping.NormalizeTitle(b.Title)
	if ta == "" || ta != tb {
		return false, "different titles"
	}
	if _, ok := grouping.SharedPerson(a.Authors, b.Authors); ok {
		return true, "the same title by the same author"
	}
	// An unknown author is not an agreement, here as in Reconcile.
	return false, "no author in common"
}

// formatsOnlyIn is every container a holds that b does not.
func formatsOnlyIn(a, b Copy) []string {
	var out []string
	for _, c := range a.Containers {
		if !slices.Contains(b.Containers, c) && !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	return out
}

// ownEvidence: the Hardcover edition came from the copy itself.
func ownEvidence(c Copy) bool {
	if c.HardcoverEdition == 0 {
		return false
	}
	switch c.How {
	case "asin", "isbn", "person":
		return true
	}
	return false
}

// "Edition 2" is this app's own word for a second copy (retired), not
// the metadata's and not the library's, so it claims no difference.
var ownEditionWord = regexp.MustCompile(`(?i)^edition\s+\d+$`)

func marked(c Copy) bool {
	m := strings.TrimSpace(c.Marker)
	return m != "" && !ownEditionWord.MatchString(m)
}

// Earlier says a was catalogued before b, or — at the same instant — sorts
// before it by edition id, so the answer never depends on the order the pair
// was asked in. It is the order "the first copy kept wins" is decided by.
func Earlier(a, b Copy) bool {
	if !a.Catalogued.Equal(b.Catalogued) {
		return a.Catalogued.Before(b.Catalogued)
	}
	return a.EditionID < b.EditionID
}
