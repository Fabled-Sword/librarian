package api

// THE WEB APP'S OWN FILES, FOR A CLIENT THAT READS OFFLINE.
//
// The Android app reads ebooks in this server's reader page, hosted in a
// WebView (docs/reader-bridge.md). Offline, it serves that page's files from a
// copy it keeps — and it can only keep a copy of what it knows exists. A page
// pulls its scripts in lazily, so watching a session would miss PDF.js on a
// phone that has only opened EPUBs. This lists the whole build instead.
//
// build names the build by its shell: the shell names every hashed bundle the
// build has, so a new build is a new name, and a client with the same name
// already has every file listed.

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"net/http"

	"github.com/Fabled-Sword/librarian/internal/httpx"
)

// webShell is the one document in the build. It is not listed: a client
// fetches it as the reader's page, which is what carries the page's
// Content-Security-Policy.
const webShell = "index.html"

const codeNoWebBuild = "no_web_build"

type webFile struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

type webCopy struct {
	Build string    `json:"build"`
	Files []webFile `json:"files"`
}

// listWebCopy walks a build. Paths are from the server's root, as the page
// asks for them.
func listWebCopy(build fs.FS) (webCopy, error) {
	shell, err := fs.ReadFile(build, webShell)
	if err != nil {
		return webCopy{}, err
	}
	sum := sha256.Sum256(shell)
	out := webCopy{Build: hex.EncodeToString(sum[:8]), Files: []webFile{}}
	err = fs.WalkDir(build, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || name == webShell {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		out.Files = append(out.Files, webFile{Path: "/" + name, Size: info.Size()})
		return nil
	})
	return out, err
}

func (s *service) handleWebCopy(w http.ResponseWriter, r *http.Request) {
	if s.web == nil {
		httpx.WriteError(w, r, http.StatusNotFound, codeNoWebBuild, "This server has no web app to copy.")
		return
	}
	list, err := listWebCopy(s.web)
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "client: list web build", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, list)
}
