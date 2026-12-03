// Package assets stores the pictures the app shows — cover art today, author
// portraits next — as content-addressed files with a row in Postgres.
//
// THE SPLIT: the row is metadata, the payload is a file. Covers are the first
// thing in this schema large enough to make a database backup a different size
// of problem, and they can be made again, which is the definition of derived
// data that belongs on disk: a rescan reads a book's own pictures again when
// their files are gone, and the metadata pass fetches the providers' again
// (enrich.RecoverMissingPictures).
//
// Everything here is idempotent on the sha256 of the bytes. A scan offers the
// same jacket once per file in a chapter-split audiobook, again from the cover.jpg
// beside it, and again on every rescan; callers are meant to offer bytes
// without checking first and let the hash sort it out.
package assets

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"

	// Registers the decoders image.DecodeConfig needs. Blank imports because
	// the package is used for its side effect and nothing else — without them
	// DecodeConfig reports "unknown format" for every file we can store.
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
)

// MaxBytes is the ceiling on one image.
//
// It exists because the scanner hands this whatever it found at a path named
// cover.jpg, and a cover.jpg that is actually a 400 MB video is how a scan
// turns into an OOM. 16 MiB is far above any real jacket — Audible's largest
// is around 2 MB at 2400x2400 — and far below anything that hurts.
const MaxBytes = 16 << 20

var (
	// ErrNotImage covers both "these bytes are not a picture" and "they claim
	// to be one and will not decode", because the caller's response to each is
	// the same: skip it, and do not record a cover.
	ErrNotImage = errors.New("assets: not a usable image")
	ErrTooLarge = errors.New("assets: image is larger than the ceiling")
)

// Queries is the slice of the database this package uses.
type Queries interface {
	UpsertAsset(context.Context, dbq.UpsertAssetParams) (dbq.Asset, error)
}

type Store struct {
	// root is DataDir/assets. Created lazily, per-asset, rather than at
	// startup: a service that cannot write its data directory should fail when
	// it tries to store something, naming the path, rather than refusing to
	// boot for a feature the operator may not be using yet.
	root   string
	q      Queries
	logger *slog.Logger
}

func New(dataDir string, q Queries, logger *slog.Logger) *Store {
	if logger == nil {
		logger = slog.Default()
	}
	return &Store{root: filepath.Join(dataDir, "assets"), q: q, logger: logger}
}

// decodable is the set whose dimensions we can measure with the standard
// library. WebP is storable and servable but not measurable — x/image/webp
// would fix that and is a dependency bought for two integers, so the schema
// makes width and height nullable instead.
var decodable = map[string]bool{
	"image/jpeg": true,
	"image/png":  true,
	"image/gif":  true,
}

var storable = map[string]bool{
	"image/jpeg": true,
	"image/png":  true,
	"image/gif":  true,
	"image/webp": true,
}

// Put stores one image and returns its row, or returns the row that already
// holds these exact bytes.
func (s *Store) Put(ctx context.Context, data []byte) (dbq.Asset, error) {
	if len(data) == 0 {
		return dbq.Asset{}, ErrNotImage
	}
	if len(data) > MaxBytes {
		return dbq.Asset{}, fmt.Errorf("%w: %d bytes", ErrTooLarge, len(data))
	}

	// Sniffed from the bytes, never from the filename. A cover.jpg that is
	// really a PNG is ordinary in a library several tools have written to over
	// several years, and serving it with the wrong type is how an image fails
	// silently in one browser and works in another.
	mediaType := http.DetectContentType(data)
	if !storable[mediaType] {
		return dbq.Asset{}, fmt.Errorf("%w: sniffed as %s", ErrNotImage, mediaType)
	}

	var width, height *int32
	if decodable[mediaType] {
		cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			// Sniffing reads the first few magic bytes, so a TRUNCATED jpeg
			// sniffs as a jpeg and is still garbage. Refusing here is what
			// keeps a half-copied file out of the catalogue.
			return dbq.Asset{}, fmt.Errorf("%w: %s did not decode: %v", ErrNotImage, mediaType, err)
		}
		w, h := int32(cfg.Width), int32(cfg.Height)
		width, height = &w, &h
	}

	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])

	if err := s.write(hash, data); err != nil {
		return dbq.Asset{}, err
	}

	// The row goes in AFTER the file. The other order can leave a row
	// promising bytes that are not there, and a 404 from an id the API just
	// handed out is a worse failure than an orphaned file — which the hash
	// makes harmless, because the next Put of the same image adopts it.
	return s.q.UpsertAsset(ctx, dbq.UpsertAssetParams{
		ContentHash: hash,
		MediaType:   mediaType,
		ByteSize:    int64(len(data)),
		Width:       width,
		Height:      height,
	})
}

// Path is where the bytes for a hash live.
//
// Two levels of two-hex-character fanout: 256 directories holding 256 each, so
// a few hundred covers sit one to a directory and a library a hundred
// times that size still never puts more than a few hundred entries in one.
func (s *Store) Path(contentHash string) string {
	return filepath.Join(s.root, contentHash[0:2], contentHash[2:4], contentHash)
}

// Has says whether the file for a hash is in the data folder.
func (s *Store) Has(contentHash string) bool {
	if len(contentHash) < 4 {
		return false
	}
	_, err := os.Stat(s.Path(contentHash))
	return err == nil
}

// Remove deletes the file for a hash, once its row is gone. A file already
// missing is not an error: what was asked for is true.
func (s *Store) Remove(contentHash string) error {
	if len(contentHash) < 4 {
		return fmt.Errorf("assets: %q is not a content hash", contentHash)
	}
	if err := os.Remove(s.Path(contentHash)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("assets: remove %s: %w", contentHash, err)
	}
	return nil
}

// write puts the bytes at Path(hash), atomically, and does nothing if they are
// already there.
func (s *Store) write(hash string, data []byte) error {
	dest := s.Path(hash)
	if _, err := os.Stat(dest); err == nil {
		// Already stored. The name IS the hash of the content, so there is
		// nothing to compare and nothing that could have changed.
		return nil
	}
	dir := filepath.Dir(dest)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("assets: create %s: %w", dir, err)
	}

	// Temp file in the DESTINATION directory, not os.TempDir: rename is only
	// atomic within one filesystem, and DataDir is routinely a mount of its
	// own. Write, sync, rename — so a crash mid-write can never leave a
	// truncated file under a name that claims to be a complete image.
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return fmt.Errorf("assets: create temp in %s: %w", dir, err)
	}
	defer os.Remove(tmp.Name()) // no-op once the rename succeeds

	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("assets: write %s: %w", tmp.Name(), err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("assets: sync %s: %w", tmp.Name(), err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("assets: close %s: %w", tmp.Name(), err)
	}
	if err := os.Rename(tmp.Name(), dest); err != nil {
		return fmt.Errorf("assets: rename into %s: %w", dest, err)
	}
	return nil
}

// Open returns the stored bytes for an asset row.
//
// Takes the row rather than an id so the caller has already done its own
// authorisation — there is deliberately no path from a bare uuid to a file in
// this package.
func (s *Store) Open(a dbq.Asset) (*os.File, error) {
	f, err := os.Open(s.Path(a.ContentHash))
	if err != nil {
		return nil, fmt.Errorf("assets: open %s: %w", db.UUIDString(a.ID), err)
	}
	return f, nil
}
