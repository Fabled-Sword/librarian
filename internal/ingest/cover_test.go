package ingest

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/grouping"
	"github.com/Fabled-Sword/librarian/internal/scanner"
)

// fakeStore is a CoverStore that hands back one asset per distinct blob.
//
// Content-addressed like the real one, because that property is load-bearing
// here: the same jacket sitting beside the book under two names must collapse
// to one choice rather than showing the reader two identical thumbnails and
// asking them to pick between them.
type fakeStore struct {
	byContent map[string]pgtype.UUID
	puts      []string
	n         byte
	// missing names the hashes whose files are gone from the data folder.
	missing map[string]bool
}

func (s *fakeStore) Has(hash string) bool { return !s.missing[hash] }

func (s *fakeStore) Put(_ context.Context, data []byte) (dbq.Asset, error) {
	if s.byContent == nil {
		s.byContent = map[string]pgtype.UUID{}
	}
	s.puts = append(s.puts, string(data))
	if id, ok := s.byContent[string(data)]; ok {
		return dbq.Asset{ID: id, ByteSize: int64(len(data))}, nil
	}
	s.n++
	var b [16]byte
	b[0], b[15] = 0xAA, s.n
	id := pgtype.UUID{Bytes: b, Valid: true}
	s.byContent[string(data)] = id
	return dbq.Asset{ID: id, ByteSize: int64(len(data))}, nil
}

// bookWithImages writes real image files and describes them the way the walk
// would: Images in rank order, CoverPath naming the one good enough to use
// unattended, or empty when there is none.
//
// Hand-built rather than run through ScanRoot, deliberately. What the walk
// decides is asserted in the scanner's own tests, where the fixtures that make
// a byte string into a readable mp3 live. What is asserted HERE is the other
// half of the contract: that everything handed over gets offered, and that
// only CoverPath gets chosen.
func bookWithImages(t *testing.T, coverPath string, names ...string) scanner.DirectoryScan {
	t.Helper()
	dir := t.TempDir()

	d := scanner.DirectoryScan{
		Dir:    "Some Author/A Book (2020)",
		AbsDir: dir,
		Audio: []scanner.MediaFile{{
			Path: filepath.Join(dir, "book.mp3"), RelPath: "book.mp3",
			SizeBytes: 1000, ModTime: time.Date(2024, 3, 1, 12, 0, 0, 0, time.UTC),
			ContentHash: "hash1", StreamHash: "stream1",
			Tags:  scanner.Tags{Album: "A Book", Source: "id3v2"},
			Probe: scanner.Probe{Codec: "mp3", DurationSeconds: 3600},
		}},
	}
	for i, name := range names {
		// Distinct bytes per file unless the caller repeats a name's content,
		// so the content-addressed store gives each its own asset and a lost
		// candidate shows up as a missing row rather than a silent merge.
		body := append(append([]byte{}, onePixelPNG...), byte(i))
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, body, 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		d.Images = append(d.Images, path)
		if name == coverPath {
			d.CoverPath = path
		}
	}
	// The audio file must exist: gatherCovers reads it looking for embedded
	// art, and "could not open" and "carries no art" must not be the same
	// thing by accident.
	if err := os.WriteFile(d.Audio[0].Path, []byte("no id3 here"), 0o644); err != nil {
		t.Fatalf("write audio: %v", err)
	}
	return d
}

// A one-pixel PNG header. Real magic bytes rather than "x", because the asset
// store sniffs the media type — a fixture of nonsense would prove the wiring
// and nothing about whether the wiring carries images.
var onePixelPNG = []byte{
	0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a,
	0x00, 0x00, 0x00, 0x0d, 'I', 'H', 'D', 'R',
	0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
	0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4, 0x89,
}

func offeredCovers(q *fakeQ) []string {
	var out []string
	for _, c := range q.candidates {
		if c.FieldName == "cover" {
			out = append(out, c.SourceRef)
		}
	}
	return out
}

func TestEveryImageBesideTheBookIsOffered(t *testing.T) {
	// back.jpg and author.jpg are exactly the files the ranking refuses to
	// choose. They are also, when the chosen jacket is the wrong edition, the
	// only thing that can fix it — so unchoosable must not mean unseen.
	d := bookWithImages(t, "cover.jpg", "cover.jpg", "back.jpg", "author.jpg")

	q := &fakeQ{}
	in := newIngester(q)
	in.Covers = &fakeStore{}

	mustIngest(t, in, d)

	got := offeredCovers(q)
	if len(got) != 3 {
		t.Fatalf("offered %v, want all three images", got)
	}
	if got[0] != "cover.jpg" {
		t.Errorf("offered %v, want cover.jpg first", got)
	}

	// ...but only ONE of them was chosen, and it is the one the walk named.
	if len(q.covers) != 1 {
		t.Fatalf("set the cover %d times, want exactly 1", len(q.covers))
	}
	var ref string
	for _, p := range q.provenance {
		if p.FieldName == "cover" && p.SourceRef != nil {
			ref = *p.SourceRef
		}
	}
	if ref != "cover.jpg" {
		t.Errorf("cover provenance says %q, want cover.jpg", ref)
	}
}

