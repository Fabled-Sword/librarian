package scanner

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"github.com/Fabled-Sword/librarian/internal/epubtest"
)

// The tests below build real containers rather than using fixtures, because the
// thing under test IS the byte layout: a fixture would prove we can read one
// file somebody once made, and these prove we read the layout the spec
// describes — including the two places it is easy to get wrong.

// id3File writes an mp3 carrying the given frames. syncsafeBytes, id3v2Block
// and id3v2RawFrame come from scanner_test.go — one set of ID3 builders for the
// package, so a fix to the size arithmetic reaches every test that uses it.
func id3File(t *testing.T, frames ...[]byte) string {
	t.Helper()
	var body []byte
	for _, f := range frames {
		body = append(body, f...)
	}
	// Something after the tag, so the file is not all header.
	out := append(id3v2Block(body, false), bytes.Repeat([]byte{0xFF}, 64)...)

	path := fileOf(t, "track.mp3", out)
	return path
}

// apic builds an attached-picture payload. enc 0 is latin-1/UTF-8, where the
// description ends on ONE nul; enc 1 is UTF-16, where it ends on two.
func apic(enc byte, mime string, picType byte, desc, data []byte) []byte {
	var b bytes.Buffer
	b.WriteByte(enc)
	b.WriteString(mime)
	b.WriteByte(0) // the MIME string is latin-1 and NUL-terminated whatever enc says
	b.WriteByte(picType)
	b.Write(desc)
	if enc == 1 || enc == 2 {
		b.Write([]byte{0, 0})
	} else {
		b.WriteByte(0)
	}
	b.Write(data)
	return b.Bytes()
}

var jpegish = []byte{0xFF, 0xD8, 0xFF, 0xE0, 'J', 'F', 'I', 'F', 0, 1, 2, 3}

func TestID3v2Cover(t *testing.T) {
	path := id3File(t,
		id3v2RawFrame("TIT2", append([]byte{0}, "The Monster Men"...)),
		id3v2RawFrame("APIC", apic(0, "image/jpeg", frontCover, nil, jpegish)),
	)
	got := coverOf(t, path)
	if !bytes.Equal(got, jpegish) {
		t.Errorf("got %v, want the picture bytes %v", got, jpegish)
	}
}

// THE TRAP IN THIS LAYOUT. A UTF-16 description ends on a two-byte NUL, and
// scanning for a single one lands inside a character — which does not fail,
// it silently returns the picture starting one byte late, and a JPEG missing
// its first byte is not a JPEG.
func TestID3v2CoverWithAUTF16Description(t *testing.T) {
	// "Hi" in UTF-16LE with a BOM, then its two-byte terminator.
	desc := []byte{0xFF, 0xFE, 'H', 0, 'i', 0}
	path := id3File(t, id3v2RawFrame("APIC", apic(1, "image/jpeg", frontCover, desc, jpegish)))

	got := coverOf(t, path)
	if !bytes.Equal(got, jpegish) {
		t.Errorf("got %v, want %v — the description terminator was misread", got, jpegish)
	}
}

// One picture of the right book beats none, but never in preference to the
// front of the jacket.
func TestID3v2PrefersTheFrontCover(t *testing.T) {
	back := []byte{0xFF, 0xD8, 'B', 'A', 'C', 'K'}
	path := id3File(t,
		id3v2RawFrame("APIC", apic(0, "image/jpeg", 4, nil, back)), // 4 = back cover
		id3v2RawFrame("APIC", apic(0, "image/jpeg", frontCover, nil, jpegish)),
	)
	got := coverOf(t, path)
	if !bytes.Equal(got, jpegish) {
		t.Errorf("got the back cover; the front should win")
	}

	// And with only a back cover, it is still better than nothing.
	only := id3File(t, id3v2RawFrame("APIC", apic(0, "image/jpeg", 4, nil, back)))
	got = coverOf(t, only)
	if !bytes.Equal(got, back) {
		t.Errorf("a back cover alone should still be used, got %v", got)
	}
}

