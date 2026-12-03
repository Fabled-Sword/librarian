package scanner

import (
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Fabled-Sword/librarian/internal/grouping"
)

// ---------------------------------------------------------------- builders

func syncsafeBytes(n int) []byte {
	return []byte{
		byte(n >> 21 & 0x7f), byte(n >> 14 & 0x7f),
		byte(n >> 7 & 0x7f), byte(n & 0x7f),
	}
}

// id3v2RawFrame builds a v2.4 frame around an arbitrary payload: id, syncsafe
// size, two flag bytes, body.
func id3v2RawFrame(id string, payload []byte) []byte {
	out := []byte(id)
	out = append(out, syncsafeBytes(len(payload))...)
	out = append(out, 0, 0)
	return append(out, payload...)
}

// id3v2Frame builds a v2.4 text frame with UTF-8 encoding.
func id3v2Frame(id, value string) []byte {
	return id3v2RawFrame(id, append([]byte{3}, []byte(value)...))
}

// id3v2Block wraps frames in a header, optionally with a footer.
func id3v2Block(frames []byte, footer bool) []byte {
	flags := byte(0)
	if footer {
		flags |= 0x10
	}
	head := []byte{'I', 'D', '3', 4, 0, flags}
	head = append(head, syncsafeBytes(len(frames))...)
	out := append(head, frames...)
	if footer {
		f := []byte{'3', 'D', 'I', 4, 0, flags}
		f = append(f, syncsafeBytes(len(frames))...)
		out = append(out, f...)
	}
	return out
}

// mp3FrameHeader is a valid MPEG1 Layer III header: 128 kbps, 44100 Hz, stereo.
func mp3FrameHeader() []byte { return []byte{0xFF, 0xFB, 0x90, 0x00} }

func id3v1Block(title, artist, album string, track byte) []byte {
	b := make([]byte, 128)
	copy(b[0:3], "TAG")
	copy(b[3:33], title)
	copy(b[33:63], artist)
	copy(b[63:93], album)
	copy(b[93:97], "2013")
	b[125] = 0
	b[126] = track
	return b
}

// albumMP3 is the smallest file the walk reads as an audiobook part: an ID3v2
// album tag, one MPEG frame header, and payload enough to probe.
func albumMP3(album string) []byte {
	body := append(id3v2Block(id3v2Frame("TALB", album), false), mp3FrameHeader()...)
	return append(body, make([]byte, 2048)...)
}

// settle dates everything under dir an hour back, past MinSettleAge, so the
// walk takes the files as finished copies rather than ones still arriving.
func settle(dir string) {
	past := time.Now().Add(-time.Hour)
	_ = filepath.Walk(dir, func(p string, _ os.FileInfo, _ error) error {
		return os.Chtimes(p, past, past)
	})
}

func writeTemp(t *testing.T, name string, parts ...[]byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	var b []byte
	for _, part := range parts {
		b = append(b, part...)
	}
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return p
}

func open(t *testing.T, path string) (*os.File, int64) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { f.Close() })
	info, err := f.Stat()
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	return f, info.Size()
}

// ---------------------------------------------------------------- tags

func TestID3v2Tags(t *testing.T) {
	frames := append(id3v2Frame("TIT2", "Chapter 1.1"), id3v2Frame("TALB", "The Beasts of Tarzan")...)
	frames = append(frames, id3v2Frame("TRCK", "02")...)
	path := writeTemp(t, "a.mp3", id3v2Block(frames, false), mp3FrameHeader(), make([]byte, 512))

	f, size := open(t, path)
	tags, err := readTags(f, size, ".mp3")
	if err != nil {
		t.Fatalf("readTags: %v", err)
	}
	if tags.Title != "Chapter 1.1" || tags.Album != "The Beasts of Tarzan" || tags.Track != "02" {
		t.Fatalf("got %+v", tags)
	}
	if tags.Source != "id3v2" {
		t.Errorf("source = %q, want id3v2", tags.Source)
	}
}

// TestID3v2FooterMovesTheAudioOffset guards the flag that, missed, puts the
// audio offset 10 bytes early and silently changes the fingerprint of every
// file written by a tagger that emits footers.
func TestID3v2FooterMovesTheAudioOffset(t *testing.T) {
	frames := id3v2Frame("TIT2", "x")
	plain := writeTemp(t, "plain.mp3", id3v2Block(frames, false), mp3FrameHeader())
	footed := writeTemp(t, "footed.mp3", id3v2Block(frames, true), mp3FrameHeader())

	pf, _ := open(t, plain)
	ff, _ := open(t, footed)
	pSpan, _, _ := id3v2Span(pf)
	fSpan, _, _ := id3v2Span(ff)
	if fSpan != pSpan+10 {
		t.Fatalf("footer span = %d, want %d (plain %d + 10)", fSpan, pSpan+10, pSpan)
	}
}

// TestID3v1OnlyIsNotUntagged is the trailer-only case: tags
// live ONLY in the 128-byte trailer, and a v2-only reader calls the directory
// untagged and drops to filenames for nothing.
func TestID3v1OnlyIsNotUntagged(t *testing.T) {
	path := writeTemp(t, "v1.mp3", mp3FrameHeader(), make([]byte, 4096),
		id3v1Block("Looking Backward", "Edward Bellamy", "Looking Backward", 7))

	f, size := open(t, path)
	tags, err := readTags(f, size, ".mp3")
	if err != nil {
		t.Fatalf("readTags: %v", err)
	}
	if tags.Album != "Looking Backward" || tags.Track != "7" {
		t.Fatalf("got %+v", tags)
	}
	if tags.Source != "id3v1" {
		t.Errorf("source = %q, want id3v1", tags.Source)
	}
}

