package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var testAPK = []byte("PK\x03\x04 not really an apk, but bytes with a digest")

func clientDir(t *testing.T, sidecar string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, clientAPKName), testAPK, 0o644); err != nil {
		t.Fatal(err)
	}
	if sidecar != "" {
		if err := os.WriteFile(filepath.Join(dir, clientSidecarName), []byte(sidecar), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func askVersion(c *clientAssets) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	c.handleVersion(rec, httptest.NewRequest(http.MethodGet, "/api/client/version", nil))
	return rec
}

func errorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var env struct {
		Error struct{ Code string } `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("not an error envelope: %s", rec.Body)
	}
	return env.Error.Code
}

// The server says which app it offers, with a digest of the very bytes it
// will send.
func TestTheServerSaysWhichAppItOffers(t *testing.T) {
	c := newClientAssets(clientDir(t, `{"name":"2026.10.03.2359","code":3553920,"channel":"dev"}`), nil)
	rec := askVersion(c)
	if rec.Code != http.StatusOK {
		t.Fatalf("got %d: %s", rec.Code, rec.Body)
	}
	var got clientVersion
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(testAPK)
	want := clientVersion{
		Version: "2026.10.03.2359", Code: 3553920, Channel: "dev",
		APKURL: "/api/client/apk", SizeBytes: int64(len(testAPK)), SHA256: hex.EncodeToString(sum[:]),
	}
	if got != want {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
}

// The channel is passed on as written, and left out when there is none: an
// image that does not say is not a broken one.
func TestTheChannelIsPassedOnAsWritten(t *testing.T) {
	for _, c := range []struct{ sidecar, want string }{
		{`{"name":"2026.10.03.2359","code":3553920,"channel":"nightly"}`, `"channel":"nightly"`},
		{`{"name":"2026.10.03.2359","code":3553920}`, ""},
	} {
		rec := askVersion(newClientAssets(clientDir(t, c.sidecar), nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: got %d %s", c.sidecar, rec.Code, rec.Body)
		}
		body := rec.Body.String()
		if c.want != "" && !strings.Contains(body, c.want) {
			t.Errorf("%s: %s has no %s", c.sidecar, body, c.want)
		}
		if c.want == "" && strings.Contains(body, `"channel"`) {
			t.Errorf("%s: %s names a channel the sidecar did not", c.sidecar, body)
		}
	}
}

// No app is a normal state, said as one: 404 with its own code, which the app
// reads as "no update channel".
func TestAServerWithoutAnAppSaysSo(t *testing.T) {
	rec := askVersion(newClientAssets(t.TempDir(), nil))
	if rec.Code != http.StatusNotFound || errorCode(t, rec) != codeNoClient {
		t.Errorf("got %d %s, want 404 %s", rec.Code, rec.Body, codeNoClient)
	}
}

// An app whose version cannot be read is a broken image, and says so loudly.
// A blank version would read as "nothing newer" on every phone.
func TestAnAppWithoutAReadableVersionIsAFault(t *testing.T) {
	for _, c := range []struct{ name, sidecar string }{
		{"no sidecar", ""},
		{"not JSON", `2026.10.03.2359`},
		{"no name", `{"code":3553920,"channel":"dev"}`},
		{"no code", `{"name":"2026.10.03.2359","channel":"dev"}`},
		{"zero code", `{"name":"2026.10.03.2359","code":0,"channel":"dev"}`},
	} {
		rec := askVersion(newClientAssets(clientDir(t, c.sidecar), nil))
		if rec.Code != http.StatusInternalServerError {
			t.Errorf("%s: got %d %s, want 500", c.name, rec.Code, rec.Body)
		}
	}
}

func fetchAPK(c *clientAssets, who, rangeHeader string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/api/client/apk", nil)
	if rangeHeader != "" {
		req.Header.Set("Range", rangeHeader)
	}
	rec := httptest.NewRecorder()
	c.serveAPK(rec, req, who)
	return rec
}

// The download is the APK, typed so Android's installer takes it, and tagged
// with its digest so a resume only continues the same build.
func TestTheAppDownloadsAsAnAndroidPackage(t *testing.T) {
	c := newClientAssets(clientDir(t, ""), nil)
	rec := fetchAPK(c, "reader", "")
	if rec.Code != http.StatusOK || rec.Body.String() != string(testAPK) {
		t.Fatalf("got %d, %d bytes", rec.Code, rec.Body.Len())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/vnd.android.package-archive" {
		t.Errorf("Content-Type %q", ct)
	}
	sum := sha256.Sum256(testAPK)
	if etag := rec.Header().Get("ETag"); etag != `"`+hex.EncodeToString(sum[:])+`"` {
		t.Errorf("ETag %q", etag)
	}
}

// One whole download a minute each. The falsifiers: the rest of a file already
// started is not a new download, someone else is not limited by you, and the
// minute does end.
func TestTheAppDownloadsOnceAMinuteEach(t *testing.T) {
	c := newClientAssets(clientDir(t, ""), nil)
	now := time.Date(2026, 10, 3, 23, 0, 0, 0, time.UTC)
	c.now = func() time.Time { return now }

	if rec := fetchAPK(c, "reader", ""); rec.Code != http.StatusOK {
		t.Fatalf("first: got %d", rec.Code)
	}
	rec := fetchAPK(c, "reader", "")
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
		t.Errorf("second at once: got %d, Retry-After %q", rec.Code, rec.Header().Get("Retry-After"))
	}
	if rec := fetchAPK(c, "reader", "bytes=0-"); rec.Code != http.StatusTooManyRequests {
		t.Errorf("a Range from the first byte is a whole download: got %d", rec.Code)
	}
	if rec := fetchAPK(c, "reader", "bytes=10-"); rec.Code != http.StatusPartialContent ||
		rec.Body.String() != string(testAPK[10:]) {
		t.Errorf("resume: got %d %q", rec.Code, rec.Body)
	}
	if rec := fetchAPK(c, "someone else", ""); rec.Code != http.StatusOK {
		t.Errorf("another reader: got %d", rec.Code)
	}
	now = now.Add(clientDownloadEvery)
	if rec := fetchAPK(c, "reader", ""); rec.Code != http.StatusOK {
		t.Errorf("a minute later: got %d", rec.Code)
	}
}

func TestNoAppToDownloadSaysSo(t *testing.T) {
	rec := fetchAPK(newClientAssets(t.TempDir(), nil), "reader", "")
	if rec.Code != http.StatusNotFound || errorCode(t, rec) != codeNoClient {
		t.Errorf("got %d %s", rec.Code, rec.Body)
	}
}