func TestID3v2WithNoPicture(t *testing.T) {
	path := id3File(t, id3v2RawFrame("TIT2", append([]byte{0}, "The Monster Men"...)))
	got := coverOf(t, path)
	if got != nil {
		t.Errorf("got %d bytes, want nothing", len(got))
	}
}

func atom(name string, content []byte) []byte {
	b := make([]byte, 8+len(content))
	binary.BigEndian.PutUint32(b[:4], uint32(8+len(content)))
	copy(b[4:8], name)
	copy(b[8:], content)
	return b
}

func TestMP4Cover(t *testing.T) {
	// data: 4 bytes of type (13 = JPEG), 4 of locale, then the picture.
	dataContent := make([]byte, 8)
	binary.BigEndian.PutUint32(dataContent[:4], 13)
	dataContent = append(dataContent, jpegish...)

	covr := atom("covr", atom("data", dataContent))
	ilst := atom("ilst", covr)
	// `meta` carries a version/flags word before its children. Getting this
	// wrong lands mid-atom and finds nothing — the same +4 readMP4Tags needs.
	meta := atom("meta", append([]byte{0, 0, 0, 0}, ilst...))
	moov := atom("moov", atom("udta", meta))

	path := fileOf(t, "book.m4b", moov)

	got := coverOf(t, path)
	if !bytes.Equal(got, jpegish) {
		t.Errorf("got %v, want %v", got, jpegish)
	}
}

func TestMP4WithNoCover(t *testing.T) {
	moov := atom("moov", atom("udta", atom("meta", []byte{0, 0, 0, 0})))
	path := fileOf(t, "book.m4b", moov)
	got := coverOf(t, path)
	if got != nil {
		t.Errorf("got %d bytes, want nothing", len(got))
	}
}

// fileOf writes data to a file called name in a fresh directory, and says
// where.
func fileOf(t *testing.T, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return path
}

// coverOf is the picture EmbeddedCover finds in the file at path, failing the
// test on an error.
func coverOf(t *testing.T, path string) []byte {
	t.Helper()
	got, err := EmbeddedCover(path)
	if err != nil {
		t.Fatalf("EmbeddedCover: %v", err)
	}
	return got
}

// flacPictureBlock builds a METADATA_BLOCK_PICTURE body.
func flacPictureBlock(picType uint32, mime string, data []byte) []byte {
	var b bytes.Buffer
	be := func(v uint32) {
		var w [4]byte
		binary.BigEndian.PutUint32(w[:], v)
		b.Write(w[:])
	}
	be(picType)
	be(uint32(len(mime)))
	b.WriteString(mime)
	be(0)                     // description length, then no description
	b.Write(make([]byte, 16)) // width, height, depth, colours
	be(uint32(len(data)))
	b.Write(data)
	return b.Bytes()
}

func TestFLACCover(t *testing.T) {
	body := flacPictureBlock(frontCover, "image/jpeg", jpegish)

	var out bytes.Buffer
	out.WriteString("fLaC")
	// Block header: last-block flag in the top bit, type 6 in the low seven,
	// then a 24-bit big-endian length.
	out.WriteByte(0x80 | 6)
	out.Write([]byte{byte(len(body) >> 16), byte(len(body) >> 8), byte(len(body))})
	out.Write(body)

	path := fileOf(t, "track.flac", out.Bytes())

	got := coverOf(t, path)
	if !bytes.Equal(got, jpegish) {
		t.Errorf("got %v, want %v", got, jpegish)
	}
}

// A truncated picture block must return nothing rather than panic on a slice
// past the end — every field in it is a length the file itself supplies.
func TestFLACTruncatedPictureIsNotFatal(t *testing.T) {
	body := flacPictureBlock(frontCover, "image/jpeg", jpegish)
	body = body[:len(body)-6] // cut into the picture data

	var out bytes.Buffer
	out.WriteString("fLaC")
	out.WriteByte(0x80 | 6)
	out.Write([]byte{byte(len(body) >> 16), byte(len(body) >> 8), byte(len(body))})
	out.Write(body)

	path := fileOf(t, "track.flac", out.Bytes())
	got := coverOf(t, path)
	if got != nil {
		t.Errorf("a truncated block should yield nothing, got %d bytes", len(got))
	}
}

