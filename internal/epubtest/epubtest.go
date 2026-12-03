// Package epubtest writes small but real EPUB files for tests: a
// container.xml naming the package document, the package document itself,
// and any other entries a test asks for. The book's text is never read by the
// code under test, so there is none unless a test adds it.
package epubtest

import (
	"archive/zip"
	"maps"
	"os"
	"slices"
	"testing"
)

// Write makes an EPUB at path whose package document, opf, sits at opfPath in
// the archive, with extra entries beside it.
func Write(t testing.TB, path, opfPath, opf string, extra map[string][]byte) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z := zip.NewWriter(f)
	put := func(name string, body []byte) {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	put("META-INF/container.xml", []byte(`<?xml version="1.0"?>
<container xmlns="urn:oasis:names:tc:opendocument:xmlns:container" version="1.0">
  <rootfiles><rootfile full-path="`+opfPath+`" media-type="application/oebps-package+xml"/></rootfiles>
</container>`))
	put(opfPath, []byte(opf))
	// In name order, so the same test writes the same bytes every run.
	for _, name := range slices.Sorted(maps.Keys(extra)) {
		put(name, extra[name])
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
}

// Titled is the package document of a book that says only its title and its
// creator, which is all a check of what the file says it is reads.
func Titled(title, creator string) string {
	return `<?xml version="1.0"?>
<package xmlns="http://www.idpf.org/2007/opf" version="2.0">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
    <dc:title>` + title + `</dc:title>
    <dc:creator>` + creator + `</dc:creator>
  </metadata>
</package>`
}

// WriteTitled makes an EPUB at path that names only its title and creator.
func WriteTitled(t testing.TB, path, title, creator string) {
	t.Helper()
	Write(t, path, "content.opf", Titled(title, creator), nil)
}