// TestVorbisTrackNumber: VORBIS_COMMENT spells the track tracknumber/tracktotal,
// not TRCK, and a FLAC book without it loses its track-number evidence.
func TestVorbisTrackNumber(t *testing.T) {
	comments := []string{
		"ALBUM=The Hunting of the Snark", "TITLE=The Hunting of the Snark",
		"TRACKNUMBER=01", "TRACKTOTAL=5", "COMPOSER=Morgan  Ash",
	}
	var body []byte
	vendor := []byte("test")
	body = binary.LittleEndian.AppendUint32(body, uint32(len(vendor)))
	body = append(body, vendor...)
	body = binary.LittleEndian.AppendUint32(body, uint32(len(comments)))
	for _, c := range comments {
		body = binary.LittleEndian.AppendUint32(body, uint32(len(c)))
		body = append(body, c...)
	}
	// STREAMINFO (type 0, 34 bytes) then VORBIS_COMMENT (type 4, last).
	si := make([]byte, 34)
	si[10], si[11], si[12] = 0x0A, 0xC4, 0x42 // 44100 Hz, 2 channels
	si[13], si[14], si[15], si[16], si[17] = 0, 0, 0x0A, 0xFC, 0x00

	var flac []byte
	flac = append(flac, 'f', 'L', 'a', 'C')
	flac = append(flac, 0, 0, 0, 34)
	flac = append(flac, si...)
	flac = append(flac, 0x84, byte(len(body)>>16), byte(len(body)>>8), byte(len(body)))
	flac = append(flac, body...)
	path := writeTemp(t, "a.flac", flac, make([]byte, 256))

	f, size := open(t, path)
	tags, err := readTags(f, size, ".flac")
	if err != nil {
		t.Fatalf("readTags: %v", err)
	}
	if tags.Track != "01/5" {
		t.Fatalf("track = %q, want %q", tags.Track, "01/5")
	}
	if tags.Album != "The Hunting of the Snark" {
		t.Errorf("album = %q", tags.Album)
	}
}

// ---------------------------------------------------------------- fingerprint

// TestStreamHashExcludesTags is the property the whole audio fingerprint exists
// for.
//
// Two files with identical audio and different tags: one carries an ID3v1
// trailer the other lacks, exactly as the two copies of The Beasts of Tarzan do on every
// one of 140 files. Whole-file hashes must differ; stream hashes must match.
func TestStreamHashExcludesTags(t *testing.T) {
	audio := make([]byte, 8192)
	for i := range audio {
		audio[i] = byte(i * 7)
	}
	frames := id3v2Frame("TALB", "The Beasts of Tarzan")
	a := writeTemp(t, "a.mp3", id3v2Block(frames, false), mp3FrameHeader(), audio)
	b := writeTemp(t, "b.mp3", id3v2Block(frames, false), mp3FrameHeader(), audio,
		id3v1Block("The Beasts of Tarzan", "Burroughs", "The Beasts of Tarzan", 1))

	ma, err := ReadFile(a, filepath.Dir(a), Options{})
	if err != nil {
		t.Fatalf("read a: %v", err)
	}
	mb, err := ReadFile(b, filepath.Dir(b), Options{})
	if err != nil {
		t.Fatalf("read b: %v", err)
	}

	if mb.SizeBytes-ma.SizeBytes != 128 {
		t.Fatalf("sizes differ by %d, want exactly 128", mb.SizeBytes-ma.SizeBytes)
	}
	if ma.ContentHash == mb.ContentHash {
		t.Error("whole-file hashes matched; the fixture is not exercising the case")
	}
	if ma.StreamHash == "" || mb.StreamHash == "" {
		t.Fatalf("stream hash missing: a=%q b=%q", ma.StreamHash, mb.StreamHash)
	}
	if ma.StreamHash != mb.StreamHash {
		t.Errorf("stream hashes differ:\n  a=%s (offset %d..%d)\n  b=%s (offset %d..%d)",
			ma.StreamHash, ma.Probe.AudioOffset, ma.Probe.AudioEnd,
			mb.StreamHash, mb.Probe.AudioOffset, mb.Probe.AudioEnd)
	}
}

// TestStreamHashBoundedByTrailerOnShortFiles is the extractor's own bug,
// reproduced so it cannot come back: a file SHORTER than the read window must
// still stop before its ID3v1 trailer. It made one The Beasts of Tarzan file in six hash
// differently while the other five matched.
func TestStreamHashBoundedByTrailerOnShortFiles(t *testing.T) {
	audio := make([]byte, 64) // deliberately tiny
	frames := id3v2Frame("TALB", "x")
	a := writeTemp(t, "short_a.mp3", id3v2Block(frames, false), mp3FrameHeader(), audio)
	b := writeTemp(t, "short_b.mp3", id3v2Block(frames, false), mp3FrameHeader(), audio,
		id3v1Block("t", "a", "x", 1))

	ma, _ := ReadFile(a, filepath.Dir(a), Options{})
	mb, _ := ReadFile(b, filepath.Dir(b), Options{})
	if ma.StreamHash != mb.StreamHash {
		t.Errorf("short-file stream hashes differ — the trailer was included:\n  a end=%d size=%d\n  b end=%d size=%d",
			ma.Probe.AudioEnd, ma.SizeBytes, mb.Probe.AudioEnd, mb.SizeBytes)
	}
}

// ---------------------------------------------------------------- probe

func TestProbeMP3CBR(t *testing.T) {
	// 128 kbps CBR: 128000 bytes of frames is exactly 8 seconds.
	audio := make([]byte, 128000)
	copy(audio, mp3FrameHeader())
	path := writeTemp(t, "cbr.mp3", audio)

	f, size := open(t, path)
	p, err := probeFile(f, size, ".mp3")
	if err != nil {
		t.Fatalf("probe: %v", err)
	}
	if p.SampleRate != 44100 || p.Channels != 2 {
		t.Errorf("sampleRate=%d channels=%d", p.SampleRate, p.Channels)
	}
	if p.DurationSeconds < 7.5 || p.DurationSeconds > 8.5 {
		t.Errorf("duration = %.2fs, want about 8s", p.DurationSeconds)
	}
}

// xingMP3 builds a 128 kbps CBR file whose Xing header CLAIMS `frames`.
//
// mp3FrameHeader is MPEG-1 Layer III stereo, so the side info is 32 bytes and
// the tag sits immediately after it.
func xingMP3(frames uint32, total int) []byte {
	audio := make([]byte, total)
	copy(audio, mp3FrameHeader())
	copy(audio[4+32:], "Xing")
	binary.BigEndian.PutUint32(audio[4+32+4:], 0x0001) // flag: frame count present
	binary.BigEndian.PutUint32(audio[4+32+8:], frames)
	return audio
}

