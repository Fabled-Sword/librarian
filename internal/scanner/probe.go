package scanner

import (
	"encoding/binary"
	"errors"
	"io"
	"os"
	"strings"
)

// Probe is the technical description of one file.
//
// Every field is zero when unknown, and unknown is a fact the grouping engine
// handles: a signal with no data goes SILENT rather than dissenting. Nothing
// here may be guessed to fill a gap — a fabricated duration turns the runtime
// cross-check, worth 0.25, into a confident lie.
type Probe struct {
	Codec           string
	DurationSeconds float64
	Bitrate         int // bits per second, average where the container says so
	SampleRate      int
	Channels        int

	// AudioOffset is where the payload starts and AudioEnd where it stops:
	// the bounds the audio-stream fingerprint hashes between.
	AudioOffset int64
	AudioEnd    int64
}

func probeFile(f *os.File, size int64, ext string) (Probe, error) {
	switch strings.ToLower(ext) {
	case ".mp3":
		return probeMP3(f, size)
	case ".flac":
		return probeFLAC(f, size)
	case ".m4a", ".m4b", ".mp4":
		return probeMP4(f, size)
	case ".ogg", ".opus":
		return probeOgg(f, size)
	}
	return Probe{AudioOffset: 0, AudioEnd: size}, nil
}

// ---------------------------------------------------------------- MP3

var mpegBitrateV1L3 = [16]int{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 0}
var mpegBitrateV2L3 = [16]int{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160, 0}
var mpegRates = [4][3]int{
	{11025, 12000, 8000},  // MPEG 2.5
	{0, 0, 0},             // reserved
	{22050, 24000, 16000}, // MPEG 2
	{44100, 48000, 32000}, // MPEG 1
}

type mp3Frame struct {
	versionIdx int // 3 = MPEG1, 2 = MPEG2, 0 = MPEG2.5
	bitrate    int
	sampleRate int
	channels   int
	samples    int // samples per frame
	frameLen   int
	valid      bool
}

func parseMP3Header(b []byte) mp3Frame {
	if len(b) < 4 || b[0] != 0xFF || b[1]&0xE0 != 0xE0 {
		return mp3Frame{}
	}
	verIdx := int(b[1]>>3) & 0x03
	layer := int(b[1]>>1) & 0x03
	if verIdx == 1 || layer != 1 { // reserved version, or not Layer III
		return mp3Frame{}
	}
	rateIdx := int(b[2]>>2) & 0x03
	brIdx := int(b[2] >> 4)
	if rateIdx == 3 || brIdx == 0 || brIdx == 15 {
		return mp3Frame{}
	}
	sampleRate := mpegRates[verIdx][rateIdx]
	if sampleRate == 0 {
		return mp3Frame{}
	}
	var bitrate int
	samples := 1152
	if verIdx == 3 {
		bitrate = mpegBitrateV1L3[brIdx] * 1000
	} else {
		bitrate = mpegBitrateV2L3[brIdx] * 1000
		samples = 576 // MPEG2/2.5 Layer III halve the frame
	}
	channels := 2
	if (b[3]>>6)&0x03 == 3 { // mono
		channels = 1
	}
	padding := 0
	if b[2]&0x02 != 0 {
		padding = 1
	}
	return mp3Frame{
		versionIdx: verIdx, bitrate: bitrate, sampleRate: sampleRate,
		channels: channels, samples: samples,
		frameLen: (samples/8*bitrate)/sampleRate + padding,
		valid:    true,
	}
}

