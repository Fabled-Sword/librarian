package ingest

import (
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/scanner"
)

// Two printings of Middlemarch in one folder, one MOBI the book's and one
// beside it, both naming George Eliot and ISBN 9780000000125. The engine
// settles it.
const middlemarchDir = "/books/George Eliot/Middlemarch"

func middlemarchMOBI(name, isbn string) scanner.MediaFile {
	f := packEbook(middlemarchDir, name, "Middlemarch", "George Eliot")
	if isbn != "" {
		f.Tags.ISBNs = []string{isbn}
	}
	return f
}

func TestASecondCopyOfABookInAFormatItHoldsIsTheLaterCopy(t *testing.T) {
	firstCopy := middlemarchMOBI("Middlemarch.mobi", "9780000000125")
	laterCopy := middlemarchMOBI("Middlemarch - George Eliot.mobi", "9780000000125")
	members := map[string]bool{firstCopy.ContentHash: true}
	titles := []string{"Middlemarch", "Middlemarch"}

	got := laterCopiesOf(titles, "George Eliot", []scanner.MediaFile{firstCopy, laterCopy}, members)
	if len(got) != 1 || got[0].Path != laterCopy.Path || got[0].Keep != firstCopy.Path {
		t.Fatalf("later copies = %+v, want the later MOBI, keeping the book's own", got)
	}

	// Each condition is load-bearing, so each one alone keeps it.
	for name, files := range map[string][]scanner.MediaFile{
		"another ISBN, maybe another edition": {firstCopy, middlemarchMOBI("Middlemarch - George Eliot.mobi", "9780000000101")},
		"no ISBN of its own":                  {firstCopy, middlemarchMOBI("Middlemarch - George Eliot.mobi", "")},
		"another book by the same author": {firstCopy, func() scanner.MediaFile {
			f := packEbook(middlemarchDir, "Silas Marner - George Eliot.mobi", "Silas Marner", "George Eliot")
			f.Tags.ISBNs = []string{"9780000000125"}
			return f
		}()},
		"another format, which joins instead": {firstCopy, middlemarchMOBI("Middlemarch - George Eliot.epub", "9780000000125")},
		"two copies beside it, a question": {firstCopy, laterCopy,
			middlemarchMOBI("Middlemarch (1).mobi", "9780000000125")},
	} {
		if got := laterCopiesOf(titles, "George Eliot", files, members); len(got) != 0 {
			t.Errorf("%s: later copies = %+v, want none", name, got)
		}
	}
	// A book holding no MOBI has no first copy for this one to be the later of.
	if got := laterCopiesOf(titles, "George Eliot", []scanner.MediaFile{firstCopy, laterCopy}, map[string]bool{}); len(got) != 0 {
		t.Errorf("with nothing held: later copies = %+v, want none", got)
	}
}

// Nothing below the decision may add the later copy to the book or count it
// as an arrival: a full scan's re-decide writes members from what is left.
func TestALaterCopyIsTakenOutOfWhatTheScanWrites(t *testing.T) {
	firstCopy := middlemarchMOBI("Middlemarch.mobi", "9780000000125")
	laterCopy := middlemarchMOBI("Middlemarch - George Eliot.mobi", "9780000000125")
	files := []scanner.MediaFile{firstCopy, laterCopy}
	byHash := map[string]pgtype.UUID{
		firstCopy.ContentHash: {Bytes: [16]byte{1}, Valid: true},
		laterCopy.ContentHash: {Bytes: [16]byte{2}, Valid: true},
	}

	left, ids := withoutLaterCopies(files, byHash, []LaterCopy{{ContentHash: laterCopy.ContentHash, Path: laterCopy.Path}})
	if len(left) != 1 || left[0].Path != firstCopy.Path {
		t.Errorf("files left = %v, want the book's own", left)
	}
	if _, ok := ids[laterCopy.ContentHash]; ok || len(ids) != 1 {
		t.Errorf("payloads left = %v, want the book's own", ids)
	}
	// The caller's own slice and map are not changed underneath it.
	if len(files) != 2 || len(byHash) != 2 {
		t.Errorf("the input was changed: %d files, %d payloads", len(files), len(byHash))
	}
}
