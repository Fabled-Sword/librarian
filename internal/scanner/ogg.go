package scanner

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"os"
)

// Ogg: Vorbis and Opus.
//
// Both were content to the walk and blind to it: no tags, no length. An OGG
// audiobook sat on the shelf with no runtime for the grouping engine's
// cross-check and no author from its files. Their tags are Vorbis comments,
// which parseVorbisComment already reads for FLAC; what is new here is only
// finding them inside Ogg's pages.
//
// THE FINGERPRINT BOUNDS ARE UNCHANGED — the whole file, as probeFile gave an
// Ogg file before it had a reader. Moving AudioOffset past the headers would
// be more correct and would change the fingerprint of every OGG book already
// on the shelf, which reads to the next scan as different audio.

// maxOggCommentBytes is how much of a comment packet is kept. The fields a
// book is known by come first; what runs past this is cover art, and a
// truncated field at the end is dropped by parseVorbisComment's own bounds.
const maxOggCommentBytes = 1 << 20

// maxOggHeaderPages bounds the walk to the comment packet. A page carries at
// most 65,025 bytes, so this covers a 16 MB cover before giving up.
const maxOggHeaderPages = 256

// oggPageMax is the largest an Ogg page can be: a 27-byte header, 255 lacing
// values, and 255 segments of 255 bytes.
const oggPageMax = 27 + 255 + 255*255

var errNotOgg = errors.New("not an Ogg page")

type oggPage struct {
	granule int64
	serial  uint32
	segs    []byte
	dataOff int64
	size    int64
}

func readOggPage(f *os.File, off int64) (oggPage, error) {
	hdr := make([]byte, 27)
	if _, err := f.ReadAt(hdr, off); err != nil {
		return oggPage{}, err
	}
	if string(hdr[:4]) != "OggS" || hdr[4] != 0 {
		return oggPage{}, errNotOgg
	}
	segs := make([]byte, int(hdr[26]))
	if _, err := f.ReadAt(segs, off+27); err != nil {
		return oggPage{}, err
	}
	var size int64
	for _, s := range segs {
		size += int64(s)
	}
	return oggPage{
		granule: int64(binary.LittleEndian.Uint64(hdr[6:14])),
		serial:  binary.LittleEndian.Uint32(hdr[14:18]),
		segs:    segs,
		dataOff: off + 27 + int64(len(segs)),
		size:    size,
	}, nil
}

// oggPackets is the first want packets of the file's first stream, each kept
// to at most limit bytes. A packet ends at a lacing value under 255, which
// may be pages after it began.
func oggPackets(f *os.File, want, limit int) ([][]byte, uint32, error) {
	first, err := readOggPage(f, 0)
	if err != nil {
		return nil, 0, err
	}
	var packets [][]byte
	var cur []byte
	p, off := first, int64(0)
	for pages := 0; ; pages++ {
		if p.serial == first.serial {
			data := make([]byte, p.size)
			if _, err := f.ReadAt(data, p.dataOff); err != nil && !errors.Is(err, io.EOF) {
				return packets, first.serial, err
			}
			i := 0
			for _, s := range p.segs {
				seg := data[i : i+int(s)]
				i += int(s)
				if room := limit - len(cur); room > 0 {
					if len(seg) > room {
						seg = seg[:room]
					}
					cur = append(cur, seg...)
				}
				if s < 255 {
					packets = append(packets, cur)
					cur = nil
					if len(packets) == want {
						return packets, first.serial, nil
					}
				}
			}
		}
		off = p.dataOff + p.size
		if pages+1 >= maxOggHeaderPages {
			return packets, first.serial, nil
		}
		if p, err = readOggPage(f, off); err != nil {
			return packets, first.serial, nil
		}
	}
}

// readOggComment reads the comment header: Vorbis's second packet, "\x03vorbis"
// and a comment block with a framing bit after it, or Opus's "OpusTags" and the
// same block with none.
func readOggComment(f *os.File) (Tags, error) {
	ps, _, err := oggPackets(f, 2, maxOggCommentBytes)
	if err != nil || len(ps) < 2 {
		return Tags{}, nil
	}
	c := ps[1]
	switch {
	case bytes.HasPrefix(c, []byte("\x03vorbis")):
		return parseVorbisComment(c[7:]), nil
	case bytes.HasPrefix(c, []byte("OpusTags")):
		return parseVorbisComment(c[8:]), nil
	}
	return Tags{}, nil
}

// probeOgg reads the codec from the identification header and the length from
// the last page's granule position: samples at the stream's rate for Vorbis,
// and for Opus always 48 kHz, less the pre-skip the decoder discards.
func probeOgg(f *os.File, size int64) (Probe, error) {
	p := Probe{AudioEnd: size}
	ps, serial, err := oggPackets(f, 1, 64)
	if err != nil || len(ps) == 0 {
		return p, nil
	}
	id := ps[0]
	var rate, preskip int64
	switch {
	case bytes.HasPrefix(id, []byte("\x01vorbis")) && len(id) >= 16:
		p.Codec = "vorbis"
		p.Channels = int(id[11])
		p.SampleRate = int(binary.LittleEndian.Uint32(id[12:16]))
		rate = int64(p.SampleRate)
	case bytes.HasPrefix(id, []byte("OpusHead")) && len(id) >= 16:
		p.Codec = "opus"
		p.Channels = int(id[9])
		preskip = int64(binary.LittleEndian.Uint16(id[10:12]))
		// The rate the source was recorded at, for the grouping engine's
		// "same encode" comparison. Opus itself always decodes at 48 kHz.
		p.SampleRate = int(binary.LittleEndian.Uint32(id[12:16]))
		if p.SampleRate == 0 {
			p.SampleRate = 48000
		}
		rate = 48000
	default:
		return p, nil
	}
	granule, ok := lastGranule(f, size, serial)
	if !ok || rate <= 0 || granule <= preskip {
		return p, nil
	}
	p.DurationSeconds = float64(granule-preskip) / float64(rate)
	p.Bitrate = int(float64(size) * 8 / p.DurationSeconds)
	return p, nil
}

// lastGranule is the granule position of the stream's last page. The last
// page starts within oggPageMax bytes of the end, so that is all that is read.
// -1 is a page on which no packet ends and says nothing; a page before it does.
func lastGranule(f *os.File, size int64, serial uint32) (int64, bool) {
	n := int64(oggPageMax)
	if n > size {
		n = size
	}
	buf := make([]byte, n)
	if _, err := f.ReadAt(buf, size-n); err != nil && !errors.Is(err, io.EOF) {
		return 0, false
	}
	for i := len(buf) - 27; i >= 0; i-- {
		if buf[i] != 'O' || string(buf[i:i+4]) != "OggS" || buf[i+4] != 0 {
			continue
		}
		if binary.LittleEndian.Uint32(buf[i+14:i+18]) != serial {
			continue
		}
		if g := int64(binary.LittleEndian.Uint64(buf[i+6 : i+14])); g >= 0 {
			return g, true
		}
	}
	return 0, false
}
