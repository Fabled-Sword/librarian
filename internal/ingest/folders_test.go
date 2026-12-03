package ingest

import (
	"context"
	"strings"
	"testing"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/grouping"
	"github.com/Fabled-Sword/librarian/internal/scanner"
)

// A folder holding another book's file, and the folder question that raises.
//
// Five Children and It's folder holds book
// 1 AND a mislabeled copy of book 2, byte-identical to the one file in The
// Phoenix and the Carpet's folder. Every test here stages a folder with its absolute path,
// because that is what the scanner hands the ingester and what the placement
// question is asked about.

const nesbitRoot = "/media/books/E. Nesbit"

func nesbitFolder(folder string, files ...scanner.MediaFile) scanner.DirectoryScan {
	return scanner.DirectoryScan{
		Dir:     "E. Nesbit/" + folder,
		AbsDir:  nesbitRoot + "/" + folder,
		Ebooks:  files,
		Sidecar: &scanner.Sidecar{Title: folder, Authors: []string{"E. Nesbit"}},
	}
}

func nesbitEpub(folder, name, hash string) scanner.MediaFile {
	return scanner.MediaFile{
		Path:        nesbitRoot + "/" + folder + "/" + name,
		RelPath:     "E. Nesbit/" + folder + "/" + name,
		SizeBytes:   1 << 20,
		ContentHash: hash,
	}
}

const (
	fiveChildrenFolder = "Five Children and It"
	phoenixFolder      = "The Phoenix and the Carpet"
)

func fiveChildren() scanner.DirectoryScan {
	return nesbitFolder(fiveChildrenFolder,
		nesbitEpub(fiveChildrenFolder, "Five Children and It.epub", "book1"),
		nesbitEpub(fiveChildrenFolder, "E. Nesbit - Five Children and It.epub", "book2"))
}

func phoenix() scanner.DirectoryScan {
	return nesbitFolder(phoenixFolder,
		nesbitEpub(phoenixFolder, "The Phoenix and the Carpet.epub", "book2"))
}

func scanFolder(t *testing.T, in *Ingester, d scanner.DirectoryScan) Result {
	t.Helper()
	res, err := in.IngestDirectory(context.Background(), d, grouping.Assemble(d.Candidate()))
	if err != nil {
		t.Fatalf("ingest %s: %v", d.Dir, err)
	}
	if res.Skipped {
		t.Fatalf("ingest %s was skipped: %s", d.Dir, res.SkipReason)
	}
	return res
}

// learnGrouping is what the database knows after an ingest: these payloads now
// resolve to that book. Gated on the members existing, as
// TestRescanningAnEbookDoesNotDuplicateIt is, so a test cannot stage a lookup
// the ingest never earned.
func learnGrouping(t *testing.T, q *fakeQ, res Result, hashes ...string) {
	t.Helper()
	if q.existing == nil {
		q.existing = map[string]dbq.BookGrouping{}
	}
	for _, h := range hashes {
		if !isMember(q, res, h) {
			t.Fatalf("%s is not a member of the book the ingest wrote; nothing to learn", h)
		}
		q.existing[h] = dbq.BookGrouping{ID: res.GroupingID, EditionID: res.EditionID, Status: "confirmed"}
	}
}

func isMember(q *fakeQ, res Result, hash string) bool {
	id, ok := q.fileIDs[hash]
	if !ok {
		return false
	}
	for _, m := range q.members {
		if m.GroupingID == res.GroupingID && m.MediaFileID == id {
			return true
		}
	}
	return false
}

func folderAlert(q *fakeQ, res Result) string {
	for i := len(q.alerts) - 1; i >= 0; i-- {
		a := q.alerts[i]
		if a.FieldName == fieldFolders && a.EntityID == res.EditionID {
			return string(a.Detail)
		}
	}
	return ""
}

