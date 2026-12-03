package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
)

func askWebCopy(s *service) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	s.handleWebCopy(rec, httptest.NewRequest(http.MethodGet, "/api/client/web", nil))
	return rec
}

// A client keeping the reader offline is told every file of the build but
// the shell, from the server's root, and a build name that moves with the
// shell.
func TestTheWebCopyListsTheBuildButTheShell(t *testing.T) {
	build := fstest.MapFS{
		"index.html":                       {Data: []byte(`<script src="/_app/immutable/entry/start.abc.js"></script>`)},
		"_app/immutable/entry/start.js":    {Data: []byte("start")},
		"pdfjs/cmaps/Adobe-GB1-UCS2.bcmap": {Data: []byte("cmap!")},
		"favicon.svg":                      {Data: []byte("<svg/>")},
	}
	rec := askWebCopy(&service{web: build})
	if rec.Code != http.StatusOK {
		t.Fatalf("got %d: %s", rec.Code, rec.Body)
	}
	var got webCopy
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]int64{
		"/_app/immutable/entry/start.js":    5,
		"/pdfjs/cmaps/Adobe-GB1-UCS2.bcmap": 5,
		"/favicon.svg":                      6,
	}
	if len(got.Files) != len(want) {
		t.Fatalf("got %+v, want %v", got.Files, want)
	}
	for _, f := range got.Files {
		if want[f.Path] != f.Size {
			t.Errorf("%s: size %d, want %d (listed: %+v)", f.Path, f.Size, want[f.Path], got.Files)
		}
	}
	if len(got.Build) != 16 {
		t.Errorf("build %q: want 16 hex characters", got.Build)
	}

	build["index.html"] = &fstest.MapFile{Data: []byte(`<script src="/_app/immutable/entry/start.def.js"></script>`)}
	var next webCopy
	if err := json.Unmarshal(askWebCopy(&service{web: build}).Body.Bytes(), &next); err != nil {
		t.Fatal(err)
	}
	if next.Build == got.Build {
		t.Errorf("a new shell kept the build name %q", got.Build)
	}
}

// A server with no build says so in words, rather than listing nothing as
// though nothing were needed.
func TestNoWebBuildIsSaid(t *testing.T) {
	rec := askWebCopy(&service{})
	if rec.Code != http.StatusNotFound || errorCode(t, rec) != codeNoWebBuild {
		t.Errorf("got %d %s", rec.Code, rec.Body)
	}
}
