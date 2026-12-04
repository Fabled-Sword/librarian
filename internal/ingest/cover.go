package ingest

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/assets"
	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/pointer"
	"github.com/Fabled-Sword/librarian/internal/scanner"
)

// maxCoverCandidates bounds what one directory may offer.
//
// A book has a jacket, sometimes a back, sometimes a disc scan. A directory
// holding forty images is a data problem — a comics dump, an unpacked archive,
// somebody's photo folder — and reading forty images per book across a whole
// library is exactly the cost this package is careful about elsewhere. Eight is
// well past any real book and nowhere near a runaway.
const maxCoverCandidates = 8

// foundCover is one image that could be this book's cover.
type foundCover struct {
	data []byte
	// source names where it came from, and reaches the operator: "cover.jpg",
	// "back.jpg", "embedded:01 - Chapter One.mp3". It is also the candidate
	// row's key, so it must identify the origin and not merely describe it.
	source string
	// unattended is whether ingest may CHOOSE this one with nobody watching.
	// Every found image is offered; only these are picked automatically. See
	// scanner.imageRank for why the two sets differ.
	unattended bool
}

// covers attaches the book's cover art and files every alternative it found,
// and never fails an ingest.
//
// A book with no picture is a normal book. Every failure in here — no image
// beside the book, a file that is not an image, a store that cannot write — is
// logged and swallowed, because the alternative is a library that refuses to
// catalogue itself over a jpeg. That is the same rule the walk already follows
// for one unreadable directory.
//
// The two halves are deliberately not the same decision:
//
//   - CHOOSING a cover is a guess from a filename, and it is wrong often
//     enough to matter. A library that came out of another tool carries
//     whichever jacket that tool's provider match returned — sometimes a
//     foreign edition's jacket on an English novel.
//   - OFFERING the alternatives costs one row each and turns that from a
//     defect into a two-click fix. So everything found is filed, whether or
//     not it was good enough to be chosen.
func (in *Ingester) covers(ctx context.Context, d scanner.DirectoryScan, editionID pgtype.UUID) {
	if in.Covers == nil {
		return
	}
	found := in.gatherCovers(d)
	if len(found) == 0 {
		return
	}

	var winner *dbq.Asset
	var winnerSource string
	for _, fc := range found {
		asset, err := in.Covers.Put(ctx, fc.data)
		if err != nil {
			in.log().Info("ingest: image beside the book was not usable",
				"dir", d.Dir, "image", fc.source, "err", err)
			continue
		}
		// Filed before the winner is decided, and filed for the winner too:
		// the current cover being ABSENT from its own list of alternatives
		// would make the strip on the book page read as "here is everything
		// except what you are looking at".
		//
		// The asset id, not the path. A candidate has to survive the file
		// being renamed or the library being moved, and the store is
		// content-addressed — so two directories holding the same jacket
		// converge on one asset rather than two copies of it.
		if _, err := in.Q.UpsertFieldCandidate(ctx, dbq.UpsertFieldCandidateParams{
			EntityKind: "edition",
			EntityID:   editionID,
			FieldName:  "cover",
			SourceKind: "filetag",
			SourceRef:  fc.source,
			Value:      pointer.NonZero(db.UUIDString(asset.ID)),
		}); err != nil {
			in.log().Error("ingest: could not offer a cover candidate",
				"dir", d.Dir, "image", fc.source, "err", err)
		}
		if winner == nil && fc.unattended {
			a := asset
			winner, winnerSource = &a, fc.source
		}
	}
	if winner == nil {
		// Images were found and filed, but none of them was one this package
		// is willing to choose unwatched. The operator picks; that is the
		// feature, not a failure.
		return
	}

	rows, err := in.Q.SetEditionCoverIfUnlocked(ctx, dbq.SetEditionCoverIfUnlockedParams{
		EditionID: editionID, AssetID: winner.ID,
	})
	if err != nil {
		in.log().Error("ingest: could not attach the cover", "dir", d.Dir, "err", err)
		return
	}
	if rows == 0 {
		// The statement's WHERE refused it: a human has locked this field, or
		// the book wears the catalogue's cover, which ranks above the file's
		// picture. That is the schema working, not a failure — say so
		// and leave it. The candidates above were still filed, which is what
		// lets them change their mind later.
		in.log().Info("ingest: cover left alone, it is locked or the catalogue's",
			"edition", db.UUIDString(editionID), "dir", d.Dir)
		return
	}

	// Provenance in the same breath as the value, always. source_ref names the
	// file rather than just saying "filetag", so the metadata editor can later
	// answer "where did this cover come from" with something an operator can go
	// and look at.
	if _, err := in.Q.UpsertFieldProvenance(ctx, dbq.UpsertFieldProvenanceParams{
		EntityKind: "edition",
		EntityID:   editionID,
		FieldName:  "cover",
		SourceKind: "filetag",
		SourceRef:  pointer.NonZero(winnerSource),
		Locked:     false,
	}); err != nil {
		in.log().Error("ingest: cover set but provenance not recorded", "dir", d.Dir, "err", err)
	}
}