// THE ORDER THAT BITES. Book 1's folder sorts first and founds a book holding
// both of its files; book 2's folder then finds its one file already in that
// book. A full rescan leaves that book alone: it does not rename it, or put its
// file at ordinal 0 beside book 1's.
func TestAFolderHoldingOneOfABooksFilesDoesNotRewriteIt(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)
	in.Target.Format = "ebook"

	first := scanFolder(t, in, fiveChildren())
	learnGrouping(t, q, first, "book1", "book2")
	members := len(q.members)

	in.Rederive = true
	res := scanFolder(t, in, phoenix())

	if !res.AlreadyKnown {
		t.Fatal("the folder's bytes are catalogued; this is not a first sighting")
	}
	if len(q.rederived) != 0 {
		t.Errorf("re-derived the book from a folder holding one of its two files: %+v", q.rederived)
	}
	for _, w := range q.titleWrites {
		if w.Title == phoenixFolder {
			t.Errorf("renamed book 1 to %q", w.Title)
		}
	}
	if len(q.members) != members {
		t.Errorf("members went from %d to %d; the folder wrote into a book that is not its own",
			members, len(q.members))
	}

	msg := folderAlert(q, first)
	if msg == "" {
		t.Fatalf("no %q alert on the book; the operator is not told why a folder was left out: %+v",
			fieldFolders, q.alerts)
	}
	for _, want := range []string{phoenixFolder, "The Phoenix and the Carpet.epub", nesbitRoot + "/" + fiveChildrenFolder} {
		if !strings.Contains(msg, want) {
			t.Errorf("the alert does not name %q: %s", want, msg)
		}
	}
	// A RETIRED KIND, kept as a guard rather than deleted. "The same bytes are
	// also filed elsewhere" moved to the maintenance report as
	// contents_in_several_folders, because it is a fact about the disk with no
	// answer a person can give — 31 unanswerable cards. This fails if a
	// detector for it ever comes back, which is the only way it can fail now.
	if n := countAlerts(q, "duplicate_content"); n != 0 {
		t.Errorf("%d duplicate_content alert(s): that kind is retired and belongs in the "+
			"maintenance report, not beside the folder alert", n)
	}
}

// THE MIRROR ORDER. Had the copy-only folder sorted first, the folder with a
// book of its own would have been read as that book, and a full rescan would
// have joined book 1's real file into book 2.
func TestAFolderWithABookOfItsOwnIsNotJoinedToTheCopyItHolds(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)
	in.Target.Format = "ebook"

	first := scanFolder(t, in, phoenix())
	learnGrouping(t, q, first, "book2")

	in.Rederive = true
	scanFolder(t, in, fiveChildren())

	if isMember(q, first, "book1") {
		t.Error("book 1's own file was joined into book 2")
	}
	if len(q.rederived) != 0 {
		t.Errorf("re-derived book 2 from book 1's folder: %+v", q.rederived)
	}
	for _, w := range q.titleWrites {
		if w.Title == fiveChildrenFolder {
			t.Errorf("renamed book 2 to %q", w.Title)
		}
	}
	if msg := folderAlert(q, first); !strings.Contains(msg, fiveChildrenFolder) {
		t.Errorf("the alert does not name the folder that was left out: %q", msg)
	}
}

// THE CONTROL for both tests above. A moved folder's old paths lie outside it
// too, so a guard that refused any book filed elsewhere would pass them and
// break every move — which a refile makes on purpose.
func TestAMovedFolderIsStillItsOwnBook(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)
	in.Target.Format = "ebook"

	before := nesbitFolder("Driftwood", nesbitEpub("Driftwood", "Driftwood.epub", "drift"))
	first := scanFolder(t, in, before)
	learnGrouping(t, q, first, "drift")

	after := nesbitFolder("Driftwood (2023)", nesbitEpub("Driftwood (2023)", "Driftwood.epub", "drift"))
	in.Rederive = true
	scanFolder(t, in, after)

	if len(q.rederived) != 1 {
		t.Errorf("rederived %d times, want 1: a moved folder is still its book", len(q.rederived))
	}
	if msg := folderAlert(q, first); msg != "" {
		t.Errorf("a moved folder was reported as sharing files with its own book: %s", msg)
	}
}