// Formats we do not read yet answer "nothing" rather than guessing.
func TestUnhandledFormatsReturnNothing(t *testing.T) {
	for _, name := range []string{"track.ogg", "track.opus", "book.mobi"} {
		path := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(path, []byte("not really"), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		got, err := EmbeddedCover(path)
		if err != nil || got != nil {
			t.Errorf("%s: got (%d bytes, %v), want (nothing, nil)", name, len(got), err)
		}
	}
}

// epubWith writes an EPUB whose package document is opf, at OEBPS/content.opf,
// plus any extra entries.
func epubWith(t *testing.T, opf string, extra map[string][]byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "book.epub")
	epubtest.Write(t, p, "OEBPS/content.opf", opf, extra)
	return p
}

func opfManifest(meta, items string) string {
	return `<package xmlns="http://www.idpf.org/2007/opf" version="3.0"><metadata>` +
		`<dc:title xmlns:dc="http://purl.org/dc/elements/1.1/">A Book</dc:title>` + meta +
		`</metadata><manifest>` + items + `</manifest></package>`
}

func TestEPUBCover(t *testing.T) {
	jacket := []byte("\xff\xd8\xffthe jacket")
	decoy := []byte("\xff\xd8\xffa map")
	cases := []struct {
		name  string
		opf   string
		extra map[string][]byte
		want  []byte
	}{{
		// EPUB 3: the item marked cover-image, with an href relative to
		// the package document's folder.
		name: "cover-image property",
		opf: opfManifest(``,
			`<item id="map" href="images/map.jpg" media-type="image/jpeg"/>`+
				`<item id="c" href="images/cover.jpg" media-type="image/jpeg" properties="cover-image"/>`),
		extra: map[string][]byte{"OEBPS/images/map.jpg": decoy, "OEBPS/images/cover.jpg": jacket},
		want:  jacket,
	}, {
		// EPUB 2: the meta names the item by id.
		name: "cover meta",
		opf: opfManifest(`<meta name="cover" content="c"/>`,
			`<item id="map" href="map.jpg" media-type="image/jpeg"/>`+
				`<item id="c" href="Cover%20Art.jpg" media-type="image/jpeg"/>`),
		extra: map[string][]byte{"OEBPS/map.jpg": decoy, "OEBPS/Cover Art.jpg": jacket},
		want:  jacket,
	}, {
		// Both present and disagreeing: the EPUB 3 marking wins.
		name: "property beats meta",
		opf: opfManifest(`<meta name="cover" content="map"/>`,
			`<item id="map" href="map.jpg" media-type="image/jpeg"/>`+
				`<item id="c" href="cover.jpg" media-type="image/jpeg" properties="cover-image"/>`),
		extra: map[string][]byte{"OEBPS/map.jpg": decoy, "OEBPS/cover.jpg": jacket},
		want:  jacket,
	}, {
		// The store keeps raster images, so an SVG cover is no cover.
		name: "svg cover",
		opf: opfManifest(``,
			`<item id="c" href="cover.svg" media-type="image/svg+xml" properties="cover-image"/>`),
		extra: map[string][]byte{"OEBPS/cover.svg": []byte("<svg/>")},
	}, {
		name:  "no cover named",
		opf:   opfManifest(``, `<item id="map" href="map.jpg" media-type="image/jpeg"/>`),
		extra: map[string][]byte{"OEBPS/map.jpg": decoy},
	}, {
		// Named, but the archive does not hold it.
		name: "cover missing from the archive",
		opf: opfManifest(``,
			`<item id="c" href="cover.jpg" media-type="image/jpeg" properties="cover-image"/>`),
	}}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := EmbeddedCover(epubWith(t, tc.opf, tc.extra))
			if err != nil {
				t.Fatalf("err = %v", err)
			}
			if !bytes.Equal(got, tc.want) {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// A file named .epub that is not a zip is an error to log, not a panic.
func TestAnEPUBThatIsNotAZipIsAnError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "book.epub")
	if err := os.WriteFile(path, []byte("not really"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := EmbeddedCover(path); err == nil || got != nil {
		t.Errorf("got (%d bytes, %v), want (nothing, an error)", len(got), err)
	}
}
