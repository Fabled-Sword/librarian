package scanner

import (
	"github.com/Fabled-Sword/librarian/internal/grouping"
)

// What language a scanned directory's book is in, from the files themselves.
//
// HERE, in the package that owns DirectoryScan and MediaFile, and ingest
// calls it to record what a book on the shelf is written in.

// OPFTags is what an ebook states about ITSELF, or the zero Tags.
//
// The .epub of a directory that also holds .azw3, .mobi and .pdf — only the
// first has a package document, and only the scanner's .epub case sets this
// source. Empty for every audiobook, which is what makes the language
// fallbacks below no-ops there.
func OPFTags(files []MediaFile) Tags {
	for _, f := range files {
		if f.Tags.Source == "opf" {
			return f.Tags
		}
	}
	return Tags{}
}

// ProseLanguage is what the book's own TEXT turns out to be written in.
//
// The evidence that outranks every claim about a book, because it is the book.
// The walk fills it by sampling the spine and reading the result through
// grouping.DetectLanguage; it is empty when the sample did not support a
// verdict, which is a real answer and the common safe one.
//
// OPFTags takes the first file carrying a package document, the same choice
// every other OPF-derived field makes: one book, one statement about itself. An
// audiobook reaches none of this — only readEPUB fills the field.
func ProseLanguage(files []MediaFile) string {
	return grouping.NormalizeLanguage(OPFTags(files).TextLanguage)
}

// FileLanguage folds what the FILES claim the language is.
//
// In a real ebook library EPUBs state en, en-us, eng and en-gb, and a few
// state another language or `und`. Those few rarely carry a sidecar saying so.
func FileLanguage(files []MediaFile) string {
	return grouping.NormalizeLanguage(OPFTags(files).Language)
}

// StatedLanguage folds what a sidecar CLAIMS the language is.
//
// This field arrives as up to six
// different spellings of English — "en", "English", "eng", "en-US", "En",
// "en-GB" — because it comes from whatever Audiobookshelf, an audiobook manager
// or an ID3 tag happened to write. Storing them unfolded means nothing can ever filter
// or compare on it.
//
// The ORIGINAL is not lost: what a source claimed is exactly what
// field_provenance is for, and the file it came from is still on disk.
func StatedLanguage(s *Sidecar) string {
	if s == nil {
		return ""
	}
	return grouping.NormalizeLanguage(s.Language)
}

// Language is the language a book should be taken to be in, from the best
// evidence this scan has.
//
// THE PROSE, THEN THE FILE'S CLAIM, THEN THE SIDECAR'S, and every step of that
// order is grounded rather than chosen:
//
//   - The prose is the book. It outranks both claims for the reason the whole
//     of this file exists.
//   - The file's own package document beats the sidecar. The thing that writes
//     a sidecar is the thing that made the wrong match, so a confident sidecar
//     is not evidence against the book's own metadata. Eight foreign EPUBs
//     state their language in their OPF and NOT ONE carries a sidecar saying so.
//   - The sidecar is last and not discarded: it is the only claim an audiobook
//     has, since an audio tag frame has no language field worth trusting.
//
// Empty means NOTHING STATED IT and nothing could read it, which is a real and
// common answer. Every caller has to treat that as silence rather than as a
// disagreement; ingest leaves the stored value alone.
func Language(d DirectoryScan, files []MediaFile) string {
	if prose := ProseLanguage(files); prose != "" {
		return prose
	}
	if claim := FileLanguage(files); claim != "" {
		return claim
	}
	return StatedLanguage(d.Sidecar)
}