// A MERGED BOOK spans two folders by decision, and neither part may restate the
// whole — not its runtime on an ordinary scan, not its members on a full one.
func TestOnePartOfAMergedBookDoesNotRestateTheWhole(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)

	part := func(folder, hash string) scanner.DirectoryScan {
		abs := "/media/audiobooks/Edgar Rice Burroughs/The Monster Men/" + folder
		return scanner.DirectoryScan{
			Dir:    "Edgar Rice Burroughs/The Monster Men/" + folder,
			AbsDir: abs,
			Audio: []scanner.MediaFile{{
				Path: abs + "/01.mp3", RelPath: "Edgar Rice Burroughs/The Monster Men/" + folder + "/01.mp3",
				SizeBytes: 1000, ContentHash: hash,
				Probe: scanner.Probe{Codec: "mp3", DurationSeconds: 3600, SampleRate: 44100, Channels: 2},
			}},
			Sidecar: &scanner.Sidecar{Title: "The Monster Men", Authors: []string{"Edgar Rice Burroughs"}},
		}
	}
	one := scanFolder(t, in, part("Part 1", "part1"))
	scanFolder(t, in, part("Part 2", "part2"))

	// The merge, as Apply's part_of leaves it: part 2's file appended to part
	// 1's book.
	q.members = append(q.members, dbq.AddGroupingMemberParams{
		GroupingID: one.GroupingID, MediaFileID: q.fileIDs["part2"], Ordinal: 1, Role: "content",
	})
	learnGrouping(t, q, one, "part1", "part2")

	scanFolder(t, in, part("Part 1", "part1"))
	if len(q.runtimeWrites) != 0 {
		t.Errorf("part 1 restated the merged book's runtime as its own: %+v", q.runtimeWrites)
	}

	in.Rederive = true
	scanFolder(t, in, part("Part 1", "part1"))
	if len(q.rederived) != 0 {
		t.Errorf("part 1 re-derived the merged book: %+v", q.rederived)
	}
	if !isMember(q, one, "part2") {
		t.Error("part 2 fell out of the merged book")
	}
	if msg := folderAlert(q, one); msg != "" {
		t.Errorf("a merge a person asked for was reported as a mislabeled copy: %s", msg)
	}
}

// THE HEAL. Delete the mislabeled copy and run a full rescan: book 1's folder
// drops it, which is what frees book 2's folder to found its own book.
func TestAFullScanDropsAFileItsFolderNoLongerHolds(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)
	in.Target.Format = "ebook"

	first := scanFolder(t, in, fiveChildren())
	learnGrouping(t, q, first, "book1", "book2")

	in.Rederive = true
	scanFolder(t, in, nesbitFolder(fiveChildrenFolder,
		nesbitEpub(fiveChildrenFolder, "Five Children and It.epub", "book1")))

	if isMember(q, first, "book2") {
		t.Error("the deleted copy is still a member, so book 2's folder can never be its own book")
	}
	if !isMember(q, first, "book1") {
		t.Error("book 1 lost the file its folder still holds")
	}
}

// A file the scan could not hash might be the member about to be dropped, so an
// incomplete look at a folder drops nothing.
func TestAFolderSeenIncompletelyDropsNothing(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)
	in.Target.Format = "ebook"

	first := scanFolder(t, in, fiveChildren())
	learnGrouping(t, q, first, "book1", "book2")

	unreadable := nesbitEpub(fiveChildrenFolder, "E. Nesbit - Five Children and It.epub", "")
	in.Rederive = true
	scanFolder(t, in, nesbitFolder(fiveChildrenFolder,
		nesbitEpub(fiveChildrenFolder, "Five Children and It.epub", "book1"), unreadable))

	if !isMember(q, first, "book2") {
		t.Error("dropped a member while one of the folder's files could not be identified")
	}
}
