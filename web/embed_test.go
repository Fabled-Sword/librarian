package web

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

// Every page is served under an enforced policy that allows the shell's own
// bootstrap by its hash and no other script (enforced app-wide).
func TestTheShellCarriesItsContentSecurityPolicy(t *testing.T) {
	boot := `__sveltekit = {}; import("./_app/immutable/entry/start.js");`
	sub := fstest.MapFS{shell: {Data: []byte(
		`<!doctype html><html><head><script type="module" src="/x.js"></script></head>` +
			`<body><div><script>` + boot + `</script></div></body></html>`)}}
	sum := sha256.Sum256([]byte(boot))
	hash := "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"

	for _, path := range []string{"/books/b1/read", "/books/b1", "/"} {
		rec := httptest.NewRecorder()
		serveShell(rec, httptest.NewRequest("GET", path, nil), sub)
		if ro := rec.Header().Get("Content-Security-Policy-Report-Only"); ro != "" {
			t.Errorf("%s: the policy is only reported, not enforced", path)
		}
		policy := rec.Header().Get("Content-Security-Policy")
		if policy == "" {
			t.Errorf("%s: no enforced policy (got %v)", path, rec.Header())
			continue
		}
		if !strings.Contains(policy, "frame-ancestors 'self'") || !strings.Contains(policy, "object-src 'none'") {
			t.Errorf("%s: another site could frame the page, or a plugin could load: %s", path, policy)
		}
		if !strings.Contains(policy, "script-src 'self' "+hash) {
			t.Errorf("%s: script-src does not allow the bootstrap by its hash: %s", path, policy)
		}
		// WebAssembly may be compiled (PDF.js's image decoders); JavaScript
		// may not be evaluated.
		if strings.Contains(policy, "'unsafe-eval'") || strings.Contains(policy, "script-src 'self' blob:") {
			t.Errorf("%s: scripts are allowed from somewhere a book could put one: %s", path, policy)
		}
		if !strings.Contains(policy, "'wasm-unsafe-eval'") {
			t.Errorf("%s: PDF.js cannot compile its image decoders: %s", path, policy)
		}
	}
}

// The version an open tab polls is never cached, or a tab would be told
// nothing changed and keep sending what the old build sent. Hashed assets
// still are.
func TestTheVersionAnOpenTabPollsIsNeverCached(t *testing.T) {
	h := handlerFor(fstest.MapFS{
		versionFile:                     {Data: []byte(`{"version":"1"}`)},
		"_app/immutable/entry/start.js": {Data: []byte(`x`)},
	})
	for path, want := range map[string]string{
		"/" + versionFile:                "no-store",
		"/_app/immutable/entry/start.js": "public, max-age=31536000, immutable",
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if got := rec.Header().Get("Cache-Control"); rec.Code != 200 || got != want {
			t.Errorf("%s: %d, Cache-Control %q; want 200 and %q", path, rec.Code, got, want)
		}
	}
}