// probeMP3 finds the first real frame, then prefers an exact frame count from a
// Xing/Info or VBRI header over an average-bitrate estimate.
//
// The distinction matters because most audiobook MP3s are VBR: for a
// VBR file the first frame's bitrate describes that frame and nothing else, so
// size/bitrate can be wrong by tens of minutes on a long book.
func probeMP3(f *os.File, size int64) (Probe, error) {
	p := Probe{Codec: "mp3"}
	span, _, err := id3v2Span(f)
	if err != nil {
		return p, err
	}
	p.AudioOffset = span
	p.AudioEnd = size
	if id3v1Present(f, size) {
		p.AudioEnd = size - id3v1Len
	}

	// Scan forward for a sync word. Some files carry junk between the tag and
	// the first frame; a bounded scan finds it without trusting the offset
	// blindly.
	const scanWindow = 64 << 10
	buf := make([]byte, scanWindow)
	n, err := f.ReadAt(buf, p.AudioOffset)
	if err != nil && !errors.Is(err, io.EOF) {
		return p, err
	}
	buf = buf[:n]

	var fr mp3Frame
	frameAt := -1
	for i := 0; i+4 <= len(buf); i++ {
		if c := parseMP3Header(buf[i : i+4]); c.valid {
			fr, frameAt = c, i
			break
		}
	}
	if frameAt < 0 {
		return p, nil // no frame found; leave the probe empty rather than guess
	}
	p.AudioOffset += int64(frameAt)
	p.SampleRate, p.Channels, p.Bitrate = fr.sampleRate, fr.channels, fr.bitrate

	// Xing/Info sits inside the first frame, after the side info; VBRI sits at
	// a fixed offset used by the Fraunhofer encoder.
	sideInfo := 32
	if fr.versionIdx == 3 { // MPEG1
		if fr.channels == 1 {
			sideInfo = 17
		}
	} else if fr.channels == 1 {
		sideInfo = 9
	} else {
		sideInfo = 17
	}
	frames := 0
	if tagAt := frameAt + 4 + sideInfo; tagAt+12 <= len(buf) {
		switch string(buf[tagAt : tagAt+4]) {
		case "Xing", "Info":
			flags := binary.BigEndian.Uint32(buf[tagAt+4 : tagAt+8])
			if flags&0x0001 != 0 && tagAt+12 <= len(buf) {
				frames = int(binary.BigEndian.Uint32(buf[tagAt+8 : tagAt+12]))
			}
		}
	}
	if frames == 0 {
		if vAt := frameAt + 4 + 32; vAt+26 <= len(buf) && string(buf[vAt:vAt+4]) == "VBRI" {
			frames = int(binary.BigEndian.Uint32(buf[vAt+14 : vAt+18]))
		}
	}

	// Reject a frame count the bytes cannot possibly hold.
	//
	// A stated count is normally better than an average-bitrate estimate, which
	// is why it is tried first — but it is only a claim, and real files make a false one. A copy of `The Monster Men` cut
	// into 416 chunks from four ~7-hour source parts had the splitter copy
	// each part's Xing header onto the first chunk of that part without
	// rewriting it. Those four files are 248 seconds of audio each and claim
	// just under seven hours, which works out at 613 bits per second for a
	// stream whose own frame headers say 64 kbps.
	//
	// Believed, they put the directory at 54.86h against a real 27.57h: the
	// book, plus the four parts it was cut from, counted a second time. That is
	// what the runtime cross-check then reported to the operator as "1.99x the
	// stated runtime — either several books share this folder, or the chapter
	// list covers only part of one". Neither was true. The probe was.
	//
	// The floor is the lowest bitrate the frame table can express, so this
	// discards only counts that are arithmetically impossible for the bytes
	// present — never a merely surprising VBR average. It catches an
	// OVERSTATED count.
	//
	// AND AN UNDERSTATED ONE, by the same arithmetic from the other end.
	// A five-part audiobook can be 36 MB a part with headers claiming 156–264
	// seconds: 1.1 to 1.9 Mbit/s, for a format whose frame table stops at 320
	// kbps. Believed, the book would read as 18 minutes, and the player and the
	// upgrade queue would read it as the best-encoded MP3 in the library. The
	// runtime cross-check cannot correct the figure itself, so it is caught here.
	//
	// The ceiling is half as much again as the table's top, so that a tag or
	// trailer the audio range still holds — a large APE tag with its art on a
	// short file — cannot make an honest count look impossible. A header that
	// understates is out by multiples, not by half.
	minBitrate, maxBitrate := 8000, 160000 // MPEG-2 / 2.5 Layer III
	if fr.versionIdx == 3 {
		minBitrate, maxBitrate = 32000, 320000 // MPEG-1 Layer III
	}
	if frames > 0 {
		claimed := float64(frames) * float64(fr.samples) / float64(fr.sampleRate)
		if claimed <= 0 {
			frames = 0
		} else if bps := float64(p.AudioEnd-p.AudioOffset) * 8 / claimed; bps < float64(minBitrate) || bps > float64(maxBitrate)*1.5 {
			frames = 0 // fall through to the CBR estimate below
		}
	}

	switch {
	case frames > 0:
		p.DurationSeconds = float64(frames) * float64(fr.samples) / float64(fr.sampleRate)
		if p.DurationSeconds > 0 {
			p.Bitrate = int(float64(p.AudioEnd-p.AudioOffset) * 8 / p.DurationSeconds)
		}
	case fr.bitrate > 0:
		// CBR estimate. Correct for a constant-bitrate file and approximate
		// for anything else, which is why the frame count is tried first.
		p.DurationSeconds = float64(p.AudioEnd-p.AudioOffset) * 8 / float64(fr.bitrate)
	}
	return p, nil
}

