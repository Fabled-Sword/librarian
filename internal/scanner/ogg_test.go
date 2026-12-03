package scanner

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Ogg Vorbis and Opus read inside: shelved before, with no runtime
// and no author from their files.

// oggStream lays packets out as Ogg pages of at most 255 segments, the way an
// encoder does, and stamps the last page with lastGranule. Every other page
// says -1: no packet it carries ends at a sample count this test cares about.
func oggStream(serial uint32, lastGranule int64, packets ...[]byte) []byte {
	var lacing []byte
	var body []byte
	for _, p := range packets {
		n := len(p)
		for n >= 255 {
			lacing = append(lacing, 255)
			n -= 255
		}
		lacing = append(lacing, byte(n))
		body = append(body, p...)
	}
	var out bytes.Buffer
	seq := uint32(0)
	for len(lacing) > 0 {
		k := min(255, len(lacing))
		segs := lacing[:k]
		lacing = lacing[k:]
		size := 0
		for _, s := range segs {
			size += int(s)
		}
		granule := int64(-1)
		if len(lacing) == 0 {
			granule = lastGranule
		}
		hdr := make([]byte, 27)
		copy(hdr, "OggS")
		binary.LittleEndian.PutUint64(hdr[6:14], uint64(granule))
		binary.LittleEndian.PutUint32(hdr[14:18], serial)
		binary.LittleEndian.PutUint32(hdr[18:22], seq)
		hdr[26] = byte(len(segs))
		out.Write(hdr)
		out.Write(segs)
		out.Write(body[:size])
		body = body[size:]
		seq++
	}
	return out.Bytes()
}

func vorbisComment(fields ...string) []byte {
	var b bytes.Buffer
	le := func(n int) { _ = binary.Write(&b, binary.LittleEndian, uint32(n)) }
	le(len("test"))
	b.WriteString("test")
	le(len(fields))
	for _, f := range fields {
		le(len(f))
		b.WriteString(f)
	}
	return b.Bytes()
}

func probeOf(t *testing.T, p string) Probe {
	t.Helper()
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	info, _ := f.Stat()
	pr, err := probeFile(f, info.Size(), filepath.Ext(p))
	if err != nil {
		t.Fatal(err)
	}
	return pr
}

func TestAnOggVorbisBookStatesItsTagsAndItsLength(t *testing.T) {
	ident := make([]byte, 30)
	copy(ident, "\x01vorbis")
	ident[11] = 2
	binary.LittleEndian.PutUint32(ident[12:16], 44100)
	comment := append([]byte("\x03vorbis"), vorbisComment(
		"TITLE=Chapter 1", "ALBUM=The Outlaw of Torn", "ARTIST=Edgar Rice Burroughs", "TRACKNUMBER=1")...)
	comment = append(comment, 1) // the framing bit
	setup := append([]byte("\x05vorbis"), make([]byte, 40)...)
	audio := make([]byte, 4000)
	p := writeTemp(t, "01.ogg", oggStream(7, 44100*3600, ident, comment, setup, audio))

	tags := tagsOf(t, p)
	if tags.Album != "The Outlaw of Torn" || tags.Artist != "Edgar Rice Burroughs" || tags.Track != "1" {
		t.Errorf("tags = %+v", tags)
	}
	if w := WitnessOf(".ogg", tags); w.Title != "The Outlaw of Torn" || len(w.Authors) == 0 {
		t.Errorf("witness = %+v, want the album and its author", w)
	}
	pr := probeOf(t, p)
	if pr.Codec != "vorbis" || pr.SampleRate != 44100 || pr.Channels != 2 || pr.DurationSeconds != 3600 {
		t.Errorf("probe = %+v, want vorbis 44.1 kHz stereo, one hour", pr)
	}
	if pr.Bitrate <= 0 {
		t.Errorf("bitrate = %d", pr.Bitrate)
	}
	// The fingerprint still spans the whole file, as it did before there was
	// a reader: moving it would read to the next scan as different audio.
	if info, _ := os.Stat(p); pr.AudioOffset != 0 || pr.AudioEnd != info.Size() {
		t.Errorf("bounds %d..%d, want the whole file", pr.AudioOffset, pr.AudioEnd)
	}
}

func TestAnOpusBookStatesItsTagsAndItsLengthPastThePreSkip(t *testing.T) {
	head := make([]byte, 19)
	copy(head, "OpusHead")
	head[8] = 1
	head[9] = 1
	binary.LittleEndian.PutUint16(head[10:12], 312)
	binary.LittleEndian.PutUint32(head[12:16], 44100)
	// A cover big enough to carry the comment packet across pages, AFTER the
	// fields a book is known by — which is where encoders put it.
	cover := "METADATA_BLOCK_PICTURE=" + strings.Repeat("A", 70000)
	tags := append([]byte("OpusTags"), vorbisComment("ALBUM=Rilla of Ingleside", "ARTIST=L. M. Montgomery", cover)...)
	p := writeTemp(t, "book.opus", oggStream(9, 48000*60+312, head, tags, make([]byte, 2000)))

	if got := tagsOf(t, p); got.Album != "Rilla of Ingleside" || got.Artist != "L. M. Montgomery" {
		t.Errorf("tags = %+v", got)
	}
	pr := probeOf(t, p)
	if pr.Codec != "opus" || pr.DurationSeconds != 60 || pr.Channels != 1 || pr.SampleRate != 44100 {
		t.Errorf("probe = %+v, want opus mono, 60 s from a 48 kHz granule less 312 samples", pr)
	}
}

func TestAFileThatIsNotOggIsReadAsNothing(t *testing.T) {
	p := writeTemp(t, "fake.ogg", []byte("ID3 not an ogg at all, just bytes"))
	if got := tagsOf(t, p); !got.empty() {
		t.Errorf("tags = %+v, want none", got)
	}
	if pr := probeOf(t, p); pr.Codec != "" || pr.DurationSeconds != 0 {
		t.Errorf("probe = %+v, want nothing guessed", pr)
	}
}

// AZW is the MOBI container under Amazon's older name: read as one, and
// counted as a book to read by the walk.
func TestAnAZWIsReadAsTheMOBIItIs(t *testing.T) {
	p := writeMOBI(t, t.TempDir(), "The Outlaw of Torn.azw", "The Outlaw of Torn", 65001, map[uint32][]string{100: {"Edgar Rice Burroughs"}})
	got := tagsOf(t, p)
	if got.Title != "The Outlaw of Torn" || got.Artist != "Edgar Rice Burroughs" {
		t.Errorf("tags = %+v", got)
	}
	if w := WitnessOf(".azw", got); w.Title != "The Outlaw of Torn" {
		t.Errorf("witness title = %q, want the book's own", w.Title)
	}
	if !EbookExtensions[".azw"] {
		t.Error("the walk does not count .azw as a book")
	}
}