// A stated frame count is a claim, and files make false ones. A file cut from
// a longer recording can carry the whole source's Xing header on its first
// chunk, or a header too short for its bytes; believed, either puts a book's
// runtime out by hours. So the count is believed only when the bytes can hold
// it: the average it implies must sit between the frame table's 32 kbps floor
// and half again over its 320 kbps top (a trailer the audio range still holds
// can carry an honest count past the top). Anything else falls back to the CBR
// estimate, about 8s for these 128,000 bytes.
//
// The floor is the table's minimum rather than anything cleverer: most
// audiobook MP3s are VBR, and a guard that distrusted surprising averages
// would drop them to an estimate that can be wrong by tens of minutes.
func TestProbeMP3BelievesAFrameCountOnlyWhenTheBytesCanHoldIt(t *testing.T) {
	for _, c := range []struct {
		name         string
		frames       uint32
		lo, hi       float64
		estimatedCBR bool
	}{
		// 26,122s over 128,000 bytes is 39 bits a second.
		{"a count the bytes cannot hold", 1_000_000, 7.5, 8.5, true},
		// 0.52s over 128,000 bytes is 1,960 kbps.
		{"a count too short for the bytes", 20, 7.5, 8.5, true},
		// 3.13s is a 327 kbps average: past the top, inside the allowance.
		{"a count just past the table top", 120, 3.0, 3.3, false},
		// 5.22s is a 196 kbps average, an ordinary VBR figure, and far enough
		// from the 8s estimate to tell which path answered.
		{"a plausible VBR count", 200, 5.0, 5.5, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, size := open(t, writeTemp(t, "xing.mp3", xingMP3(c.frames, 128000)))
			p, err := probeFile(f, size, ".mp3")
			if err != nil {
				t.Fatalf("probe: %v", err)
			}
			if p.DurationSeconds < c.lo || p.DurationSeconds > c.hi {
				t.Errorf("duration = %.2fs, want %.1f–%.1fs", p.DurationSeconds, c.lo, c.hi)
			}
			if c.estimatedCBR && p.Bitrate > 320000 {
				t.Errorf("bitrate = %d, more than MPEG-1 Layer III can carry", p.Bitrate)
			}
		})
	}
}

// ---------------------------------------------------------------- walk

