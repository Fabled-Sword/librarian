package scanner

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// maxEmbeddedCover bounds a picture pulled out of a file.
//
// Matches the asset store's own ceiling, restated rather than imported: the
// scanner deliberately depends on nothing but the standard library, and a
// picture this package refuses to read is cheaper than one it reads and the
// store then rejects.
const maxEmbeddedCover = 16 << 20

// frontCover is the ID3 and FLAC picture type for the front of the jacket.
// Both formats number picture types identically, which is not a coincidence —
// FLAC's block borrowed APIC's table.
const frontCover = 3

// EmbeddedCover returns the cover art inside an audio file, or nil when there
// is none.
//
// nil with a nil error is the ORDINARY answer and not a failure: most files in
// a chapter-split rip carry no art at all, and only the container formats below
// can carry it. A caller treats "no picture" and "could not read the picture"
// the same way — skip it — but the error is still returned so the difference
// reaches a log.
//
// A FRONT cover wins over any other picture type. A file that carries only a
// back cover or an artist photograph hands that back rather than nothing,
// because one picture of the right book beats no picture at all — but never in
// preference to the front.
func EmbeddedCover(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	switch strings.ToLower(filepath.Ext(path)) {
	case ".mp3":
		return id3v2Picture(f)
	case ".m4a", ".m4b", ".mp4":
		info, err := f.Stat()
		if err != nil {
			return nil, err
		}
		return mp4Cover(f, info.Size())
	case ".flac":
		return flacPicture(f)
	case ".epub":
		info, err := f.Stat()
		if err != nil {
			return nil, err
		}
		return epubCover(f, info.Size())
	default:
		// .ogg, .opus, .wma and the other ebook formats. Vorbis comments can
		// carry a base64 METADATA_BLOCK_PICTURE, and MOBI and AZW3 keep a cover
		// in their own record tables; neither is read yet, and returning
		// nothing is the honest answer rather than a guess.
		return nil, nil
	}
}

// epubCover reads the cover image an EPUB's package document names.
//
// Two ways to name it, and both are common: EPUB 3 marks the manifest item
// with properties="cover-image", and EPUB 2 points at the item's id from
// `<meta name="cover" content="…"/>`. EPUB 3 wins when both are present,
// since many EPUB 3 books keep the EPUB 2 meta for older readers. Only an
// image the asset store accepts is returned.
func epubCover(f *os.File, size int64) ([]byte, error) {
	z, err := zip.NewReader(f, size)
	if err != nil {
		return nil, err
	}
	opf, err := opfPath(z)
	if err != nil {
		return nil, err
	}
	rc, err := z.Open(opf)
	if err != nil {
		return nil, err
	}
	raw, err := io.ReadAll(io.LimitReader(rc, maxOPFBytes))
	rc.Close()
	if err != nil {
		return nil, err
	}
	var pkg packageDoc
	if err := unmarshalXML(raw, &pkg); err != nil {
		return nil, err
	}

	href := ""
	for _, it := range pkg.Manifest.Items {
		if hasProperty(it.Properties, "cover-image") && isCoverImageType(it.MediaType) {
			href = it.Href
			break
		}
	}
	if href == "" {
		for _, m := range pkg.Metadata.Metas {
			if !strings.EqualFold(m.Name, "cover") || strings.TrimSpace(m.Content) == "" {
				continue
			}
			for _, it := range pkg.Manifest.Items {
				if it.ID == strings.TrimSpace(m.Content) && isCoverImageType(it.MediaType) {
					href = it.Href
				}
			}
			break
		}
	}
	if href == "" {
		return nil, nil
	}

	name := resolveHref(opf, href)
	for _, e := range z.File {
		if e.Name != name {
			continue
		}
		if e.UncompressedSize64 == 0 || e.UncompressedSize64 > maxEmbeddedCover {
			return nil, nil
		}
		r, err := e.Open()
		if err != nil {
			return nil, err
		}
		defer r.Close()
		// One byte past the ceiling, so an entry whose header understated its
		// size is refused rather than truncated.
		data, err := io.ReadAll(io.LimitReader(r, maxEmbeddedCover+1))
		if err != nil {
			return nil, err
		}
		if len(data) > maxEmbeddedCover {
			return nil, nil
		}
		return data, nil
	}
	return nil, nil
}

