package editions

import (
	"context"
	"fmt"
	"os"
	"sort"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/dupes"
	"github.com/Fabled-Sword/librarian/internal/grouping"
)

// ONE BOOK HELD TWICE IN ONE FORMAT.
//
// Every pair of a library's editions that internal/dupes judges the same book
// twice is a finding for Settings → Maintenance. Nothing is removed: the
// files belong to whatever program filed them, and which copy to keep is the
// owner's to decide in that program. The judgement says which copy a person
// would usually keep, so the finding can lead with it.

// Twice is one book a library holds in two editions of one format.
type Twice struct {
	// Keep is the copy usually kept: the one catalogued first, unless only
	// the other names its edition from its own ISBN or ASIN. Other is the
	// copy beside it. For an Unsure pair neither is called the keeper, and
	// Keep is the copy catalogued first.
	Keep, Other pgtype.UUID
	Title       string
	// Why is dupes' reason for the verdict, as a sentence.
	Why string
	// Unsure is a pair the metadata cannot confirm is one book: the same
	// title, but nothing the two copies say of themselves settles it.
	Unsure bool
}

// Pass is what SettleCopiesWithin did.
type Pass struct {
	// Settled is books now playing one of their two copies.
	Settled int
	// Left is books whose copies the rule could not tell apart, or whose copy
	// that would play is not on disk.
	Left int
}

// HeldTwice is every book one library holds twice in one format, the copy
// usually kept first. It reads the catalogue and changes nothing.
func HeldTwice(ctx context.Context, q *dbq.Queries, libraryID pgtype.UUID) ([]Twice, error) {
	rows, err := q.ListShelfCopies(ctx, libraryID)
	if err != nil {
		return nil, fmt.Errorf("list the shelf: %w", err)
	}
	copies := make([]dupes.Copy, len(rows))
	ids := make(map[string]pgtype.UUID, len(rows))
	for i, r := range rows {
		id := db.UUIDString(r.EditionID)
		ids[id] = r.EditionID
		copies[i] = dupes.Copy{
			EditionID: id, Format: r.Format, LibraryID: db.UUIDString(r.LibraryID),
			HardcoverBook: r.HardcoverBook, HardcoverEdition: r.HardcoverEdition, How: r.How,
			Title: r.Title, Authors: r.Authors, Marker: r.Marker,
			Catalogued: r.CreatedAt.Time, HandEdited: r.HandEdited, PartCount: int(r.PartCount),
			Containers: r.Containers,
		}
	}
	var out []Twice
	for _, pair := range Pairs(copies) {
		d := dupes.Judge(copies[pair[0]], copies[pair[1]])
		switch d.Verdict {
		case dupes.Distinct:
			continue
		case dupes.LeaveBoth:
			a, b := copies[pair[0]], copies[pair[1]]
			out = append(out, Twice{Keep: ids[a.EditionID], Other: ids[b.EditionID], Title: a.Title, Why: d.Why, Unsure: true})
		default:
			out = append(out, Twice{Keep: ids[d.Keep.EditionID], Other: ids[d.Spare.EditionID], Title: d.Keep.Title, Why: d.Why})
		}
	}
	return out, nil
}

// Pairs is every two copies worth judging: the same Hardcover book, or the
// same normalised title. Earlier copies first, so the copy that stays in one
// pair is never the one a later pair drops.
func Pairs(copies []dupes.Copy) [][2]int {
	buckets := map[string][]int{}
	for i, c := range copies {
		if c.HardcoverBook != 0 {
			k := fmt.Sprintf("hc:%s:%d", c.Format, c.HardcoverBook)
			buckets[k] = append(buckets[k], i)
		}
		if t := grouping.NormalizeTitle(c.Title); t != "" {
			k := "title:" + c.Format + ":" + t
			buckets[k] = append(buckets[k], i)
		}
	}
	seen := map[[2]int]bool{}
	var out [][2]int
	for _, group := range buckets {
		for x := 0; x < len(group); x++ {
			for y := x + 1; y < len(group); y++ {
				i, j := group[x], group[y]
				if dupes.Earlier(copies[j], copies[i]) {
					i, j = j, i
				}
				k := [2]int{i, j}
				if !seen[k] {
					seen[k] = true
					out = append(out, k)
				}
			}
		}
	}
	// Stable across runs: by the earlier copy, then the later.
	sort.Slice(out, func(x, y int) bool {
		if out[x][0] != out[y][0] {
			return dupes.Earlier(copies[out[x][0]], copies[out[y][0]])
		}
		return dupes.Earlier(copies[out[x][1]], copies[out[y][1]])
	})
	return out
}

// missingPath is the first of these paths that is not a readable regular file,
// or "" when every one is.
func missingPath(files [][]string) string {
	for _, paths := range files {
		for _, p := range paths {
			info, err := os.Stat(p)
			if err != nil || !info.Mode().IsRegular() {
				return p
			}
			fh, err := os.Open(p)
			if err != nil {
				return p
			}
			_ = fh.Close()
		}
	}
	return ""
}
