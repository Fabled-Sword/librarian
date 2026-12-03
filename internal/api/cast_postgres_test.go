package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbtest"
)

// A book on a speaker: the links the phone is given, and what
// a speaker holding one may fetch — with no session, as the reader the link
// names, and through the same ACL the player's own stream goes through.

type castBook struct {
	Edition pgtype.UUID
	Lib     pgtype.UUID
	Reader  pgtype.UUID
	Token   string
	Files   []string // on disk, in order
}

func (h *harness) castBook(t *testing.T, names ...string) castBook {
	t.Helper()
	one := dbtest.On(t, h.pool).One
	dir := t.TempDir()
	var b castBook
	b.Lib = one(`INSERT INTO libraries (name, format) VALUES ('Audiobooks', 'audiobook') RETURNING id`)
	root := one(`INSERT INTO root_folders (library_id, path) VALUES ($1, $2) RETURNING id`, b.Lib, dir)
	b.Edition = one(`INSERT INTO editions (library_id, format) VALUES ($1, 'audiobook') RETURNING id`, b.Lib)
	grouping := one(`INSERT INTO book_groupings (edition_id, status, decided_by) VALUES ($1, 'confirmed', 'auto') RETURNING id`, b.Edition)
	for i, name := range names {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("the bytes of "+name), 0o600); err != nil {
			t.Fatal(err)
		}
		file := one(`INSERT INTO media_files (content_hash, current_path, root_folder_id, size_bytes, duration_seconds)
		             VALUES ($1, $2, $3, 1, $4) RETURNING id`, name, path, root, 3600)
		h.exec(t, `INSERT INTO grouping_members (grouping_id, media_file_id, ordinal, role) VALUES ($1, $2, $3, 'content')`,
			grouping, file, i)
		b.Files = append(b.Files, path)
	}
	b.Reader, b.Token = h.user(t, "speaker-reader", "full")
	h.grant(t, b.Reader, b.Lib, false)
	return b
}