// coversIfNotYetOffered is the same thing for a book that was already decided.
//
// It asks first, because this runs on every scan of every already-known book
// and the question it avoids is expensive: reading and hashing a 2 MB jacket
// for 400 books that already have one is 800 MB of disk read to discover that
// nothing changed.
//
// The question is "has this book been OFFERED its choices" and not "does it
// have a cover", which is the distinction that makes the feature reach the
// existing library. A book catalogued before covers were offered has a cover
// and no alternatives; asking the narrower question would leave all of them
// with a picker containing one entry, forever.
func (in *Ingester) coversIfNotYetOffered(ctx context.Context, d scanner.DirectoryScan, editionID pgtype.UUID) {
	if in.Covers == nil {
		return
	}
	existing, err := in.Q.ListFieldCandidates(ctx, dbq.ListFieldCandidatesParams{
		EntityKind: "edition",
		EntityID:   editionID,
	})
	if err != nil {
		// Not fatal, but do not fall through to re-reading every image on a
		// question we failed to ask: an error here on every book would turn a
		// cheap incremental scan into a full one silently.
		in.log().Info("ingest: could not check the book's cover candidates",
			"dir", d.Dir, "err", err)
		return
	}
	offered := false
	for _, c := range existing {
		// A file's picture, specifically: the catalogue's cover is filed
		// beside them when a book page offers it (api.catalogueCoverOption),
		// and that must not count as this book's files having been read.
		if c.FieldName == "cover" && c.SourceKind == "filetag" {
			offered = true
			break
		}
	}
	if offered && !in.coverFileMissing(ctx, d, editionID) {
		return
	}
	in.covers(ctx, d, editionID)
}

// coverFileMissing says whether a picture this book's files offered has no file
// in the data folder, as after the folder is lost or emptied. Reading the
// pictures again puts each file back under the hash it had, so the rows that
// point at it, a person's chosen cover among them, are right again unchanged.
func (in *Ingester) coverFileMissing(ctx context.Context, d scanner.DirectoryScan, editionID pgtype.UUID) bool {
	hashes, err := in.Q.ListEditionFileCoverHashes(ctx, editionID)
	if err != nil {
		in.log().Info("ingest: could not check the book's cover files", "dir", d.Dir, "err", err)
		return false
	}
	for _, h := range hashes {
		if !in.Covers.Has(h) {
			return true
		}
	}
	return false
}

// gatherCovers reads every image this book could use, best first.
//
// ORDER MATTERS, and it is the scanner's: cover.jpg, then folder.jpg, then
// everything else by name, then the embedded art. A cover.jpg beside the book
// beats the art inside the audio because it is what Audiobookshelf and other
// audiobook managers wrote from their own metadata match, where the embedded art is whatever the
// ripper happened to attach, so the file is both more often present and more
// often right.
func (in *Ingester) gatherCovers(d scanner.DirectoryScan) []foundCover {
	var out []foundCover

	for _, path := range d.Images {
		if len(out) >= maxCoverCandidates {
			in.log().Info("ingest: too many images beside the book, offering the first few",
				"dir", d.Dir, "found", len(d.Images), "offered", maxCoverCandidates)
			break
		}
		data, err := readCoverFile(path)
		if err != nil {
			// Skipped, not fatal: an unreadable image is a reason to look at
			// the next one, not a reason to have no cover.
			in.log().Info("ingest: could not read an image beside the book",
				"dir", d.Dir, "image", filepath.Base(path), "err", err)
			continue
		}
		out = append(out, foundCover{
			data:       data,
			source:     filepath.Base(path),
			unattended: path == d.CoverPath,
		})
	}

	// ONE file, not all of them. A chapter-split rip embeds the same jacket in
	// every one of its hundreds of files, so reading past the first buys
	// nothing and costs the whole directory. If the first carries no art, the
	// rest almost never do. An ebook folder offers its first EPUB's cover.
	first, ok := firstWithArt(d)
	if !ok {
		return out
	}
	data, err := scanner.EmbeddedCover(first.Path)
	if err != nil {
		in.log().Info("ingest: could not read embedded cover art",
			"dir", d.Dir, "file", filepath.Base(first.Path), "err", err)
		return out
	}
	if len(data) == 0 {
		return out
	}
	// Always unattended-eligible: unlike a file named `back.jpg`, art the
	// encoder attached to the book's own audio is a claim about THIS book.
	return append(out, foundCover{
		data:       data,
		source:     "embedded:" + filepath.Base(first.Path),
		unattended: true,
	})
}

// firstWithArt is the one file whose embedded cover a directory offers: its
// first audio file, or failing that its first EPUB.
func firstWithArt(d scanner.DirectoryScan) (scanner.MediaFile, bool) {
	if len(d.Audio) > 0 {
		return d.Audio[0], true
	}
	for _, f := range d.Ebooks {
		if strings.EqualFold(filepath.Ext(f.Path), ".epub") {
			return f, true
		}
	}
	return scanner.MediaFile{}, false
}

// readCoverFile reads a cover, bounded.
//
// Stat first so an enormous file is refused without reading it: the scanner
// hands over whatever it found at a path that ends in .jpg, and a LimitReader
// alone would still pull 16 MiB off disk before deciding it was too much.
func readCoverFile(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if info.Size() > assets.MaxBytes {
		return nil, assets.ErrTooLarge
	}
	// MaxBytes+1 rather than the stat size: a file being written while we read
	// it can be longer than its stat said, and the store must see that it is
	// over the ceiling rather than receive a silently truncated image.
	return io.ReadAll(io.LimitReader(f, assets.MaxBytes+1))
}
