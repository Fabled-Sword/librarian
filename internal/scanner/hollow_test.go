package scanner

import (
	"bytes"
	"crypto/rand"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func randomBytes(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}

// placeholder is what a download client leaves for a file it never fetched:
// zeros, with real bytes only at the edges of the pieces either side.
func placeholder(n int) []byte {
	const edge = 64 << 10
	b := make([]byte, n)
	copy(b, randomBytes(edge))
	copy(b[n-edge:], randomBytes(edge))
	return b
}

func TestAPlaceholderIsHollowAndAudioIsNot(t *testing.T) {
	for _, c := range []struct {
		name string
		b    []byte
		want bool
	}{
		{"placeholder", placeholder(3 << 20), true},
		{"audio", randomBytes(3 << 20), false},
		// Below a megabyte zeros are a cover or a sidecar, not a download.
		{"small", make([]byte, 512<<10), false},
	} {
		got, err := Hollow(bytes.NewReader(c.b), int64(len(c.b)))
		if err != nil || got != c.want {
			t.Errorf("%s: Hollow = %v, %v; want %v", c.name, got, err, c.want)
		}
	}
}

// READ ON EVERY SCAN: the hollow fact comes from the file, not from a
// hash the catalogue already holds, so a scan that reuses the hash still says
// it — and carries it to grouping, which files it as unplayable.
func TestTheScanSaysAFileHoldsNothing(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "Treasure Island.m4b")
	if err := os.WriteFile(path, placeholder(2<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := ReadFile(path, dir, Options{
		KnownHashes: func(string, int64, time.Time) (string, string, bool) { return "known", "", true },
	})
	if err != nil {
		t.Fatal(err)
	}
	if !m.Hollow || !m.ToGrouping().Hollow {
		t.Errorf("Hollow = %v, grouping %v; want a file of zeros said, hash reused or not", m.Hollow, m.ToGrouping().Hollow)
	}

	// Falsifier: the same file with audio in it.
	if err := os.WriteFile(path, randomBytes(2<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	if m, _ := ReadFile(path, dir, Options{}); m.Hollow {
		t.Error("a file holding data read as hollow")
	}
}