// hasProperty says whether a space-separated EPUB properties list holds p.
func hasProperty(list, p string) bool {
	for _, v := range strings.Fields(list) {
		if v == p {
			return true
		}
	}
	return false
}

// isCoverImageType says whether a manifest media type is one the asset store
// takes. An SVG cover is skipped rather than stored: the store keeps raster
// images only.
func isCoverImageType(mt string) bool {
	switch strings.ToLower(strings.TrimSpace(mt)) {
	case "image/jpeg", "image/jpg", "image/png", "image/webp", "image/gif":
		return true
	}
	return false
}

// id3v2Picture pulls the best APIC frame out of an MP3.
func id3v2Picture(f *os.File) ([]byte, error) {
	var best []byte
	var bestType byte
	found := false

	err := eachID3Frame(f, func(id string, payload []byte) {
		if id != "APIC" {
			return
		}
		picType, data, ok := parseAPIC(payload)
		if !ok || len(data) == 0 || len(data) > maxEmbeddedCover {
			return
		}
		// Keep the first picture, then only ever upgrade to a front cover.
		if found && (bestType == frontCover || picType != frontCover) {
			return
		}
		// COPIED, because payload aliases a buffer the walk reuses and
		// discards.
		best = bytes.Clone(data)
		bestType = picType
		found = true
	})
	if err != nil {
		return nil, err
	}
	return best, nil
}

// parseAPIC unpacks an ID3v2 attached-picture frame.
//
//	encoding   1 byte
//	MIME type  latin-1, NUL-terminated — always latin-1, whatever the encoding
//	           byte says, which is the trap in this layout
//	type       1 byte
//	desc       NUL-terminated in the frame's own encoding, so UTF-16 ends on a
//	           TWO-byte terminator and scanning for a single NUL lands inside a
//	           character and corrupts the offset
//	data       the rest
func parseAPIC(b []byte) (picType byte, data []byte, ok bool) {
	if len(b) < 4 {
		return 0, nil, false
	}
	enc := b[0]
	rest := b[1:]

	mimeEnd := bytes.IndexByte(rest, 0)
	if mimeEnd < 0 || mimeEnd+2 >= len(rest) {
		return 0, nil, false
	}
	rest = rest[mimeEnd+1:]

	picType = rest[0]
	rest = rest[1:]

	var descEnd int
	switch enc {
	case 1, 2: // UTF-16 with BOM, UTF-16BE
		descEnd = -1
		for i := 0; i+1 < len(rest); i += 2 {
			if rest[i] == 0 && rest[i+1] == 0 {
				descEnd = i + 2
				break
			}
		}
	default: // ISO-8859-1, UTF-8
		if i := bytes.IndexByte(rest, 0); i >= 0 {
			descEnd = i + 1
		} else {
			descEnd = -1
		}
	}
	if descEnd < 0 || descEnd > len(rest) {
		return 0, nil, false
	}
	return picType, rest[descEnd:], true
}