// ---------------------------------------------------------------- FLAC

func probeFLAC(f *os.File, size int64) (Probe, error) {
	p := Probe{Codec: "flac", AudioEnd: size}
	span, err := flacMetadataSpan(f)
	if err != nil {
		return p, err
	}
	p.AudioOffset = span

	// STREAMINFO is always the first metadata block and always 34 bytes, and
	// it carries an exact sample count — no estimation needed anywhere here.
	si := make([]byte, 34)
	if _, err := f.ReadAt(si, 8); err != nil {
		return p, nil
	}
	p.SampleRate = int(si[10])<<12 | int(si[11])<<4 | int(si[12])>>4
	p.Channels = int((si[12]>>1)&0x07) + 1
	totalSamples := int64(si[13]&0x0F)<<32 | int64(si[14])<<24 | int64(si[15])<<16 |
		int64(si[16])<<8 | int64(si[17])
	if p.SampleRate > 0 && totalSamples > 0 {
		p.DurationSeconds = float64(totalSamples) / float64(p.SampleRate)
		p.Bitrate = int(float64(size-span) * 8 / p.DurationSeconds)
	}
	return p, nil
}

// ---------------------------------------------------------------- MP4

func probeMP4(f *os.File, size int64) (Probe, error) {
	p := Probe{Codec: "mp4", AudioEnd: size}

	// The fingerprint hashes mdat, which is the samples. moov holds the tags,
	// and its position varies — a file with moov at the front and one with it
	// at the back are the same audio with different byte layouts.
	if off, sz, err := findAtom(f, 0, size, "mdat"); err == nil && sz > 0 {
		p.AudioOffset = off
		if off+sz < size {
			p.AudioEnd = off + sz
		}
	}

	moovOff, moovSize, err := findAtom(f, 0, size, "moov")
	if err != nil || moovSize == 0 {
		return p, nil
	}
	mvhdOff, mvhdSize, err := findAtom(f, moovOff, moovOff+moovSize, "mvhd")
	if err != nil || mvhdSize < 20 {
		return p, nil
	}
	b := make([]byte, 32)
	if _, err := f.ReadAt(b, mvhdOff); err != nil && !errors.Is(err, io.EOF) {
		return p, nil
	}
	// Version 0 packs 32-bit times, version 1 packs 64-bit. A long audiobook
	// is exactly the file that reaches version 1.
	switch b[0] {
	case 0:
		ts := binary.BigEndian.Uint32(b[12:16])
		dur := binary.BigEndian.Uint32(b[16:20])
		if ts > 0 {
			p.DurationSeconds = float64(dur) / float64(ts)
		}
	case 1:
		if len(b) >= 32 {
			ts := binary.BigEndian.Uint32(b[20:24])
			dur := binary.BigEndian.Uint64(b[24:32])
			if ts > 0 {
				p.DurationSeconds = float64(dur) / float64(ts)
			}
		}
	}
	if p.DurationSeconds > 0 {
		p.Bitrate = int(float64(size) * 8 / p.DurationSeconds)
	}
	return p, nil
}
