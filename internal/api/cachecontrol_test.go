package api

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// NOTHING BEHIND A CREDENTIAL IS SHARED-CACHEABLE. The server answers
// every /api request `no-store` unless the handler says otherwise; this holds
// what a handler may say. A cover or a stream may be kept by the reader's own
// browser (`private`), never by a cache in front that would hand one person's
// library to the next.
func TestNoAPIHandlerLetsASharedCacheKeepItsAnswer(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	set := regexp.MustCompile(`Header\(\)\.(?:Set|Add)\("Cache-Control",\s*"([^"]*)"`)
	found := 0
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range set.FindAllStringSubmatch(string(src), -1) {
			found++
			value := m[1]
			if !strings.Contains(value, "private") && !strings.Contains(value, "no-store") {
				t.Errorf("%s sets Cache-Control %q — an authenticated answer must be private or no-store", file, value)
			}
		}
	}
	// The covers and the audio stream set one each today; finding none would
	// mean the pattern stopped matching, not that the handlers are clean.
	if found < 2 {
		t.Fatalf("found %d Cache-Control settings, want at least 2 — has the pattern drifted?", found)
	}
}
