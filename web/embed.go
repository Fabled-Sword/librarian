// Package web embeds the built SPA and serves it.
//
// The bundle is compiled into the binary rather than shipped beside it, for the
// same reason the migrations are (internal/db/migrations): one artifact, one
// version. A container whose UI and API can disagree is a container where
// "rolled back" means two different things.
package web

import (
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"io/fs"
	"net/http"
	"path"
	"regexp"
	"strings"
)

// all: is required, not decorative. Without it embed skips files and
// directories whose names begin with "." or "_", and SvelteKit puts every
// hashed asset under _app/ — so the plain form silently embeds an HTML shell
// with no JavaScript, and the page loads blank.
//
//go:embed all:build
var assets embed.FS

// shell is the single document adapter-static emits for a client-routed app.
const shell = "index.html"

// versionFile is the build's version, which vite.config.ts has an open tab
// poll (the sveltekit plugin's version.pollInterval).
const versionFile = "_app/version.json"

// Files is the build itself, for listing to a client that keeps a copy of
// the reader's page to read offline.
func Files() fs.FS {
	sub, err := fs.Sub(assets, "build")
	if err != nil {
		panic(err) // Unreachable: the embed directive guarantees the subtree.
	}
	return sub
}

// Handler serves the SPA.
//
// THE THREE CASES, and getting any of them wrong has its own confusing
// symptom.
//
//  1. A CLIENT ROUTE gets the shell, 200. adapter-static with prerender off
//     produces ONE html document and a pile of hashed assets — there is no
//     build/settings/index.html for a file server to find. Without this, every
//     route works when clicked and 404s when reloaded, bookmarked, or opened
//     from a link somebody sent. 200 not 404: a 404 here puts an error page in
//     the browser's history and the router never runs.
//
//  2. A MISSING ASSET stays missing. Anything carrying an extension was asking
//     for a file; answering a script request with HTML turns "the deploy is
//     half-updated" into a parse error somewhere else entirely.
//
//  3. "/" AND "/index.html" GO THROUGH THE SHELL PATH, not the file server.
//     They resolve to a real file, so the obvious code lets the file server
//     handle them — and then the root, the most-visited path there is, is the
//     one copy that misses the no-store header and gets cached across an
//     upgrade.
func Handler() http.Handler {
	return handlerFor(Files())
}

func handlerFor(sub fs.FS) http.Handler {
	files := http.FileServer(http.FS(sub))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")

		if name == "" || name == shell {
			serveShell(w, r, sub)
			return
		}

		if info, err := fs.Stat(sub, name); err == nil && !info.IsDir() {
			// Content-hashed: a new build gives new names, so nothing can be
			// served stale.
			switch {
			case strings.HasPrefix(name, "_app/immutable/"):
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			case name == versionFile:
				// What an open tab polls to learn a new build is out: a cached
				// copy would tell it nothing has changed.
				w.Header().Set("Cache-Control", "no-store")
			}
			files.ServeHTTP(w, r)
			return
		}

		if path.Ext(name) != "" {
			http.NotFound(w, r)
			return
		}

		serveShell(w, r, sub)
	})
}

// serveShell writes the app shell with no-store, and this is the half that
// bites later rather than immediately: the shell names the hashed bundles of
// the build it came from, so a cached copy after an upgrade loads scripts that
// are no longer there. It presents as a blank page for the one user whose
// browser kept it.
func serveShell(w http.ResponseWriter, r *http.Request, sub fs.FS) {
	body, err := fs.ReadFile(sub, shell)
	if err != nil {
		http.Error(w, "the web app is not available", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", shellPolicy(body))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

// THE CONTENT SECURITY POLICY. The ebook reader draws a book's pages
// in same-origin iframes that foliate-js must leave scripts allowed in (a
// WebKit bug), so a book that carries a script would run it as the reader,
// with their session, against this API. The policy is what stops it: scripts
// only from this origin, plus the shell's own inline bootstrap by its hash.
// Blobs are allowed for what a book IS — its pages, pictures, fonts and
// styles arrive as blob: URLs — but never as script.
//
// 'wasm-unsafe-eval' lets PDF.js compile its own WebAssembly image decoders
// (JPEG 2000, JBIG2), served from this origin under /pdfjs/wasm. It allows
// WebAssembly only — a book's script still cannot eval JavaScript.
//
// ENFORCED on every page. It began enforced on the reader's page
// alone and report-only elsewhere, so whatever else it would break showed in
// the console first. Nothing the app draws
// comes from another host — covers and portraits are this server's assets —
// so the rest of the app was moved under it before the instance went public.
//
// frame-ancestors 'self', not 'none': the reader frames a book's pages, and
// nothing outside this origin may frame any page of it.

// inlineScript is an inline <script> in the shell: SvelteKit's bootstrap.
var inlineScript = regexp.MustCompile(`(?s)<script>(.*?)</script>`)

// shellPolicy is the policy for a shell, with a hash for each of its inline
// scripts — computed from the shell itself, so a new build's bootstrap is
// allowed without anybody copying a hash by hand.
func shellPolicy(shell []byte) string {
	scripts := []string{"'self'"}
	for _, m := range inlineScript.FindAllSubmatch(shell, -1) {
		sum := sha256.Sum256(m[1])
		scripts = append(scripts, "'sha256-"+base64.StdEncoding.EncodeToString(sum[:])+"'")
	}
	scripts = append(scripts, "'wasm-unsafe-eval'")
	return strings.Join([]string{
		"default-src 'self'",
		"script-src " + strings.Join(scripts, " "),
		"style-src 'self' 'unsafe-inline' blob:",
		"img-src 'self' data: blob:",
		"font-src 'self' data: blob:",
		"media-src 'self' blob:",
		"connect-src 'self' blob: data:",
		"frame-src 'self' blob:",
		"worker-src 'self' blob:",
		"object-src 'none'",
		"base-uri 'self'",
		"form-action 'self'",
		"frame-ancestors 'self'",
	}, "; ")
}