func TestAnUnchoosableImageIsStillOffered(t *testing.T) {
	// No cover.jpg and no folder.jpg, so the walk named no CoverPath: nothing
	// here is good enough to use unattended. Before this change that left the
	// book with no picture AND no way to give it one.
	d := bookWithImages(t, "", "back.jpg", "insert.png")

	q := &fakeQ{}
	in := newIngester(q)
	in.Covers = &fakeStore{}

	mustIngest(t, in, d)

	if got := offeredCovers(q); len(got) != 2 {
		t.Errorf("offered %v, want both images", got)
	}
	if len(q.covers) != 0 {
		t.Errorf("chose %v; nothing here is safe to choose unwatched", q.covers)
	}
}

func TestTheSameJacketTwiceIsOneChoice(t *testing.T) {
	// Byte-identical under two names — which is what a directory carrying both
	// an Audiobookshelf cover.jpg and a media player's folder.jpg looks like.
	d := bookWithImages(t, "cover.jpg", "cover.jpg", "folder.jpg")
	same := filepath.Join(filepath.Dir(d.Images[0]), "folder.jpg")
	if err := os.WriteFile(same, onePixelPNG, 0o644); err != nil {
		t.Fatalf("rewrite folder.jpg: %v", err)
	}
	if err := os.WriteFile(d.Images[0], onePixelPNG, 0o644); err != nil {
		t.Fatalf("rewrite cover.jpg: %v", err)
	}

	q := &fakeQ{}
	in := newIngester(q)
	store := &fakeStore{}
	in.Covers = store

	mustIngest(t, in, d)

	// Two candidate rows — the operator is told the image exists under both
	// names — but they name ONE asset, so the picker draws one thumbnail.
	seen := map[string]bool{}
	for _, c := range q.candidates {
		if c.FieldName == "cover" && c.Value != nil {
			seen[*c.Value] = true
		}
	}
	if len(seen) != 1 {
		t.Errorf("the same jacket produced %d assets, want 1: %v", len(seen), seen)
	}
}

func TestABookAlreadyOfferedItsChoicesIsNotReRead(t *testing.T) {
	d := bookWithImages(t, "cover.jpg", "cover.jpg", "back.jpg")
	a := grouping.Assemble(d.Candidate())

	q := &fakeQ{existing: map[string]dbq.BookGrouping{}}
	in := newIngester(q)
	store := &fakeStore{}
	in.Covers = store

	first, err := in.IngestDirectory(context.Background(), d, a)
	if err != nil {
		t.Fatalf("first ingest: %v", err)
	}
	if len(store.puts) == 0 {
		t.Fatal("the first pass read no images at all")
	}

	// Now the book is decided AND its choices are on file — the state every
	// incremental scan after the first one sees.
	for _, f := range d.Audio {
		q.existing[f.ContentHash] = dbq.BookGrouping{
			ID: q.id(), EditionID: first.EditionID, Status: "confirmed",
		}
	}
	q.existingCandidates = []dbq.FieldCandidate{{FieldName: "cover", SourceKind: "filetag", SourceRef: "cover.jpg"}}
	before := len(store.puts)

	if _, err := in.IngestDirectory(context.Background(), d, a); err != nil {
		t.Fatalf("second ingest: %v", err)
	}
	if len(store.puts) != before {
		t.Errorf("re-read %d images on a book that had already been offered its choices",
			len(store.puts)-before)
	}

	// Offered, but a picture's file has gone from the data folder: the book's
	// pictures are read again, which is what puts the file back.
	q.fileCoverHashes = []string{"jacket-hash"}
	store.missing = map[string]bool{"jacket-hash": true}
	if _, err := in.IngestDirectory(context.Background(), d, a); err != nil {
		t.Fatalf("ingest with a cover file missing: %v", err)
	}
	if len(store.puts) == before {
		t.Error("a book whose cover file was gone from the data folder was not read again")
	}
	q.fileCoverHashes, store.missing = nil, nil
	before = len(store.puts)

	// The catalogue's cover, filed when a book page offered it, is not this
	// book's files having been read: a book holding only that is read.
	q.existingCandidates = []dbq.FieldCandidate{{FieldName: "cover", SourceKind: "provider", SourceRef: "From the catalogue"}}
	if _, err := in.IngestDirectory(context.Background(), d, a); err != nil {
		t.Fatalf("ingest with only the catalogue's cover on file: %v", err)
	}
	if len(store.puts) == before {
		t.Error("a book whose only candidate was the catalogue's cover was never read for its own pictures")
	}
	before = len(store.puts)

	// And the inverse, which is what makes the check above mean something: a
	// book with NO candidates on file is read, so the existing library gets
	// backfilled rather than being stuck with whatever it was given.
	q.existingCandidates = nil
	if _, err := in.IngestDirectory(context.Background(), d, a); err != nil {
		t.Fatalf("third ingest: %v", err)
	}
	if len(store.puts) == before {
		t.Error("a book with no candidates on file was skipped; nothing would ever be backfilled")
	}
}
