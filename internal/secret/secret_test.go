package secret

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testKey(fill byte) []byte { return bytes.Repeat([]byte{fill}, keySize) }

// tamper changes one character in the middle of a sealed value.
func tamper(sealed string) string {
	mid := len(sealed) / 2
	c := byte('A')
	if sealed[mid] == 'A' {
		c = 'B'
	}
	return sealed[:mid] + string(c) + sealed[mid+1:]
}

func box(t *testing.T, master []byte, purpose string) *Box {
	t.Helper()
	b, err := NewBox(master, purpose)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestASealedValueOpensOnlyForItsRowKindAndKey(t *testing.T) {
	b := box(t, testKey(1), "providers")
	sealed, err := b.Seal("an-api-key", "googlebooks")
	if err != nil {
		t.Fatal(err)
	}
	if !Sealed(sealed) || strings.Contains(sealed, "an-api-key") {
		t.Fatalf("stored form %q is not sealed", sealed)
	}
	if got, err := b.Open(sealed, "googlebooks"); err != nil || got != "an-api-key" {
		t.Fatalf("Open = %q, %v; want the key back", got, err)
	}

	cases := map[string]func() (string, error){
		"another row":             func() (string, error) { return b.Open(sealed, "hardcover") },
		"another kind":            func() (string, error) { return box(t, testKey(1), "settings").Open(sealed, "googlebooks") },
		"another server's key":    func() (string, error) { return box(t, testKey(2), "providers").Open(sealed, "googlebooks") },
		"a value never sealed":    func() (string, error) { return b.Open("an-api-key", "googlebooks") },
		"a sealed value tampered": func() (string, error) { return b.Open(tamper(sealed), "googlebooks") },
	}
	for name, open := range cases {
		if _, err := open(); !errors.Is(err, ErrUnreadable) {
			t.Errorf("%s: err = %v, want ErrUnreadable", name, err)
		}
	}
}

func TestEmptyStaysEmptyAndNoKeyRefuses(t *testing.T) {
	b := box(t, testKey(1), "settings")
	if s, err := b.Seal("", "email.smtp_password"); err != nil || s != "" {
		t.Errorf("Seal(\"\") = %q, %v; want empty, so \"not set\" still reads as not set", s, err)
	}

	keyless := box(t, nil, "settings")
	if _, err := keyless.Seal("hunter2", "email.smtp_password"); !errors.Is(err, ErrNoKey) {
		t.Errorf("keyless Seal err = %v, want ErrNoKey", err)
	}
	if _, err := keyless.Open("v1.AAAA", "email.smtp_password"); !errors.Is(err, ErrNoKey) {
		t.Errorf("keyless Open err = %v, want ErrNoKey", err)
	}
}

func TestTheKeyIsMadeOnceAndKept(t *testing.T) {
	dir := t.TempDir()
	first, err := LoadKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dir, KeyFile))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("key file mode = %v, want 0600", info.Mode().Perm())
	}
	again, err := LoadKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, again) {
		t.Fatal("a second start made a new key: everything sealed under the first would stop opening")
	}

	// A file that is not a whole key is an error, and it is not replaced.
	short := t.TempDir()
	if err := os.WriteFile(filepath.Join(short, KeyFile), []byte("short"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadKey(short); err == nil {
		t.Fatal("a 5-byte key file was accepted")
	}
	if b, _ := os.ReadFile(filepath.Join(short, KeyFile)); string(b) != "short" {
		t.Error("a key file that would not load was overwritten")
	}
}

func TestAHardcoverTokenCannotBeReadAsTheOtherOne(t *testing.T) {
	k, err := NewKeys(testKey(1))
	if err != nil {
		t.Fatal(err)
	}
	access, refresh, err := k.SealHardcover("reader-1", "the-access", "the-refresh")
	if err != nil {
		t.Fatal(err)
	}
	if a, r, err := k.OpenHardcover("reader-1", access, refresh); err != nil || a != "the-access" || r != "the-refresh" {
		t.Fatalf("OpenHardcover = %q, %q, %v", a, r, err)
	}
	if _, _, err := k.OpenHardcover("reader-1", refresh, access); !errors.Is(err, ErrUnreadable) {
		t.Errorf("swapped pair: err = %v, want ErrUnreadable", err)
	}
	if _, _, err := k.OpenHardcover("reader-2", access, refresh); !errors.Is(err, ErrUnreadable) {
		t.Errorf("another reader: err = %v, want ErrUnreadable", err)
	}
}
