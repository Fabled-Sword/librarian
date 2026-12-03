package api

// THE SERVER SERVES ITS OWN ANDROID CLIENT.
//
// CI bakes the signed APK and a version sidecar into the
// image at /app/client, and the app asks the server it is signed in to whether
// there is something newer. No store, and no address baked into the app. The
// first install comes from the same place: Account offers the download.
//
// A directory read at request time, not embed.FS. An APK is tens of megabytes,
// and embedding it would put it inside the binary that every Go test builds.
//
// Signed-in for both routes: the APK is the most expensive thing this server
// sends that isn't a book, and nobody needs it who cannot sign in to use it.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Fabled-Sword/librarian/internal/httpx"
)

const (
	// defaultClientDir is where the Dockerfile copies client/.
	defaultClientDir  = "/app/client"
	clientAPKName     = "librarian.apk"
	clientSidecarName = "librarian.apk.version"

	// clientDownloadEvery is one whole download per person per minute. A real
	// install fetches the APK once; anything faster is a loop or a script.
	clientDownloadEvery = 60 * time.Second

	// codeNoClient means this server has no app to offer: an image built
	// without one, or a development checkout. A normal state, not a fault.
	codeNoClient = "no_client_apk"
)

// clientSidecar is the JSON CI writes beside the APK. Three values, kept
// apart:
//
//   - Name is a label for people, YYYY.MM.DD.HHMM from the commit's time.
//   - Code is the ordering key, minutes since 2020-01-01 at build time. It is
//     what Android installs by, and what the app compares.
//   - Channel is dev or stable, a property of the image the APK came in. It is
//     passed on as written, and left out when the sidecar has none (the version's
//     name, code and channel are kept apart: absent rather than empty, verbatim rather than checked against a list).
type clientSidecar struct {
	Name    string `json:"name"`
	Code    *int64 `json:"code"`
	Channel string `json:"channel"`
}

type clientVersion struct {
	Version   string `json:"version"`
	Code      int64  `json:"code"`
	Channel   string `json:"channel,omitempty"`
	APKURL    string `json:"apk_url"`
	SizeBytes int64  `json:"size_bytes"`
	// SHA256 is computed here from the file being served, not copied from
	// the sidecar, so it cannot disagree with the bytes the app receives.
	SHA256 string `json:"sha256"`
}

type clientAssets struct {
	dir    string
	now    func() time.Time
	logger *slog.Logger

	mu   sync.Mutex
	last map[string]time.Time // a person's last whole download
	sum  clientSum
}

// clientSum is the APK's digest, kept until the file changes under it.
type clientSum struct {
	size int64
	mod  time.Time
	hex  string
}

func newClientAssets(dir string, logger *slog.Logger) *clientAssets {
	if dir == "" {
		dir = defaultClientDir
	}
	return &clientAssets{dir: dir, now: time.Now, logger: logger, last: map[string]time.Time{}}
}

// handleVersion answers which app this server offers.
func (c *clientAssets) handleVersion(w http.ResponseWriter, r *http.Request) {
	apk := filepath.Join(c.dir, clientAPKName)
	st, err := os.Stat(apk)
	if errors.Is(err, os.ErrNotExist) {
		httpx.WriteError(w, r, http.StatusNotFound, codeNoClient, "This server has no Android app to offer.")
		return
	}
	if err != nil {
		httpx.WriteInternal(w, r, c.logger, "client: stat apk", err)
		return
	}
	// From here on every failure is loud. An APK whose version cannot be read
	// must not answer with a blank one: the app would compare against nothing,
	// decide it was current, and nobody would ever hear about it.
	side, err := readClientSidecar(filepath.Join(c.dir, clientSidecarName))
	if err != nil {
		httpx.WriteInternal(w, r, c.logger, "client: version sidecar", err)
		return
	}
	sum, err := c.digest(apk, st)
	if err != nil {
		httpx.WriteInternal(w, r, c.logger, "client: digest apk", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, clientVersion{
		Version:   side.Name,
		Code:      *side.Code,
		Channel:   side.Channel,
		APKURL:    "/api/client/apk",
		SizeBytes: st.Size(),
		SHA256:    sum,
	})
}

func readClientSidecar(path string) (clientSidecar, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return clientSidecar{}, err
	}
	var s clientSidecar
	if err := json.Unmarshal(raw, &s); err != nil {
		return clientSidecar{}, fmt.Errorf("%s is not JSON: %w", path, err)
	}
	s.Name, s.Channel = strings.TrimSpace(s.Name), strings.TrimSpace(s.Channel)
	switch {
	case s.Name == "":
		return clientSidecar{}, fmt.Errorf("%s has no name", path)
	case s.Code == nil || *s.Code <= 0:
		return clientSidecar{}, fmt.Errorf("%s has no ordering code", path)
	}
	return s, nil
}