func TestScanRootGroupsByDirectory(t *testing.T) {
	root := t.TempDir()
	book := filepath.Join(root, "Author", "Book (2013)")
	if err := os.MkdirAll(book, 0o755); err != nil {
		t.Fatal(err)
	}
	frames := append(id3v2Frame("TALB", "Book"), id3v2Frame("TRCK", "1/2")...)
	body := append(id3v2Block(frames, false), mp3FrameHeader()...)
	body = append(body, make([]byte, 2048)...)
	// Deliberately out of lexical order: (10) sorts before (2) as a string.
	for _, n := range []string{"Book (10).mp3", "Book (2).mp3"} {
		if err := os.WriteFile(filepath.Join(book, n), body, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(book, "cover.jpg"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(book, "metadata.json"),
		[]byte(`{"title":"Book","authors":["A"],"chapters":[{"start":0,"end":60},{"start":60,"end":120}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	settle(book)

	dirs, err := ScanRoot(context.Background(), root, Options{Format: "audiobook"})
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(dirs) != 1 {
		t.Fatalf("got %d directories, want 1: %+v", len(dirs), dirs)
	}
	d := dirs[0]
	if len(d.Audio) != 2 {
		t.Fatalf("got %d audio files, want 2", len(d.Audio))
	}
	// Natural order, which is the whole point: (2) before (10).
	if d.Audio[0].RelPath >= d.Audio[1].RelPath {
		t.Logf("lexically %q >= %q, as expected", d.Audio[0].RelPath, d.Audio[1].RelPath)
	}
	if !strings.Contains(d.Audio[0].RelPath, "(2).mp3") {
		t.Errorf("first file is %q, want the one numbered 2", d.Audio[0].RelPath)
	}
	if d.Sidecar == nil || d.Sidecar.StatedRuntime(len(d.Audio)) != 120 {
		t.Errorf("sidecar runtime = %v, want 120", d.Sidecar.StatedRuntime(len(d.Audio)))
	}
	if len(d.OtherFiles) != 1 || d.OtherFiles[0] != "cover.jpg" {
		t.Errorf("other files = %v", d.OtherFiles)
	}

	c := d.Candidate()
	if c.StatedRuntimeSeconds != 120 || len(c.Files) != 2 {
		t.Errorf("candidate = %+v", c)
	}
}

// TestSettlingFilesAreSkipped guards the arrival race: another tool copies a
// file into place, a scan arrives mid-write, and the scanner hashes a truncated
// file. That hash then becomes the file's permanent identity.
func TestSettlingFilesAreSkipped(t *testing.T) {
	root := t.TempDir()
	book := filepath.Join(root, "Author", "Book")
	if err := os.MkdirAll(book, 0o755); err != nil {
		t.Fatal(err)
	}
	body := append(id3v2Block(id3v2Frame("TALB", "B"), false), mp3FrameHeader()...)
	if err := os.WriteFile(filepath.Join(book, "new.mp3"), body, 0o644); err != nil {
		t.Fatal(err)
	}
	dirs, err := ScanRoot(context.Background(), root,
		Options{Format: "audiobook", MinSettleAge: time.Hour})
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	for _, d := range dirs {
		if len(d.Audio) != 0 {
			t.Errorf("a file written moments ago was ingested: %+v", d.Audio)
		}
		found := false
		for _, w := range d.Warnings {
			if strings.Contains(w, "still settling") {
				found = true
			}
		}
		if !found {
			t.Errorf("no settling warning in %v", d.Warnings)
		}
	}
}

// TestGhostDirectoryReported: a sidecar and a cover with no book behind them
// is reported, not catalogued.
func TestGhostDirectoryReported(t *testing.T) {
	root := t.TempDir()
	ghost := filepath.Join(root, "Author", "The Outlaw of Torn (Draft version)")
	if err := os.MkdirAll(ghost, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ghost, "metadata.json"),
		[]byte(`{"title":"The Outlaw of Torn"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	dirs, err := ScanRoot(context.Background(), root, Options{Format: "ebook"})
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(dirs) != 1 {
		t.Fatalf("a ghost must still be REPORTED, got %d directories", len(dirs))
	}
	if len(dirs[0].Audio)+len(dirs[0].Ebooks) != 0 {
		t.Error("a ghost has no content files")
	}
	found := false
	for _, w := range dirs[0].Warnings {
		if strings.Contains(w, "ghost entry") {
			found = true
		}
	}
	if !found {
		t.Errorf("no ghost warning: %v", dirs[0].Warnings)
	}
}

// A LYING SIDECAR MUST NOT BECOME THE BOOK'S IDENTITY.
//
// A fair share of ebook sidecars name a
// different book than their own directory. The catalogue already preferred the
// directory; the grouping engine did not, so every folder whose sidecar lied
// took that book's identity — and CandidatePairs then bucketed unrelated books
// together on "same normalised title" and proposed merging them.
func TestSidecarDoesNotOverrideTheDirectoryTitle(t *testing.T) {
	d := DirectoryScan{
		Dir:     "/media/audiobooks/Anne of Avonlea",
		Sidecar: &Sidecar{Title: "The Monster Men", ASIN: "B000THEMONSTERMEN"},
	}

	s := d.Subject(grouping.Assembly{})

	if s.Identity.Title != "Anne of Avonlea" {
		t.Errorf("identity title is %q, want the directory name", s.Identity.Title)
	}
	// The identifier goes too. A sidecar naming a different novel carries that
	// novel's ASIN, and an identifier merges harder than a title does.
	if s.Identity.ASIN != "" {
		t.Errorf("kept ASIN %q from a sidecar about a different book", s.Identity.ASIN)
	}
}

func TestAnAgreeingSidecarKeepsItsIdentifiers(t *testing.T) {
	d := DirectoryScan{
		Dir: "/media/audiobooks/The Monster Men",
		// Edition suffixes must not count as disagreement — NormalizeTitle
		// strips them, which is why it is used for the comparison.
		Sidecar: &Sidecar{Title: "The Monster Men (Unabridged)", ASIN: "B0FAKE0007", ISBN: "9780000000217"},
	}

	s := d.Subject(grouping.Assembly{})

	if s.Identity.Title != "The Monster Men" {
		t.Errorf("identity title is %q", s.Identity.Title)
	}
	if s.Identity.ASIN != "B0FAKE0007" || s.Identity.ISBN != "9780000000217" {
		t.Errorf("dropped identifiers from a sidecar that agrees: %+v", s.Identity)
	}
}

// An untitled sidecar contradicts nothing, so its identifiers are still worth
// having — the check is for sidecars that name a DIFFERENT book, not for every
// sidecar that is incomplete.
func TestAnUntitledSidecarIsStillTrusted(t *testing.T) {
	d := DirectoryScan{
		Dir:     "/media/audiobooks/The Outlaw of Torn",
		Sidecar: &Sidecar{ASIN: "B0FAKE0005"},
	}

	s := d.Subject(grouping.Assembly{})

	if s.Identity.Title != "The Outlaw of Torn" || s.Identity.ASIN != "B0FAKE0005" {
		t.Errorf("got %+v", s.Identity)
	}
}

// A FILED DIRECTORY NAME. Libraries file directories as "N - Title (Year)", not
// as a clean "The Monster Men", and a check that compared the raw folder name
// with the sidecar's title would reject nearly every sidecar it was written to
// trust, and with it every sidecar's ASIN and ISBN.
func TestAFiledDirectoryNameStillMatchesItsSidecar(t *testing.T) {
	d := DirectoryScan{
		Dir:     "/media/audiobooks/Edgar Rice Burroughs/The Monster Men/1 - The Monster Men (2012)",
		Sidecar: &Sidecar{Title: "The Monster Men", ASIN: "B0FAKE0007"},
	}

	s := d.Subject(grouping.Assembly{})

	if s.Identity.ASIN != "B0FAKE0007" {
		t.Errorf("dropped the ASIN of an honest sidecar because the directory carries "+
			"a series position and a year: %+v", s.Identity)
	}
	// And the identity title is the BOOK, not the folder. This assertion used
	// to say the opposite — that the filed name came through unchanged —
	// because the stripping was comparison-only when it was written. Leaving
	// the decoration on is what sorted the shelf by leading digit and what put
	// "1 - The Monster Men (2007)" and "1 - The Monster Men (2012)" in different pairing
	// buckets, so the two recordings of one book were never offered as a pair.
	if s.Identity.Title != "The Monster Men" {
		t.Errorf("identity title is %q, want the book rather than the folder", s.Identity.Title)
	}
}

// The catalogue and the grouping engine must derive the title the same way.
// DirTitle answers "where was this put"; BookTitle answers "what is this
// book". Both are needed and they are not the same string.
func TestBookTitleDropsTheFiling(t *testing.T) {
	for dir, want := range map[string]string{
		"/media/audiobooks/Edgar Rice Burroughs/The Monster Men/1 - The Monster Men (2012)":  "The Monster Men",
		"/media/audiobooks/Jack London/The Call of the Wild/1 - The Call of the Wild (2007)": "The Call of the Wild",
		"/a/0.3; 3.4; 3.5 - Doctor Ox and Other Stories, Volume 2 (2015)":                    "Doctor Ox and Other Stories, Volume 2",
		// No decoration to remove.
		"/media/audiobooks/The Outlaw of Torn": "The Outlaw of Torn",
		// A series RANGE, which must not split at its own hyphen.
		"/a/1-2 - Professor Challenger (2018)": "Professor Challenger",
		// The EDITION comes off too: editions of one book share a title, and
		// "GraphicAudio" is what tells them apart, so it is not part of the
		// title and the shelf does not show it as one.
		"/a/1 - Sylvie and Bruno's Fairy Garden - GraphicAudio (2021)": "Sylvie and Bruno's Fairy Garden",
	} {
		if got := (DirectoryScan{Dir: dir}).BookTitle(); got != want {
			t.Errorf("BookTitle(%q) = %q, want %q", dir, got, want)
		}
	}
}

// TestTheEditionMovedRatherThanVanished is the other half of the change above,
// and the half that matters.
//
// Dropping a decoration from the title is only correct if the decoration ended
// up somewhere. A title that quietly loses "GraphicAudio" and stores it nowhere
// has destroyed the one thing distinguishing three editions of one book — the
// exact failure the round-trip guard exists to prevent, arriving through a
// different door.
func TestTheEditionMovedRatherThanVanished(t *testing.T) {
	d := DirectoryScan{Dir: "/a/1 - Sylvie and Bruno's Fairy Garden - GraphicAudio (2021)"}
	n := d.BookName()
	if n.Edition != "GraphicAudio" {
		t.Errorf("edition = %q, want GraphicAudio — the title dropped it and nothing caught it", n.Edition)
	}
	if n.Year != "2021" || n.Position != "1" {
		t.Errorf("position/year = %q/%q, want 1/2021", n.Position, n.Year)
	}

	// And the part, which is the other component with a column of its own.
	p := DirectoryScan{Dir: "/a/The Monster Men (1 of 3) [Dramatized Adaptation]"}.BookName()
	if i, c := p.PartNumbers(); i != 1 || c != 3 {
		t.Errorf("part = %d of %d, want 1 of 3", i, c)
	}
	if p.Edition != "Dramatized Adaptation" {
		t.Errorf("edition = %q, want Dramatized Adaptation", p.Edition)
	}
}

func TestDirTitleIsJustTheFolderName(t *testing.T) {
	for dir, want := range map[string]string{
		"/media/audiobooks/1 - The Monster Men (2007)": "1 - The Monster Men (2007)",
		"/a/b/The Outlaw of Torn":                      "The Outlaw of Torn",
		"The Outlaw of Torn":                           "The Outlaw of Torn",
	} {
		if got := (DirectoryScan{Dir: dir}).DirTitle(); got != want {
			t.Errorf("DirTitle(%q) = %q, want %q", dir, got, want)
		}
	}
}

// testMP3 is the same shape the other ScanRoot tests build: an ID3v2 block, a
// valid MPEG1 Layer III frame header, and enough payload to probe.
func testMP3() []byte {
	frames := append(id3v2Frame("TALB", "Book"), id3v2Frame("TRCK", "1/2")...)
	body := append(id3v2Block(frames, false), mp3FrameHeader()...)
	return append(body, make([]byte, 4096)...)
}

// THE INCREMENTAL SCAN, asserted as the ABSENCE of work.
//
// The whole point is that the file is not read through, and that is invisible
// in any output — so the test counts what KnownHashes was asked and proves the
// hashes came back from it rather than from the disk.
func TestKnownHashesAreReusedInsteadOfRehashing(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "01.mp3")
	if err := os.WriteFile(path, testMP3(), 0o644); err != nil {
		t.Fatal(err)
	}
	// Older than the settle window, or the walk refuses it as still being
	// written.
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}

	asked := 0
	opt := Options{
		Format: "audiobook",
		KnownHashes: func(p string, size int64, mtime time.Time) (string, string, bool) {
			asked++
			return "content-from-the-database", "stream-from-the-database", true
		},
	}

	dirs, err := ScanRoot(context.Background(), dir, opt)
	if err != nil {
		t.Fatal(err)
	}
	if len(dirs) != 1 || len(dirs[0].Audio) != 1 {
		t.Fatalf("expected one directory with one file, got %d", len(dirs))
	}
	if asked != 1 {
		t.Errorf("KnownHashes asked %d times, want 1", asked)
	}

	got := dirs[0].Audio[0]
	if got.ContentHash != "content-from-the-database" || got.StreamHash != "stream-from-the-database" {
		t.Errorf("hashed the file instead of reusing: %+v", got)
	}
	// Tags and probe are still read — that is the half that must NOT be
	// skipped, because grouping decides on them.
	if got.Probe.DurationSeconds <= 0 {
		t.Error("probe was skipped; grouping would lose its runtime cross-check")
	}
}

func TestAnUnknownFileIsStillHashed(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "01.mp3")
	if err := os.WriteFile(path, testMP3(), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}

	opt := Options{
		Format: "audiobook",
		// Says "I do not know this one" — a changed or moved file.
		KnownHashes: func(string, int64, time.Time) (string, string, bool) {
			return "", "", false
		},
	}

	dirs, err := ScanRoot(context.Background(), dir, opt)
	if err != nil {
		t.Fatal(err)
	}
	if dirs[0].Audio[0].ContentHash == "" {
		t.Error("a file the caller does not recognise must be hashed")
	}
}

// The precision trap. A filesystem reports nanoseconds and Postgres keeps
// microseconds, so a round-tripped mtime must still compare equal — otherwise
// nothing is ever skipped and the feature silently does nothing.
func TestMtimeEqualIgnoresSubMicrosecondDrift(t *testing.T) {
	fromDisk := time.Date(2026, 9, 5, 12, 0, 0, 123456789, time.UTC)
	fromDatabase := time.Date(2026, 9, 5, 12, 0, 0, 123456000, time.UTC)

	if !MtimeEqual(fromDisk, fromDatabase) {
		t.Error("nanosecond drift defeated the comparison; nothing would ever be skipped")
	}
	// A real edit still registers.
	if MtimeEqual(fromDisk, fromDisk.Add(time.Second)) {
		t.Error("a one-second difference must not compare equal")
	}
}

// Every image is COLLECTED; only a well-named one is CHOSEN. The two lists
// exist because picking the wrong jacket unattended is worse than picking
// none, while never offering the alternatives means a wrong pick can never be
// corrected — see imageRank.
func TestScanRootOffersEveryImageAndChoosesOnlyANamedOne(t *testing.T) {
	frames := append(id3v2Frame("TALB", "Book"), id3v2Frame("TRCK", "1/1")...)
	body := append(id3v2Block(frames, false), mp3FrameHeader()...)
	body = append(body, make([]byte, 2048)...)

	build := func(t *testing.T, images ...string) DirectoryScan {
		t.Helper()
		root := t.TempDir()
		book := filepath.Join(root, "Author", "Book (2013)")
		if err := os.MkdirAll(book, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(book, "Book.mp3"), body, 0o644); err != nil {
			t.Fatal(err)
		}
		for _, n := range images {
			if err := os.WriteFile(filepath.Join(book, n), []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		settle(book)
		dirs, err := ScanRoot(context.Background(), root, Options{Format: "audiobook"})
		if err != nil {
			t.Fatalf("scan: %v", err)
		}
		if len(dirs) != 1 {
			t.Fatalf("got %d directories, want 1", len(dirs))
		}
		return dirs[0]
	}

	// Written in an order that is neither the ranked one nor alphabetical, so
	// a pass here cannot be the filesystem handing them back already sorted.
	d := build(t, "zebra.png", "back.jpg", "cover.jpg", "folder.jpg")
	want := []string{"cover.jpg", "folder.jpg", "back.jpg", "zebra.png"}
	if len(d.Images) != len(want) {
		t.Fatalf("collected %v, want %v", d.Images, want)
	}
	for i, w := range want {
		if filepath.Base(d.Images[i]) != w {
			t.Errorf("image %d is %q, want %q (full order %v)", i, filepath.Base(d.Images[i]), w, d.Images)
		}
	}
	if filepath.Base(d.CoverPath) != "cover.jpg" {
		t.Errorf("chose %q, want cover.jpg", d.CoverPath)
	}

	// Nothing well-named: all of it is offered, none of it is chosen. A
	// back cover used unattended is worse than no cover, because no cover
	// falls through to the embedded art.
	d = build(t, "back.jpg", "zebra.png")
	if len(d.Images) != 2 {
		t.Errorf("collected %v, want both images offered", d.Images)
	}
	if d.CoverPath != "" {
		t.Errorf("chose %q; neither of those is safe to choose unwatched", d.CoverPath)
	}
}

// TestAStubChapterListIsNotARuntime.
//
// Audiobookshelf can write a two-chapter stub beside a 39-file rip, or a
// 24-chapter one beside 416 files. Reading the furthest chapter end as the
// book's runtime would turn those stubs into a measurement, and the grouping
// engine would compare real audio against it and ask whether a book that is
// fine is several books in one folder.
func TestAStubChapterListIsNotARuntime(t *testing.T) {
	chapters := func(n int, end float64) *Sidecar {
		s := &Sidecar{}
		for i := 0; i < n; i++ {
			s.Chapters = append(s.Chapters, SidecarChapter{ID: i, End: end})
		}
		return s
	}

	for _, tc := range []struct {
		name    string
		sidecar *Sidecar
		files   int
		want    float64
	}{
		// Both of these were false positives in a real review queue.
		{"the 2-chapter stub beside 39 files of \"14\"", chapters(2, 2399.97), 39, 0},
		{"the 24-chapter stub beside 416 files of The Monster Men", chapters(24, 30572.99), 416, 0},
		// 59 of a self-declared 66 parts. Still a stub, and the honest answer
		// is that we do not know this book's runtime — not a shorter one.
		{"Alice's, 59 chapters across 189 files", chapters(59, 17856), 189, 0},

		// The healthy shapes, which must keep working.
		{"a provider list beside a single-file rip", chapters(30, 45000), 1, 45000},
		{"one chapter per file", chapters(12, 43200), 12, 43200},
		// Exactly at the line: half the files is enough.
		{"half coverage", chapters(6, 3600), 12, 3600},
		{"just under half", chapters(5, 3600), 12, 0},

		{"no sidecar", nil, 3, 0},
		{"no chapters", &Sidecar{}, 3, 0},
	} {
		if got := tc.sidecar.StatedRuntime(tc.files); got != tc.want {
			t.Errorf("%s: StatedRuntime(%d) = %v, want %v", tc.name, tc.files, got, tc.want)
		}
	}
}

// TWO CHAPTER LISTS END TO END STATE NO RUNTIME. The Story Girl's
// sidecar, as read off disk: 28 chapters "001".."028" ending at
// the file's real 64,616s, then "001", "003".."060" running on to 141,844s.
func TestTwoChapterListsJoinedAreNotARuntime(t *testing.T) {
	numbered := func(titles []string, step float64) *Sidecar {
		s := &Sidecar{}
		for i, title := range titles {
			s.Chapters = append(s.Chapters, SidecarChapter{ID: i, Title: title, Start: float64(i) * step, End: float64(i+1) * step})
		}
		return s
	}
	seq := func(from, to int) []string {
		var out []string
		for n := from; n <= to; n++ {
			out = append(out, fmt.Sprintf("%03d", n))
		}
		return out
	}
	joined := append(append(seq(1, 28), "001"), seq(3, 60)...)
	if got := numbered(joined, 1630).StatedRuntime(1); got != 0 {
		t.Errorf("The Story Girl's joined list = %v, want no runtime", got)
	}

	// Falsifiers: one bare-numbered list counts, and so do the shapes that
	// restart a TRAILING number honestly.
	if got := numbered(seq(1, 28), 2307.7).StatedRuntime(1); got == 0 {
		t.Error("one list numbered 001..028 was refused")
	}
	for _, titles := range [][]string{
		{"Part 1", "Chapter 1", "Chapter 2", "Part 2", "Chapter 1", "Chapter 2"},
		{"Opening Credits", "1", "2", "3"},
	} {
		if got := numbered(titles, 600).StatedRuntime(1); got == 0 {
			t.Errorf("%q was refused; only a list of bare numbers that counts again is two lists", titles)
		}
	}
}

// TestTheWalkSortsByWhatAFileIsNotByWhatTheLibraryExpects guards the property
// that makes a misfiled book recoverable at all.
//
// Mp3 files under an EBOOK library are read and hashed regardless of the
// library's format, which is
// the only reason ingest can catalogue the book instead of dropping it — see
// ingest.contentOf. An "optimisation" that skipped the other format's
// extensions here would make that book vanish again with nothing to say so.
func TestTheWalkSortsByWhatAFileIsNotByWhatTheLibraryExpects(t *testing.T) {
	root := t.TempDir()
	book := filepath.Join(root, "E. Nesbit", "Driftwood")
	if err := os.MkdirAll(book, 0o755); err != nil {
		t.Fatal(err)
	}
	body := albumMP3("Driftwood")
	if err := os.WriteFile(filepath.Join(book, "Driftwood (1).mp3"), body, 0o644); err != nil {
		t.Fatal(err)
	}
	settle(book)

	// An EBOOK library, holding audio.
	dirs, err := ScanRoot(context.Background(), root, Options{Format: "ebook"})
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(dirs) != 1 {
		t.Fatalf("got %d directories, want 1", len(dirs))
	}
	d := dirs[0]
	if len(d.Audio) != 1 {
		t.Fatalf("audio files = %d, want 1 — the walk dropped content it read", len(d.Audio))
	}
	if d.Audio[0].ContentHash == "" {
		t.Error("the file was listed but not hashed, so ingest cannot identify it")
	}
	if len(d.Ebooks) != 0 {
		t.Errorf("ebooks = %d, want 0: an mp3 is not an ebook in any library", len(d.Ebooks))
	}
	// No warning per file: the one alert worth raising is ingest's, and it
	// knows the whole directory.
	if len(d.Warnings) != 0 {
		t.Errorf("walk warnings = %v; deciding what this means is ingest's job", d.Warnings)
	}
}

// TestFiledSeriesReadsThePath is the only source of series there is.
//
// Audiobookshelf's sidecars commonly leave `series` empty (`"series": []`).
// What it does write is the directory tree, and every case below is a path
// of that shape.
func TestFiledSeriesReadsThePath(t *testing.T) {
	for _, tc := range []struct{ dir, name, position string }{
		// Author/Series/Book — the usual audiobook layout.
		{"Erckmann-Chatrian/Romans Nationaux/7 - The Polish Jew (2017)", "Romans Nationaux", "7"},
		{"Jules Verne/Voyages Extraordinaires/3 - From the Earth to the Moon (2018)", "Voyages Extraordinaires", "3"},
		{"Charles Kingsley/The Westward Trilogy/1 - Westward Ho! Westward (2015)",
			"The Westward Trilogy", "1"},

		// Author/Book. An author is not a series.
		{"Abraham Merritt/The Ship of Ishtar", "", ""},
		{"Jules Verne/Five Weeks in a Balloon", "", ""},

		// A shop's shelf label, and the browse index that came with it. Both
		// dropped: 18 is a position in a category listing, not in a series.
		{"Harriet Stowe/Dystopian Fiction (Books)/18 - Uncle Tom's Cabin (2014)", "", ""},
		{"Lewis Carroll/Ecology (Kindle Store)/1 - The Rectory Umbrella (2020)", "", ""},

		// A series that reads like a category and is not.
		{"Erckmann-Chatrian/Romans Nationaux graphic novels/58 - Romans Nationaux (2018)",
			"Romans Nationaux graphic novels", "58"},

		// Filed under a series with no position on the leaf.
		{"H. G. Wells/Tono-Bungay/Kipps", "Tono-Bungay", ""},
	} {
		d := DirectoryScan{Dir: tc.dir}
		name, position := d.FiledSeries()
		if name != tc.name || position != tc.position {
			t.Errorf("FiledSeries(%q) = %q,%q want %q,%q", tc.dir, name, position, tc.name, tc.position)
		}
	}
}

// TestSeriesEntriesPrefersTheSidecar.
//
// The sidecar reaches far more books than the path. An ebook library filed
// flat as Author/Book gives the path reader nothing, so a book's own package
// document is read too, and reaches the EPUBs that carry `calibre:series` or
// belongs-to-collection.
//
// Three sources, in this order, asserted below: sidecar, then the file's own
// metadata, then the path.
func TestSeriesEntriesPrefersTheSidecar(t *testing.T) {
	// A flat ebook path, which the path reader gives nothing for.
	d := DirectoryScan{
		Dir:     "Lewis Carroll/The Man-Eaters of Tsavo",
		Sidecar: &Sidecar{Series: []string{"Sylvie and Bruno #2"}},
	}
	got := d.SeriesEntries()
	if len(got) != 1 || got[0].Name != "Sylvie and Bruno" || got[0].Position != "2" {
		t.Fatalf("SeriesEntries() = %+v, want Sylvie and Bruno #2", got)
	}

	// A book in TWO series, which the sidecar states and the path cannot.
	d.Sidecar.Series = []string{"Alice's Adventures in Wonderland #2", "SF Masterworks #128"}
	if got := d.SeriesEntries(); len(got) != 2 {
		t.Errorf("a book in two series yielded %+v", got)
	}

	// The sidecar wins over the path rather than merging with it: where both
	// exist the path was derived from the sidecar, and adding it back would
	// file the book in one series twice under two spellings.
	d.Dir = "Lewis Carroll/Sylvie and Bruno/2 - The Man-Eaters of Tsavo (1988)"
	d.Sidecar.Series = []string{"Sylvie and Bruno #2"}
	if got := d.SeriesEntries(); len(got) != 1 {
		t.Errorf("sidecar and path were merged: %+v", got)
	}

	// The path is the fallback when the sidecar says nothing.
	d.Sidecar.Series = nil
	got = d.SeriesEntries()
	if len(got) != 1 || got[0].Name != "Sylvie and Bruno" || got[0].Position != "2" {
		t.Errorf("fell back to nothing instead of the path: %+v", got)
	}

	// A store category in the SIDECAR is rejected the same as one in the path,
	// and must not then fall through to the path's copy of the same thing.
	d.Dir = "Harriet Stowe/Dystopian Fiction (Books)/18 - Uncle Tom's Cabin (2014)"
	d.Sidecar.Series = []string{"Dystopian Fiction (Books) #18"}
	if got := d.SeriesEntries(); len(got) != 0 {
		t.Errorf("filed a shop's shelf label as a series: %+v", got)
	}

	// --- and the third source: what the FILE says about itself --------------
	//
	// Every case below rebuilds the fixture rather than mutating the one above,
	// which by now carries a shop label and a three-segment path.
	inSeries := func(series string) MediaFile {
		return MediaFile{
			Path:    "/media/books/Jack London/South Sea Tales/South Sea Tales.epub",
			RelPath: "South Sea Tales.epub",
			Tags:    Tags{Source: "opf", Series: series, SeriesIndex: "7.0"},
		}
	}

	// THE CASE THAT CARRIES THIS CHANGE. A flat Author/Book ebook: the path
	// reader gives nothing, the sidecar says nothing, and until the package
	// document was read this book was in no series at all. Many EPUBs
	// are in exactly this position.
	flat := DirectoryScan{
		Dir:    "Jack London/South Sea Tales",
		Ebooks: []MediaFile{inSeries("South Sea Tales")},
	}
	got = flat.SeriesEntries()
	if len(got) != 1 || got[0].Name != "South Sea Tales" || got[0].Position != "7.0" {
		t.Errorf("the file's own series was ignored: %+v", got)
	}

	// The SIDECAR still wins. Widening this test must not weaken what it
	// originally asserted: where a provider filled the sidecar, that is the
	// better name, and the file's own metadata does not displace it.
	withBoth := flat
	withBoth.Sidecar = &Sidecar{Series: []string{"The Call of the Wild #5"}}
	got = withBoth.SeriesEntries()
	if len(got) != 1 || got[0].Name != "The Call of the Wild" {
		t.Errorf("the file's metadata displaced the sidecar: %+v", got)
	}

	// And the file beats the PATH, for the same reason the sidecar does: a
	// book's own statement outranks what its folder layout implies.
	withPath := DirectoryScan{
		Dir:    "Jack London/The Call of the Wild/5 - The Valley of the Moon (2015)",
		Ebooks: []MediaFile{inSeries("South Sea Tales")},
	}
	got = withPath.SeriesEntries()
	if len(got) != 1 || got[0].Name != "South Sea Tales" {
		t.Errorf("the path displaced the file's own series: %+v", got)
	}

	// Falsifies the three above: a file that states NO series must
	// still fall through to the path, or this change would have replaced one
	// source with another rather than inserting a third.
	silent := DirectoryScan{
		Dir:    "Jack London/The Call of the Wild/5 - The Valley of the Moon (2015)",
		Ebooks: []MediaFile{{RelPath: "x.epub", Tags: Tags{Source: "opf"}}},
	}
	got = silent.SeriesEntries()
	if len(got) != 1 || got[0].Name != "The Call of the Wild" || got[0].Position != "5" {
		t.Errorf("a file stating no series broke the path fallback: %+v", got)
	}
}

// PHANTASMAGORIA, verbatim. Its sidecar states a placeholder echo as the
// series — "ERIES #A" — and as the subtitle; its folder says Sylvie and Bruno, book 3.
// With the placeholder rejected the sidecar offers no series, so the path is
// read, exactly as it is for any book whose sidecar says nothing.
func TestAPlaceholderSeriesFallsThroughToThePath(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "metadata.json")
	body := `{"title":"Phantasmagoria","subtitle":"UBTITLE","series":["ERIES #A"]}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	sc, err := readSidecar(path)
	if err != nil {
		t.Fatal(err)
	}
	if sc.Subtitle != "" {
		t.Errorf("subtitle = %q, want the placeholder cleared", sc.Subtitle)
	}

	d := DirectoryScan{Dir: "Lewis Carroll/Sylvie and Bruno/3 - Phantasmagoria (2024)", Sidecar: sc}
	got := d.SeriesEntries()
	if len(got) != 1 || got[0].Name != "Sylvie and Bruno" || got[0].Position != "3" {
		t.Errorf("SeriesEntries() = %+v, want Sylvie and Bruno #3 from the path", got)
	}

	// Falsifier: a real subtitle is read untouched.
	if err := os.WriteFile(path, []byte(`{"subtitle":"Wandering Through Wonderland One Last Time"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if sc, err := readSidecar(path); err != nil || sc.Subtitle != "Wandering Through Wonderland One Last Time" {
		t.Errorf("a real subtitle was lost: %+v, %v", sc, err)
	}
}

// A dot-directory is machinery, not a book.
//
// THE TWO FAILURES THIS PREVENTS, both a library cataloguing something that
// is not a book:
//
//   - Another tool's STAGING FOLDER inside a library root (`.incoming`), so
//     without this a scan catalogues half-copied files as books, with whatever
//     bitrate and runtime a partial file happens to report.
//   - A SUPERSEDE stages a verified copy beside the one it replaces, so without
//     this a scan racing the swap catalogues the staged copy as a second
//     edition of a book there is exactly one of.
//
// The dot-FILE rule does not cover either: the walk returns on `d.IsDir()`
// before it ever looks at the name, so without this a dotted directory's whole
// subtree would be walked and its audio read.
func TestADotDirectoryIsNotWalked(t *testing.T) {
	root := t.TempDir()
	body := albumMP3("Book")

	write := func(dir, name string) {
		t.Helper()
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), body, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	real := filepath.Join(root, "Author", "Real Book")
	write(real, "Real Book.mp3")
	// A copy still being written, in a dot-folder inside the library root.
	write(filepath.Join(root, ".incoming", "Some Release"), "part.mp3")
	// And a supersede staging directory, nested deeper, beside the book it
	// would replace.
	write(filepath.Join(root, "Author", ".fl-superseding-abc", "Real Book"), "Real Book.mp3")

	settle(root)

	dirs, err := ScanRoot(context.Background(), root, Options{Format: "audiobook"})
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(dirs) != 1 {
		var seen []string
		for _, d := range dirs {
			seen = append(seen, d.Dir)
		}
		t.Fatalf("got %d directories, want only the real book: %v", len(dirs), seen)
	}
	if !strings.Contains(dirs[0].Dir, "Real Book") {
		t.Fatalf("scanned %q, which is not the book", dirs[0].Dir)
	}
}

// A walk of one folder: an import names the folder it filled, and the
// walk reads that folder and nothing else, while still starting at the root
// so the book's place in the tree reads as it does in a whole walk.
func TestAWalkOfOneFolderReadsOnlyThatFolder(t *testing.T) {
	root := t.TempDir()
	write := func(dir, name, album string) {
		t.Helper()
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), albumMP3(album), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	landed := filepath.Join(root, "Author", "Series", "New Book")
	write(landed, "New Book.mp3", "New Book")
	write(filepath.Join(landed, "Disc 2"), "New Book 2.mp3", "New Book")
	write(filepath.Join(root, "Author", "Series", "Old Book"), "Old Book.mp3", "Old Book")
	write(filepath.Join(root, "Author"), "Loose.mp3", "Loose")
	write(filepath.Join(root, "Someone Else", "Their Book"), "Their Book.mp3", "Their Book")
	settle(root)

	var read []string
	dirs, err := ScanRoot(context.Background(), root, Options{Format: "audiobook", Only: []string{landed}})
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	for _, d := range dirs {
		for _, f := range d.Audio {
			read = append(read, f.Path)
		}
	}
	if len(read) != 2 {
		t.Fatalf("read %v, want the two files of the folder that landed", read)
	}
	for _, path := range read {
		if !strings.HasPrefix(path, landed+string(filepath.Separator)) {
			t.Errorf("read %s, outside the folder asked for", path)
		}
	}

	// And with nothing named, the same tree is walked whole.
	all, err := ScanRoot(context.Background(), root, Options{Format: "audiobook"})
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	files := 0
	for _, d := range all {
		files += len(d.Audio)
	}
	if files != 5 {
		t.Fatalf("a whole walk read %d files, want 5", files)
	}
}

func TestALibraryRootMayItselfBeHidden(t *testing.T) {
	// A root is scanned whatever it is called. Skipping it by name would walk
	// nothing and report a clean scan — a library that silently stays empty,
	// which is far worse than one that refuses.
	parent := t.TempDir()
	root := filepath.Join(parent, ".private-library")
	book := filepath.Join(root, "Author", "Book")
	if err := os.MkdirAll(book, 0o755); err != nil {
		t.Fatal(err)
	}
	body := albumMP3("Book")
	if err := os.WriteFile(filepath.Join(book, "Book.mp3"), body, 0o644); err != nil {
		t.Fatal(err)
	}
	settle(root)

	dirs, err := ScanRoot(context.Background(), root, Options{Format: "audiobook"})
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(dirs) != 1 {
		t.Fatalf("a hidden root scanned %d directories, want 1", len(dirs))
	}
}
