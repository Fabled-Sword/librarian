package scanner

import (
	"errors"
	"io"
)

// A FILE THAT HOLDS NOTHING.
//
// A download client that fetches a file in pieces makes room for it first,
// and a file it never fetches stays that way: zeros, with real bytes only at
// the edges of the pieces it shares with the files either side. A probe does not find them all —
// one that kept its first megabyte reads as hours of audio from its header —
// so the bytes themselves are read.

const (
	// hollowMin is the smallest file read for emptiness. Below it a file is a
	// cover, a cue sheet or a tag sidecar, and a run of zeros in one is not a
	// download that never happened.
	hollowMin = 1 << 20
	// hollowSamples windows of hollowWindow bytes are read, spread evenly
	// through the file, and it is hollow when hollowZero of them are nothing
	// but zero bytes. Not all: a placeholder holds the edges of the pieces it
	// shares, and one window in eight can land on one. Audio, an EPUB, a PDF
	// or an image is compressed, and none holds 4 KiB of zero bytes in six
	// places out of eight. Small enough to read on every scan: 32 KiB a file.
	hollowSamples = 8
	hollowZero    = 6
	hollowWindow  = 4 << 10
)

// Hollow says whether a file of this size holds nothing but zeros, from
// hollowSamples windows of it.
func Hollow(r io.ReaderAt, size int64) (bool, error) {
	if size < hollowMin {
		return false, nil
	}
	buf := make([]byte, hollowWindow)
	zero := 0
	for i := range hollowSamples {
		at := min(size*int64(2*i+1)/(2*hollowSamples), size-hollowWindow)
		n, err := r.ReadAt(buf, at)
		if err != nil && !errors.Is(err, io.EOF) {
			return false, err
		}
		if allZero(buf[:n]) {
			zero++
		}
	}
	return zero >= hollowZero, nil
}

func allZero(b []byte) bool {
	for _, c := range b {
		if c != 0 {
			return false
		}
	}
	return len(b) > 0
}
