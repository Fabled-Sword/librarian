package assets

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
)

// fakeQ records what was offered to the database without needing one.
type fakeQ struct {
	calls []dbq.UpsertAssetParams
	// byHash is what makes this behave like the real UNIQUE constraint: the
	// second Put of identical bytes must come back with the FIRST row.
	byHash map[string]dbq.Asset
	err    error
}

func (f *fakeQ) UpsertAsset(_ context.Context, p dbq.UpsertAssetParams) (dbq.Asset, error) {
	if f.err != nil {
		return dbq.Asset{}, f.err
	}
	f.calls = append(f.calls, p)
	if f.byHash == nil {
		f.byHash = map[string]dbq.Asset{}
	}
	if existing, ok := f.byHash[p.ContentHash]; ok {
		return existing, nil
	}
	a := dbq.Asset{
		ContentHash: p.ContentHash, MediaType: p.MediaType,
		ByteSize: p.ByteSize, Width: p.Width, Height: p.Height,
	}
	f.byHash[p.ContentHash] = a
	return a, nil
}

func newStore(t *testing.T) (*Store, *fakeQ) {
	t.Helper()
	q := &fakeQ{}
	return New(t.TempDir(), q, nil), q
}

// pngBytes is a real PNG of the given size, so DecodeConfig has something
// honest to measure.
func pngBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.RGBA{R: 0xB7, G: 0x62, B: 0x63, A: 0xFF})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func jpegBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatalf("encode jpeg: %v", err)
	}
	return buf.Bytes()
}

func TestPutStoresAndMeasures(t *testing.T) {
	s, q := newStore(t)
	data := pngBytes(t, 600, 900)

	a, err := s.Put(context.Background(), data)
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	if a.MediaType != "image/png" {
		t.Errorf("media type = %q, want image/png", a.MediaType)
	}
	if a.Width == nil || a.Height == nil || *a.Width != 600 || *a.Height != 900 {
		t.Errorf("dimensions not measured: %v x %v", a.Width, a.Height)
	}
	if a.ByteSize != int64(len(data)) {
		t.Errorf("byte size = %d, want %d", a.ByteSize, len(data))
	}

	sum := sha256.Sum256(data)
	if want := hex.EncodeToString(sum[:]); a.ContentHash != want {
		t.Errorf("hash = %s, want %s", a.ContentHash, want)
	}

	// The bytes are on disk, at the fanned-out path, byte-identical.
	on, err := os.ReadFile(s.Path(a.ContentHash))
	if err != nil {
		t.Fatalf("read stored file: %v", err)
	}
	if !bytes.Equal(on, data) {
		t.Error("stored bytes differ from what was offered")
	}
	if got := filepath.Base(filepath.Dir(s.Path(a.ContentHash))); got != a.ContentHash[2:4] {
		t.Errorf("fanout directory = %q, want the 3rd-4th hash characters %q", got, a.ContentHash[2:4])
	}
	_ = q
}

// THE PROPERTY THE WHOLE DESIGN RESTS ON. A 416-file audiobook offers the same
// jacket 416 times, and the cover.jpg beside it offers it again.
func TestPutIsIdempotentOnTheBytes(t *testing.T) {
	s, q := newStore(t)
	data := jpegBytes(t, 300, 300)

	first, err := s.Put(context.Background(), data)
	if err != nil {
		t.Fatalf("first Put: %v", err)
	}
	second, err := s.Put(context.Background(), data)
	if err != nil {
		t.Fatalf("second Put: %v", err)
	}
	if first.ContentHash != second.ContentHash {
		t.Fatalf("same bytes produced two hashes: %s and %s", first.ContentHash, second.ContentHash)
	}
	if len(q.byHash) != 1 {
		t.Errorf("%d rows for one image", len(q.byHash))
	}
	// And no temp file was left behind by the second, skipped, write.
	dir := filepath.Dir(s.Path(first.ContentHash))
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	if len(entries) != 1 {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Errorf("%d files in %s, want just the asset: %v", len(entries), dir, names)
	}
}

func TestPutRefusesWhatIsNotAnImage(t *testing.T) {
	s, _ := newStore(t)
	for _, tc := range []struct {
		name string
		data []byte
	}{
		{"empty", nil},
		{"a text file named cover.jpg", []byte("The Monster Men, by Edgar Rice Burroughs\n")},
		// A real thing to find: a partly-copied file. It sniffs as a JPEG off
		// its first three bytes and is still garbage, which is exactly why
		// sniffing alone is not enough.
		{"a truncated jpeg", jpegBytes(t, 300, 300)[:16]},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := s.Put(context.Background(), tc.data); !errors.Is(err, ErrNotImage) {
				t.Fatalf("err = %v, want ErrNotImage", err)
			}
		})
	}
}

// The ceiling exists because the scanner hands this whatever it found at a path
// named cover.jpg, and that is sometimes not a cover at all.
func TestPutRefusesSomethingEnormous(t *testing.T) {
	s, _ := newStore(t)
	_, err := s.Put(context.Background(), make([]byte, MaxBytes+1))
	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v, want ErrTooLarge", err)
	}
}

// WebP is storable and servable but not measurable without a dependency bought
// for two integers. Nil dimensions are the honest answer, not a failure.
func TestWebPIsStoredWithoutDimensions(t *testing.T) {
	s, _ := newStore(t)
	// The shape http.DetectContentType matches: "RIFF", four bytes of length,
	// then "WEBPVP".
	data := append([]byte("RIFF\x00\x00\x00\x00WEBPVP8 "), make([]byte, 32)...)

	a, err := s.Put(context.Background(), data)
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	if a.MediaType != "image/webp" {
		t.Fatalf("media type = %q, want image/webp", a.MediaType)
	}
	if a.Width != nil || a.Height != nil {
		t.Errorf("dimensions = %v x %v, want neither", a.Width, a.Height)
	}
}

// A failed row write must not leave the file claiming an asset exists — and
// more importantly must report the failure rather than a zero Asset.
func TestPutReportsADatabaseFailure(t *testing.T) {
	q := &fakeQ{err: errors.New("connection refused")}
	s := New(t.TempDir(), q, nil)

	if _, err := s.Put(context.Background(), pngBytes(t, 10, 10)); err == nil {
		t.Fatal("a failed insert should not look like a stored asset")
	}
}
