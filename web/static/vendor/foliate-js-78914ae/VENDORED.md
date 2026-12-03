# foliate-js, vendored

- Source: https://github.com/johnfactotum/foliate-js
- Commit: 78914ae (2026-05-01), copied unchanged except `pdf.js`.
- Licence: MIT (LICENSE here). Its own vendored zip.js (BSD-3-Clause) and
  fflate (MIT) are in `vendor/`.
- Why here, under `static/`: the files are native ES modules, served as they
  are from the app's own origin and imported at run time by
  `web/src/lib/reader/`. Kept out of the bundle so the type checker and the
  formatter leave them alone, and so view.js's dynamic import of PDF.js is
  never resolved at build time.
- `pdf.js` is Librarian's stub: PDFs open in the PDF reader.
- Not copied: the demo reader (reader.html, reader.js, ui/), dict.js,
  opds.js, quote-image.js, uri-template.js, tests, and vendor/pdfjs.

To update: copy the same files from a newer commit into a directory named for
it, point `FOLIATE` in `web/src/lib/reader/foliate.ts` at it, and delete
this one.
