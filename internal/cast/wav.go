package cast

import (
	"encoding/binary"
	"math"
	"strconv"
	"strings"
)

// WHAT A SPEAKER IS SENT WHEN THE FILE ITSELF WILL NOT DO: 16-bit PCM in a WAV,
// rendered by ffmpeg as it is fetched.
//
// WAV because its length is known before a byte is rendered. A renderer wants
// a Content-Length, Sonos above all, which stalls on a chunked stream with no
// end, and seeks by Range. PCM's bytes are
// time, so the length is the duration times the byte rate, and a Range's first
// byte is a moment in the book. That is what lets a twenty-hour file seek with
// no cache and no render made ahead of time. Every renderer that takes
// anything takes WAV.

// SampleRate is what every render is resampled to.
const SampleRate = 44100

// headerBytes is a canonical 44-byte RIFF/WAVE header.
const headerBytes = 44

const bytesPerSample = 2

// Layout is the shape of one render.
type Layout struct {
	// Channels is 1 or 2.
	Channels int
}

// LayoutFor is the render's shape for a source with this many channels: as
// many as the source has, up to two, and stereo when the scan read none.
func LayoutFor(sourceChannels int) Layout {
	if sourceChannels == 1 {
		return Layout{Channels: 1}
	}
	return Layout{Channels: 2}
}

// frame is the bytes of one sample on every channel: the unit a Range is
// aligned to, so a seek never starts between a left sample and a right.
func (l Layout) frame() int64 { return int64(l.Channels * bytesPerSample) }

// ByteRate is the bytes of one second.
func (l Layout) ByteRate() int64 { return int64(SampleRate) * l.frame() }

// DataBytes is the PCM for rendered seconds, in whole frames.
func (l Layout) DataBytes(seconds float64) int64 {
	if seconds <= 0 || math.IsNaN(seconds) {
		return 0
	}
	return int64(math.Round(seconds*SampleRate)) * l.frame()
}

// Size is the whole file a render of rendered seconds is: header and data.
func (l Layout) Size(seconds float64) int64 { return headerBytes + l.DataBytes(seconds) }

// Header is the WAV header for dataBytes of PCM in this layout.
func (l Layout) Header(dataBytes int64) []byte {
	data := uint32(min(dataBytes, math.MaxUint32-headerBytes))
	h := make([]byte, headerBytes)
	copy(h[0:], "RIFF")
	binary.LittleEndian.PutUint32(h[4:], data+headerBytes-8)
	copy(h[8:], "WAVE")
	copy(h[12:], "fmt ")
	binary.LittleEndian.PutUint32(h[16:], 16) // the size of a PCM fmt chunk
	binary.LittleEndian.PutUint16(h[20:], 1)  // PCM
	binary.LittleEndian.PutUint16(h[22:], uint16(l.Channels))
	binary.LittleEndian.PutUint32(h[24:], SampleRate)
	binary.LittleEndian.PutUint32(h[28:], uint32(l.ByteRate()))
	binary.LittleEndian.PutUint16(h[32:], uint16(l.frame()))
	binary.LittleEndian.PutUint16(h[34:], bytesPerSample*8)
	copy(h[36:], "data")
	binary.LittleEndian.PutUint32(h[40:], data)
	return h
}

// Seek is where a Range's first byte falls: how many header bytes are still to
// send, which frame of the data the rest begins at, and how many bytes into
// that frame. A first byte inside the header sends the rest of the header and
// the data from its start.
type Seek struct {
	Header    []byte
	DataFrom  int64 // a frame boundary, in bytes of data
	SkipBytes int64 // bytes of the frame at DataFrom not to send
}

// SeekTo is the Seek for a Range starting at byte offset of a render whose data
// is dataBytes long.
func (l Layout) SeekTo(offset, dataBytes int64) Seek {
	if offset < headerBytes {
		return Seek{Header: l.Header(dataBytes)[max(offset, 0):]}
	}
	d := offset - headerBytes
	aligned := d - d%l.frame()
	return Seek{DataFrom: aligned, SkipBytes: d - aligned}
}

// SecondsAt is the rendered time dataFrom bytes into the data.
func (l Layout) SecondsAt(dataFrom int64) float64 {
	return float64(dataFrom) / float64(l.ByteRate())
}

// PartSeconds is the most of a SOURCE file one rendered link covers. WAV's
// sizes are 32-bit, so one render must stay under 4 GiB: three hours of
// source at the slowest speed is six hours rendered, 3.8 GB of 44.1 kHz
// stereo. A longer file is handed to the speaker as consecutive parts.
const PartSeconds = 3 * 60 * 60

// Part is one stretch of a source file, in source seconds.
type Part struct {
	From    float64
	Seconds float64
}

// Parts is a file of duration seconds cut into parts no longer than
// PartSeconds. A file with no known duration is one part of no length, which
// the caller refuses: a render's length has to be known to be declared.
func Parts(duration float64) []Part {
	if duration <= 0 || math.IsNaN(duration) {
		return []Part{{}}
	}
	var out []Part
	for from := 0.0; from < duration; from += PartSeconds {
		out = append(out, Part{From: from, Seconds: math.Min(PartSeconds, duration-from)})
	}
	return out
}

// ByteRange is the one range of a Range header a render answers: from Start
// to End inclusive, and whether it was asked for at all (a 206 rather than a
// 200).
type ByteRange struct {
	Start, End int64
	Partial    bool
}

// ParseRange reads a Range header against a body of size bytes. One range
// only: renderers ask for one, and a multipart answer is a shape none of them
// reads. False for a range nothing of the body satisfies, which is a 416.
func ParseRange(header string, size int64) (ByteRange, bool) {
	whole := ByteRange{Start: 0, End: size - 1}
	spec, ok := strings.CutPrefix(strings.TrimSpace(header), "bytes=")
	if !ok || header == "" {
		return whole, true
	}
	if strings.Contains(spec, ",") {
		spec, _, _ = strings.Cut(spec, ",")
	}
	first, last, ok := strings.Cut(strings.TrimSpace(spec), "-")
	if !ok {
		return whole, true
	}
	if first == "" {
		// The last N bytes.
		n, err := strconv.ParseInt(last, 10, 64)
		if err != nil || n <= 0 {
			return ByteRange{}, false
		}
		return ByteRange{Start: max(size-n, 0), End: size - 1, Partial: true}, true
	}
	start, err := strconv.ParseInt(first, 10, 64)
	if err != nil || start < 0 || start >= size {
		return ByteRange{}, false
	}
	end := size - 1
	if last != "" {
		e, err := strconv.ParseInt(last, 10, 64)
		if err != nil || e < start {
			return ByteRange{}, false
		}
		end = min(e, size-1)
	}
	return ByteRange{Start: start, End: end, Partial: true}, true
}