func (h *harness) castLinks(t *testing.T, b castBook, speed float64, accepts []string) castLinksResponse {
	t.Helper()
	rec := h.send(t, http.MethodPost, "/cast/links", b.Token, map[string]any{
		"book_id": db.UUIDString(b.Edition), "from_seconds": 0, "speed": speed, "accepts": accepts,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("links: %d %s", rec.Code, rec.Body.String())
	}
	var out castLinksResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// fetch is a speaker fetching link: no Authorization, no cookie.
func (h *harness) fetch(t *testing.T, method, link string) *httptest.ResponseRecorder {
	t.Helper()
	u, err := url.Parse(link)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(method, strings.TrimPrefix(u.Path, "/api")+"?"+u.RawQuery, nil)
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	return rec
}

func TestASpeakerFetchesTheFileItWasGivenWithNoSessionPostgres(t *testing.T) {
	h := newHarness(t)
	b := h.castBook(t, "Part 01.mp3", "Part 02.flac", "Part 03.m4b")
	links := h.castLinks(t, b, 1, []string{"audio/mpeg", "audio/flac", "audio/mp4"})

	if len(links.Tracks) != 3 || links.Speed != "1" {
		t.Fatalf("links = %+v", links)
	}
	second := links.Tracks[1]
	if second.StartSeconds != 3600 || len(second.Parts) != 1 || second.Parts[0].Rendered {
		t.Fatalf("the second file = %+v", second)
	}
	part := second.Parts[0]
	if !strings.Contains(part.URL, ".flac?") || part.MIME != "audio/flac" {
		t.Errorf("a flac goes as it is: %+v", part)
	}
	// MP4 audio is rendered even at 1x, whatever the speaker says it takes:
	// its index can be megabytes at the front of the file.
	if third := links.Tracks[2].Parts[0]; !third.Rendered || third.MIME != "audio/wav" {
		t.Errorf("an m4b goes rendered: %+v", third)
	}

	rec := h.fetch(t, http.MethodGet, part.URL)
	if rec.Code != http.StatusOK || rec.Body.String() != "the bytes of Part 02.flac" {
		t.Fatalf("fetch = %d %q", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "audio/flac" {
		t.Errorf("Content-Type %q", ct)
	}
	// By Range, as a speaker seeks.
	req := httptest.NewRequest(http.MethodGet, strings.TrimPrefix(mustPath(t, part.URL), "/api"), nil)
	req.Header.Set("Range", "bytes=4-8")
	rec = httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent || rec.Body.String() != "bytes" {
		t.Errorf("a range = %d %q", rec.Code, rec.Body.String())
	}
}

func TestAnAlteredLinkIsRefusedBeforeAnythingIsLookedUpPostgres(t *testing.T) {
	h := newHarness(t)
	b := h.castBook(t, "Part 01.mp3", "Part 02.mp3")
	links := h.castLinks(t, b, 1, []string{"audio/mpeg"})
	first, second := links.Tracks[0].Parts[0].URL, links.Tracks[1].Parts[0].URL

	// The first file's signature on the second file's path.
	u, _ := url.Parse(second)
	firstQuery, _ := url.Parse(first)
	u.RawQuery = firstQuery.RawQuery
	if rec := h.fetch(t, http.MethodGet, u.String()); rec.Code != http.StatusForbidden {
		t.Errorf("a signature moved to another file = %d", rec.Code)
	}

	// A faster speed than was signed.
	u, _ = url.Parse(first)
	q := u.Query()
	q.Set("s", "2")
	u.RawQuery = q.Encode()
	if rec := h.fetch(t, http.MethodGet, u.String()); rec.Code != http.StatusForbidden {
		t.Errorf("an altered speed = %d", rec.Code)
	}

	// A later expiry than was signed.
	q = firstQuery.Query()
	q.Set("exp", "99999999999")
	u, _ = url.Parse(first)
	u.RawQuery = q.Encode()
	if rec := h.fetch(t, http.MethodGet, u.String()); rec.Code != http.StatusForbidden {
		t.Errorf("an altered expiry = %d", rec.Code)
	}
}

func TestALinkStillHonoursTheReadersAccessPostgres(t *testing.T) {
	h := newHarness(t)
	b := h.castBook(t, "Part 01.mp3")
	link := h.castLinks(t, b, 1, []string{"audio/mpeg"}).Tracks[0].Parts[0].URL

	// The reader loses the library after the link was made.
	h.exec(t, `DELETE FROM library_access WHERE user_id = $1`, b.Reader)
	if rec := h.fetch(t, http.MethodGet, link); rec.Code != http.StatusNotFound {
		t.Errorf("a link for a library no longer shared = %d, want 404", rec.Code)
	}

	// And a reader who never had it is given no links at all.
	_, stranger := h.user(t, "stranger", "full")
	rec := h.send(t, http.MethodPost, "/cast/links", stranger, map[string]any{
		"book_id": db.UUIDString(b.Edition), "speed": 1,
	})
	if rec.Code != http.StatusNotFound {
		t.Errorf("links for a book not shared = %d, want 404", rec.Code)
	}
}

func TestAFileThatMustBeRenderedIsAWAVOfKnownLengthPostgres(t *testing.T) {
	h := newHarness(t)
	b := h.castBook(t, "Part 01.opus")
	links := h.castLinks(t, b, 1.5, []string{"audio/mpeg"})
	part := links.Tracks[0].Parts[0]
	if !part.Rendered || part.MIME != "audio/wav" || !strings.Contains(part.URL, ".wav?") || links.Speed != "1.5" {
		t.Fatalf("an opus at 1.5x = %+v", part)
	}
	if part.RenderedSeconds != 2400 {
		t.Errorf("an hour at 1.5x plays for %v s, want 2400", part.RenderedSeconds)
	}
	// A renderer asks what it is before fetching it; the length is known
	// without running anything.
	rec := h.fetch(t, http.MethodHead, part.URL)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "audio/wav" {
		t.Fatalf("HEAD = %d %v", rec.Code, rec.Header())
	}
	if got, want := rec.Header().Get("Content-Length"), "423360044"; got != want {
		t.Errorf("Content-Length %s, want %s (2400 s of 44.1 kHz stereo, and the header)", got, want)
	}
	// Only the header asked for: no render is needed to answer it.
	req := httptest.NewRequest(http.MethodGet, strings.TrimPrefix(mustPath(t, part.URL), "/api"), nil)
	req.Header.Set("Range", "bytes=0-11")
	rec = httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent || rec.Body.String()[:4] != "RIFF" || rec.Body.Len() != 12 {
		t.Errorf("the header's first bytes = %d %q", rec.Code, rec.Body.String())
	}
}

func mustPath(t *testing.T, link string) string {
	t.Helper()
	u, err := url.Parse(link)
	if err != nil {
		t.Fatal(err)
	}
	return u.Path + "?" + u.RawQuery
}