// digest is the APK's sha256, worked out once per file rather than per ask.
func (c *clientAssets) digest(path string, st os.FileInfo) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sum.hex != "" && c.sum.size == st.Size() && c.sum.mod.Equal(st.ModTime()) {
		return c.sum.hex, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	c.sum = clientSum{size: st.Size(), mod: st.ModTime(), hex: hex.EncodeToString(h.Sum(nil))}
	return c.sum.hex, nil
}

// serveAPK sends the APK to the person named by who.
//
// http.ServeContent, so a download broken off on a phone's network resumes
// with a Range request instead of starting again. A resume does not count as a
// new download: refusing the rest of a file someone was allowed to start would
// make the limit break the one install it is there to permit.
func (c *clientAssets) serveAPK(w http.ResponseWriter, r *http.Request, who string) {
	apk := filepath.Join(c.dir, clientAPKName)
	f, err := os.Open(apk)
	if errors.Is(err, os.ErrNotExist) {
		httpx.WriteError(w, r, http.StatusNotFound, codeNoClient, "This server has no Android app to offer.")
		return
	}
	if err != nil {
		httpx.WriteInternal(w, r, c.logger, "client: open apk", err)
		return
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		httpx.WriteInternal(w, r, c.logger, "client: stat apk", err)
		return
	}
	if !isResume(r.Header.Get("Range")) {
		if wait := c.mayDownload(who); wait > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
			httpx.WriteError(w, r, http.StatusTooManyRequests, httpx.CodeRateLimited,
				"The app was downloaded a moment ago. Try again in a minute.")
			return
		}
	}
	sum, err := c.digest(apk, st)
	if err != nil {
		httpx.WriteInternal(w, r, c.logger, "client: digest apk", err)
		return
	}
	w.Header().Set("Content-Type", "application/vnd.android.package-archive")
	w.Header().Set("Content-Disposition", `attachment; filename="librarian.apk"`)
	// The digest as the ETag, so If-Range resumes only against the same build.
	w.Header().Set("ETag", `"`+sum+`"`)
	http.ServeContent(w, r, clientAPKName, st.ModTime(), f)
}

// isResume reports a Range request that starts past the first byte.
func isResume(header string) bool {
	spec, ok := strings.CutPrefix(header, "bytes=")
	if !ok {
		return false
	}
	start, _, _ := strings.Cut(spec, "-")
	n, err := strconv.ParseInt(strings.TrimSpace(start), 10, 64)
	return err == nil && n > 0
}

// mayDownload records a whole download for who, or says how long until they
// may. Not auth's limiter: that one is per address, so it needs a janitor for
// a map that grows with every caller. This is keyed by person, a handful in a
// household, and keeps a clock tests can move.
func (c *clientAssets) mayDownload(who string) time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if at, ok := c.last[who]; ok {
		if gone := now.Sub(at); gone < clientDownloadEvery {
			return clientDownloadEvery - gone
		}
	}
	c.last[who] = now
	return 0
}

func (s *service) handleClientAPK(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	s.client.serveAPK(s.paced(w, r), r, hex.EncodeToString(user.ID.Bytes[:]))
}