// mp4Cover reads the `covr` atom of an M4A/M4B.
//
// Walks the same moov/udta/meta/ilst path readMP4Tags does. Not folded into
// that function on purpose: it returns Tags, and putting a multi-megabyte image
// on that struct would mean every tag read of every file in a 416-file
// directory carried a jacket it did not ask for.
func mp4Cover(f *os.File, size int64) ([]byte, error) {
	moovOff, moovSize, err := findAtom(f, 0, size, "moov")
	if err != nil || moovSize == 0 {
		return nil, err
	}
	udtaOff, udtaSize, err := findAtom(f, moovOff, moovOff+moovSize, "udta")
	if err != nil || udtaSize == 0 {
		return nil, err
	}
	metaOff, metaSize, err := findAtom(f, udtaOff, udtaOff+udtaSize, "meta")
	if err != nil || metaSize == 0 {
		return nil, err
	}
	// `meta` carries a version/flags word before its children, unlike every
	// other container atom — the same +4 readMP4Tags needs, for the same
	// reason.
	ilstOff, ilstSize, err := findAtom(f, metaOff+4, metaOff+metaSize, "ilst")
	if err != nil || ilstSize == 0 {
		return nil, err
	}
	covrOff, covrSize, err := findAtom(f, ilstOff, ilstOff+ilstSize, "covr")
	if err != nil || covrSize == 0 {
		return nil, err
	}

	// The bytes sit in a `data` child: 8 bytes of atom header, then 4 of type
	// and 4 of locale, before the payload.
	const dataHeader = 16
	if covrSize <= dataHeader || covrSize-dataHeader > maxEmbeddedCover {
		return nil, nil
	}
	buf := make([]byte, covrSize-dataHeader)
	if _, err := f.ReadAt(buf, covrOff+dataHeader); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return buf, nil
}

// flacPicture reads a METADATA_BLOCK_PICTURE.
//
//	type       4 bytes, the same table APIC uses
//	MIME       4-byte length, then the string
//	desc       4-byte length, then the string
//	geometry   16 bytes: width, height, depth, indexed colours
//	data       4-byte length, then the picture
func flacPicture(f *os.File) ([]byte, error) {
	magic := make([]byte, 4)
	if _, err := f.ReadAt(magic, 0); err != nil {
		return nil, err
	}
	if string(magic) != "fLaC" {
		return nil, nil
	}

	var best []byte
	var bestType uint32
	found := false

	off := int64(4)
	hdr := make([]byte, 4)
	for {
		if _, err := f.ReadAt(hdr, off); err != nil {
			return best, nil
		}
		last := hdr[0]&0x80 != 0
		btype := hdr[0] & 0x7f
		size := int64(hdr[1])<<16 | int64(hdr[2])<<8 | int64(hdr[3])

		if btype == 6 && size > 0 && size <= maxEmbeddedCover {
			body := make([]byte, size)
			if _, err := f.ReadAt(body, off+4); err == nil {
				if picType, data, ok := parseFLACPicture(body); ok && len(data) > 0 {
					if !found || (picType == frontCover && bestType != frontCover) {
						best, bestType, found = data, picType, true
					}
				}
			}
		}

		off += 4 + size
		if last {
			return best, nil
		}
	}
}

func parseFLACPicture(b []byte) (picType uint32, data []byte, ok bool) {
	// A helper rather than repeated slicing: every field here is a
	// length-prefixed run, and each one that is read without a bounds check is
	// a panic on a truncated file.
	read := func(n int) ([]byte, bool) {
		if n < 0 || n > len(b) {
			return nil, false
		}
		out := b[:n]
		b = b[n:]
		return out, true
	}
	readU32 := func() (uint32, bool) {
		v, ok := read(4)
		if !ok {
			return 0, false
		}
		return binary.BigEndian.Uint32(v), true
	}

	t, ok := readU32()
	if !ok {
		return 0, nil, false
	}
	mimeLen, ok := readU32()
	if !ok {
		return 0, nil, false
	}
	if _, ok = read(int(mimeLen)); !ok {
		return 0, nil, false
	}
	descLen, ok := readU32()
	if !ok {
		return 0, nil, false
	}
	if _, ok = read(int(descLen)); !ok {
		return 0, nil, false
	}
	// width, height, depth, colours — four words we do not need, because the
	// asset store measures the image itself rather than trusting what the tag
	// claims about it.
	if _, ok = read(16); !ok {
		return 0, nil, false
	}
	dataLen, ok := readU32()
	if !ok {
		return 0, nil, false
	}
	payload, ok := read(int(dataLen))
	if !ok {
		return 0, nil, false
	}
	return t, payload, true
}
