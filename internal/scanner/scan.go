package scanner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Fabled-Sword/librarian/internal/grouping"
	"github.com/Fabled-Sword/librarian/internal/pathx"
)

// Fingerprint kind codes. These must match the rows seeded in
// fingerprint_kinds; the FK will reject anything else, which is the point of
// having made it a lookup table rather than a CHECK.
const (
	KindSHA256      = "sha256"
	KindAudioStream = "audio_stream_sha256"
	KindDuration    = "duration"
)

// IsBookFile reports whether a name is a book's content by the walk's own
// test: an audio or ebook extension. Anything else in a folder is metadata or
// artwork. Deleting an edition asks it before clearing the folder left behind.
func IsBookFile(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	return AudioExtensions[ext] || EbookExtensions[ext]
}

// AudioExtensions and EbookExtensions are what the walk treats as content.
//
// A library typed 'ebook' holding audio is not a grouping decision. The book is
// catalogued as what it is and an alert asks the operator to move it — see
// ingest.contentOf. Without that fallback, mp3 files in an ebook library would
// be invisible.
var (
	AudioExtensions = grouping.AudioContainers
	// EbookExtensions, like AudioExtensions, is grouping's list, not a second
	// copy of it.
	//
	// grouping.formatSiblings has to ask the same question — "is this a book to
	// read?" — in order to tell one book in several containers from two books
	// in one folder. Two lists would drift, and the drift would surface as a
	// grouping bug rather than as a missing extension. The canonical copy lives
	// in grouping because scanner imports grouping and not the reverse.
	EbookExtensions = grouping.EbookContainers

	// ImageExtensions is what a cover beside a book may be. Deliberately not
	// every format the store can hold: this decides what we go looking for on
	// disk, and a .bmp named cover is not a thing Audiobookshelf or any other
	// audiobook manager writes.
	ImageExtensions = map[string]bool{".jpg": true, ".jpeg": true, ".png": true, ".webp": true}
)

// MediaFile is one file as read from disk.
type MediaFile struct {
	Path        string
	RelPath     string
	SizeBytes   int64
	ModTime     time.Time
	ContentHash string
	StreamHash  string
	Tags        Tags
	Probe       Probe
	// Hollow is an audio file of zeros: room a download client made and
	// never filled. Read on every scan, as the tags are, because it
	// costs 32 KiB a file and a hash reused from the catalogue reads nothing.
	Hollow bool
	// Bonus says the file came from a Supplement or Bonus folder beside the
	// book: kept with the book, never played as it. See foldBonus.
	Bonus bool
}

// ToGrouping converts to the engine's input type.
//
// grouping.File and grouping.Tags are deliberately a SUBSET, not a duplicate:
// the engine sees only what its signals read, so no future scanner field can
// quietly become a grouping input without someone widening this function and
// noticing. That is also why grouping imports nothing from here.
func (m MediaFile) ToGrouping() grouping.File {
	return grouping.File{
		ID:              m.ContentHash,
		Path:            m.RelPath,
		SizeBytes:       m.SizeBytes,
		ModTime:         m.ModTime,
		ContentHash:     m.ContentHash,
		StreamHash:      m.StreamHash,
		DurationSeconds: m.Probe.DurationSeconds,
		Bonus:           m.Bonus,
		Hollow:          m.Hollow,
		Codec:           m.Probe.Codec,
		SampleRate:      m.Probe.SampleRate,
		Channels:        m.Probe.Channels,
		Tags: grouping.Tags{
			Album:       m.Tags.Album,
			AlbumArtist: m.Tags.AlbumArtist,
			Title:       m.Tags.Title,
			Track:       m.Tags.Track,
			Disc:        m.Tags.Disc,
		},
	}
}

// Sidecar is the Audiobookshelf metadata.json found beside nearly every book
// directory Audiobookshelf has handled.
//
// Read as a CLAIM, never as truth. Its runtime can disagree by a third about a pair
// whose audio is identical bar a 128-byte trailer, and a fair share of ebook
// sidecars name a different book than their own directory. It is worth reading
// because it is the only stated runtime available for most of the library, and
// the runtime cross-check needs one.
type Sidecar struct {
	Title     string           `json:"title"`
	Subtitle  string           `json:"subtitle"`
	Authors   []string         `json:"authors"`
	Narrators []string         `json:"narrators"`
	Series    []string         `json:"series"`
	Publisher string           `json:"publisher"`
	Year      string           `json:"publishedYear"`
	ISBN      string           `json:"isbn"`
	ASIN      string           `json:"asin"`
	Language  string           `json:"language"`
	Abridged  bool             `json:"abridged"`
	Chapters  []SidecarChapter `json:"chapters"`
	// Genres and Tags are what the book is ABOUT. Most sidecars carry a genre
	// and some carry tags — and `tags` is the cleaner of the two by some
	// distance: values from Audible's own taxonomy, against genre values drawn
	// from several vocabularies that do not agree.
	Genres []string `json:"genres"`
	Tags   []string `json:"tags"`
	// Description is the publisher's blurb. Most sidecars carry one, and it was the largest single thing missing from a book page:
	// the detail view had a format, a runtime and nothing to read.
	Description string `json:"description"`
}

// SidecarChapter is one entry of the sidecar's chapter list.
//
// Named rather than anonymous so callers and tests can construct one. The
// boundaries are floats because the source writes them that way — 4399.140875
// is a real value, and it says plainly that these are
// derived rather than authored.
type SidecarChapter struct {
	ID    int     `json:"id"`
	Start float64 `json:"start"`
	End   float64 `json:"end"`
	Title string  `json:"title"`
}

// minChapterCoverage is how much of a directory a chapter list must account
// for before it may be read as a runtime.
//
// Audiobookshelf derives chapters from the files present, so a healthy list has
// roughly one entry per file. When its match failed it wrote a STUB instead —
// and real libraries are full of them: 39 files with two chapters, or 416
// files with 24. A provider-authored
// list is the other healthy shape and passes easily, because a real book has
// far more chapters than a single-file rip has files.
//
// Half is deliberately loose. The lists this rejects cover well under half
// their directory; nothing real sits near the line, and the point is to
// reject a stub, not to police how a rip was chaptered.
const minChapterCoverage = 0.5

// StatedRuntime returns the runtime the sidecar implies, or 0.
//
// audioFiles is how many audio files the sidecar sits beside, and it is not
// decoration: the furthest chapter end is only this book's runtime if the
// chapters describe this book. See minChapterCoverage — a list that covers a
// twentieth of the directory is not a shorter runtime, it is no runtime, and
// returning it as one is how an unreliable number reached the review queue
// wearing the authority of a measurement.
func (s *Sidecar) StatedRuntime(audioFiles int) float64 {
	if s == nil || len(s.Chapters) == 0 {
		return 0
	}
	if float64(len(s.Chapters)) < minChapterCoverage*float64(audioFiles) {
		return 0
	}
	if joinedLists(s.Chapters) {
		return 0
	}
	var max float64
	for _, c := range s.Chapters {
		// A chapter that starts and ends at the same instant marks a POINT,
		// not a span, so it cannot extend a runtime. True of any chapter list,
		// and load-bearing for one: `下 - The Time Machine (2021)` carries two
		// chapters, the first ending at the file's real 16.18h and the second
		// pinned at 821906931995.12 both ends — 26,000 years, under a mojibake
		// title. Taking the furthest end read that as the stated runtime and
		// put "-100.0%" in front of a reader as though it were arithmetic.
		//
		// Other sidecars carry a zero-length chapter without being corrupt;
		// skipping it changes nothing for them, because their empty chapter is
		// never the furthest anyway.
		if c.End == c.Start {
			continue
		}
		if c.End > max {
			max = c.End
		}
	}
	return max
}

// joinedLists says whether a chapter list is two lists end to end, which
// states no one runtime. The Story Girl's sidecar, written by another
// tool after the import, holds 28 chapters "001".."028" ending at the file's
// real 17.95h, then "001", "003".."060" carrying on to 39.40h — past the end of
// the audio — and sent a single, whole m4b to review against it.
//
// Only a list whose every titled chapter is a bare number, and whose numbers go
// back: there the numbering IS the list's own count, and counting again is a
// second list. A trailing number restarts in honest lists all the time — a
// "Chapter 1" per part, "Pt 01 Of 66", "Track 1" per disc — and in a good share of
// chaptered sidecars; the bare-number form, only in a corrupt one.
// Refusing costs only a corroboration: the runtime check falls silent.
func joinedLists(chapters []SidecarChapter) bool {
	prev, numbered := -1, 0
	for _, c := range chapters {
		title := strings.TrimSpace(c.Title)
		if title == "" {
			continue
		}
		n, err := strconv.Atoi(title)
		if err != nil || n < 0 {
			return false
		}
		if numbered > 0 && n <= prev {
			return true
		}
		prev, numbered = n, numbered+1
	}
	return false
}

// DirectoryScan is one directory's worth of findings.
type DirectoryScan struct {
	Dir     string // relative to the root folder
	AbsDir  string
	Audio   []MediaFile
	Ebooks  []MediaFile
	Sidecar *Sidecar
	// PackageFiles is every standalone OPF package document in the directory
	// — Calibre's `Title - Author.opf` — read with the same parser as the one
	// inside an EPUB. Use Package(), which refuses to choose between two.
	PackageFiles []Tags
	OtherFiles   []string
	// Images is every image file sitting beside the book, absolute, ordered
	// best cover candidate first. PATHS rather than bytes: the walk visits
	// every directory in the library before anything is ingested, and holding
	// a 2 MB jacket per directory for the duration would be hundreds of
	// megabytes of nothing. Ingest reads them when it gets to that book.
	//
	// ALL of them, not just the winner, because the winner is a guess. A
	// directory out of Audiobookshelf routinely holds the jacket that matched
	// plus the one that was there before, and which of those is the right
	// book — or the right LANGUAGE of the right book — is a judgement no
	// filename ranking can make. Ingest files each one as a candidate so the
	// operator can pick, which is the only reliable answer.
	Images []string
	// CoverPath is the one Images entry good enough to use unattended, or
	// empty. Deliberately stricter than Images: see imageRank.
	CoverPath string
	// Arriving says files may still be landing in this folder: see
	// Options.ArrivalSettle. A book not yet in the catalogue waits for a
	// later scan rather than being decided on part of its files.
	Arriving bool
	// Discs says this book was folded together from disc folders, so
	// its files may still be catalogued as one book per disc from before the
	// scan knew to fold them. Ingest joins those; see ingest.joinDiscs.
	Discs bool
	// CollectionTop says the top folder is a collection, not an author.
	// Set by MarkCollections, which needs every scan of the root.
	CollectionTop bool
	// CueSheets are the directory's .cue files that time at least one track.
	// Chapters read them; see CueTracksFor.
	CueSheets []CueSheet
	// nfos are the .nfo files that named a title or an author. One becomes
	// the Sidecar when the folder has no metadata.json; see adoptNFO.
	nfos []*Sidecar
	// Warnings are scan-time observations that are nobody's grouping decision:
	// audio in an ebook library, a directory with metadata and no payload.
	Warnings []string
}

// Package is the directory's standalone OPF, when there is exactly one.
//
// TWO IS NONE. A folder holding two package documents holds the metadata of
// two copies Calibre saw here, and nothing says which describes the file that
// is here now — so neither is read as this book's. Real folders are
// sometimes like that.
func (d DirectoryScan) Package() *Tags {
	if len(d.PackageFiles) != 1 {
		return nil
	}
	return &d.PackageFiles[0]
}

// Candidate builds the grouping engine's input for this directory.
func (d DirectoryScan) Candidate() grouping.Candidate {
	c := grouping.Candidate{
		Dir:                  d.Dir,
		StatedRuntimeSeconds: d.Sidecar.StatedRuntime(len(d.Audio)),
	}
	for _, f := range d.Content() {
		c.Files = append(c.Files, f.ToGrouping())
	}
	return c
}

// Content is the pile of files that ARE the book.
//
// AUDIO FIRST, ebooks only when there is no audio — the same asymmetry as
// ingest.contentOf, and for the same reason it gives: an audiobook routinely
// ships with a bonus PDF, so "whichever pile is non-empty" is ambiguous while
// "audio unless there is none" is not. Returning the union would put that PDF
// into the audiobook's assembly, where it would disagree about release name
// and track numbers and send a working book to review.
//
// Ebooks belong here as much as audio, and leaving them out is not a
// simplification. Ingest writes a media_files row for every content file, but
// it writes grouping_members from the ASSEMBLY — so an ebook directory got its
// files, its work, its edition and its grouping decision, and NOT ONE MEMBER
// ROW. Nothing connected the epub to the book it belonged to, existingGrouping
// found nothing on the next scan, and every rescan built a second complete
// copy of the entire ebook library. Two real `The Monster Men [Dramatized
// Adaptation]` directories had become six catalogue entries.
//
// This can still disagree with contentOf in exactly one shape: an EBOOK
// library holding a directory with both epubs and audio, where contentOf takes
// the epubs and this takes the audio. Such directories
// are rare, and ingest no longer depends on the two
// agreeing — see the member loop, which files anything the assembly missed
// rather than storing a file it never grouped.
func (d DirectoryScan) Content() []MediaFile {
	if len(d.Audio) > 0 {
		return d.Audio
	}
	return d.Ebooks
}

// FiledSeries is the series a directory is FILED under, and where in it.
//
// The path, which is the fallback rather than the primary source — see
// SeriesEntries, which prefers the sidecar. Most audiobooks sit at
// Author/Series/Book with the position on the front of the leaf:
//
//	Erckmann-Chatrian/Romans Nationaux/7 - The Polish Jew (2017)
//
// Exactly three segments, never two and never four. A two-segment path is
// Author/Book with no series — which is the whole of the ebook library, so
// this returns nothing there rather than mistaking an author for a series.
// Deeper trees are rare and are not guessed at.
//
// The name comes back as FILED, for display. Folding it for comparison is
// grouping.NormalizeTitle's job, and it already handles the case that matters
// here: three spellings of "Alice's Adventures in Wonderland" — curly
// apostrophe, straight, and one without the article — can be three
// directories holding books of one series.
func (d DirectoryScan) FiledSeries() (name, position string) {
	parts := strings.Split(d.Dir, "/")
	if len(parts) != 3 {
		return "", ""
	}
	name = strings.TrimSpace(parts[1])
	// A shop's shelf label is not a series, and the position that comes with
	// one is an index into a browse list. Both are dropped together.
	if name == "" || grouping.IsStoreCategory(name) {
		return "", ""
	}
	return name, grouping.FiledPosition(parts[2])
}

// SeriesEntry is one series a book belongs to, and where in it.
type SeriesEntry struct {
	Name     string
	Position string
}

// SeriesEntries is every series this book is in, best source first.
//
// THE SIDECAR WINS, and coverage is why: Audiobookshelf fills `series` on
// most audiobooks and on many ebooks, as "Name #Position" strings. The path
// carries it for audiobooks and for nothing at all in an ebook library filed
// flat as Author/Book. So the sidecar reaches far more books than the path,
// and it is also the only source that can put an ebook in a series.
//
// A LIST, because the sidecar is one — a book genuinely sits in more than one
// series. `Through the Looking-Glass` is book 2 of the
// Alice and number 128 of the SF Masterworks imprint, and both
// are true.
//
// The path is used only when the sidecar offers nothing. It is not merged in:
// where both exist the sidecar is what the path was derived from in the first
// place, and adding it back would file most books in the same series twice
// under two spellings.
func (d DirectoryScan) SeriesEntries() []SeriesEntry {
	var out []SeriesEntry
	if d.Sidecar != nil {
		for _, raw := range d.Sidecar.Series {
			if name, position, ok := grouping.ParseSeries(raw); ok {
				out = append(out, SeriesEntry{Name: name, Position: position})
			}
		}
	}
	if len(out) > 0 {
		return out
	}
	// WHAT THE BOOK SAYS ABOUT ITSELF, ahead of what its folder implies. Many
	// EPUBs carry `calibre:series`, and some carry EPUB 3's
	// `belongs-to-collection`; an ebook library is filed flat as Author/Book,
	// so FiledSeries below reaches NONE of it. This is the only source that can
	// put an ebook in a series at all.
	//
	// After the sidecar, for the same reason the path is: where a provider
	// filled the sidecar, that name is the better one. Disjoint in practice
	// anyway — an audiobook has no package document, and the EPUBs that
	// state nothing fall through to the path exactly as they did before.
	//
	// The FIRST file that states one. A directory's EPUB and its MOBI are the
	// same book, so reading past the first buys nothing.
	for _, f := range d.Content() {
		if name := strings.TrimSpace(f.Tags.Series); name != "" {
			return []SeriesEntry{{Name: name, Position: strings.TrimSpace(f.Tags.SeriesIndex)}}
		}
	}
	if name, position := d.FiledSeries(); name != "" {
		return []SeriesEntry{{Name: name, Position: position}}
	}
	return nil
}

// Subject builds the Stage B input for this directory.
//
// FilesComplete is true because a scan holds every file, unlike the test
// fixtures which hold a sample. That is the difference between proposing a
// merge and performing one.
// DirTitle is the book's title as the OPERATOR filed it: the directory name.
//
// The single source of truth for "what is this book called", shared with the
// ingest so the catalogue and the grouping engine cannot disagree about it.
// They did disagree, and it was the cause of a whole class of false merges —
// see Subject below.
func (d DirectoryScan) DirTitle() string {
	base := d.Dir
	if i := strings.LastIndexByte(base, '/'); i >= 0 {
		base = base[i+1:]
	}
	base = strings.TrimSpace(base)
	// A folder named only for its edition — `Captain Blood/Abridged` — holds
	// the book its PARENT names. Read as a title, "Abridged" put 27
	// books on the shelf called Abridged and Unabridged. The qualifier is not
	// lost: BookName carries it as the edition.
	if parent := d.qualifiedParent(); parent != "" {
		base = parent
	}
	// Only when there is no directory name at all, which means the root itself.
	if base == "" && d.Sidecar != nil {
		base = strings.TrimSpace(d.Sidecar.Title)
	}
	return base
}

// BookTitle is what the book is CALLED, as opposed to how it was filed.
//
// DirTitle is the folder name verbatim — "1 - The Monster Men (2012)". That is the
// right answer to "where did the operator put this" and the wrong answer to
// "what is this book", and using it for the second is what put a series
// position and a year on every title in the catalogue.
//
// It is also what sorted the library. sort_title was derived from the same
// string, so the shelf ordered by leading digit: 0.3, 10, 1, 11, 1-2, 13, 15,
// 18. And Stage B buckets candidate pairs on the normalised title, so
// "1 - The Monster Men (2007)" and "1 - The Monster Men (2012)" hashed to different buckets
// and the two recordings of one book were never even proposed as a pair.
//
// One function, used by the catalogue AND by the grouping engine, for the
// reason recorded on Subject below: the two deriving a title separately is a
// defect this file has already had once.
func (d DirectoryScan) BookTitle() string {
	if t := d.BookName().Title; t != "" {
		return t
	}
	return strings.TrimSpace(d.DirTitle())
}

// BookName is the directory leaf taken apart — see grouping.ParseName.
//
// Stripping only a position and a year would let an EDITION ride into the
// catalogue fused to the title: "The Monster Men - GraphicAudio". Three
// editions of The Monster Men are all called "The Monster Men"; what tells them
// apart is a marker that needs its own column, not a longer title.
//
// Returned whole rather than as a title, so ingest can take the marker and the
// part from the same parse the title came from. Parsing twice is how two
// callers come to disagree about what a name says.
func (d DirectoryScan) BookName() grouping.Name {
	n := grouping.ParseName(d.DirTitle())
	// The folder's own qualifier wins over anything the parent's name was
	// read as: it is the one thing telling this recording from its sibling,
	// and two siblings sharing the parent's marker would be told apart by
	// nothing.
	if d.qualifiedParent() != "" {
		n.Edition = strings.TrimSpace(strings.Trim(path.Base(d.Dir), "[]() "))
	}
	return n
}

// qualifiedParent is the parent folder's name when this folder is named only
// for its edition, and "" otherwise — including when there is no parent to
// name the book, where the qualifier is all there is.
func (d DirectoryScan) qualifiedParent() string {
	parent, leaf := path.Split(d.Dir)
	parent = strings.TrimSuffix(parent, "/")
	if parent == "" || !grouping.IsQualifierFolder(leaf) {
		return ""
	}
	return strings.TrimSpace(path.Base(parent))
}

// SidecarIsAboutThisBook reports whether the sidecar's title agrees with the
// directory it sits in.
//
// A sidecar with NO title cannot contradict anything, so it is trusted: an
// untitled sidecar carrying a valid ASIN is still worth having.
//
// The directory side goes through NormalizeFiledTitle, not NormalizeTitle. A
// filed name carries a series position and a year that a title does not, and
// comparing them raw almost never agreed across a library's sidecar-bearing
// directories — so this check, written to reject the sidecars that name a
// different book, was rejecting nearly all of them
// and no sidecar identifier was ever trusted. See NormalizeFiledTitle.
func (d DirectoryScan) SidecarIsAboutThisBook() bool {
	if d.Sidecar == nil {
		return false
	}
	t := strings.TrimSpace(d.Sidecar.Title)
	if t == "" {
		return true
	}
	return grouping.NormalizeTitle(t) == grouping.NormalizeFiledTitle(d.DirTitle())
}

func (d DirectoryScan) Subject(assembly grouping.Assembly) grouping.Subject {
	s := grouping.Subject{
		ID:                   d.Dir,
		Dir:                  d.Dir,
		Files:                grouping.Played(assembly.Ordered),
		FilesComplete:        true,
		StatedRuntimeSeconds: d.Sidecar.StatedRuntime(len(d.Audio)),
	}

	// THE TITLE COMES FROM THE DIRECTORY, not the sidecar, and this is the same
	// precedence ingest.titleFor uses for the catalogue — deliberately, because
	// the two disagreeing is what produced a queue full of false merges.
	//
	// Through BookTitle, so the filing decoration is off. Bucketing on the raw
	// folder name meant two recordings of one book filed under different years
	// never landed in the same bucket and were never offered as a pair.
	//
	// A fair share of ebook sidecars name
	// a DIFFERENT book than their own directory — a warehouse SKU, a bare ASIN,
	// an unrelated novel. The catalogue already knew that and preferred the
	// directory. This did not: it took the sidecar's word, so every folder whose
	// sidecar lied got that book's identity, and CandidatePairs then bucketed
	// them together on "same normalised title" and proposed merging unrelated
	// books at 40% confidence.
	s.Identity.Title = d.BookTitle()

	// Identifiers only from a sidecar that is talking about THIS book. A sidecar
	// naming a different novel carries that novel's ASIN too, and an identifier
	// is trusted more strongly than a title — so an unchecked one merges harder
	// and more wrongly than the title ever could.
	if d.SidecarIsAboutThisBook() {
		s.Identity.ASIN = strings.TrimSpace(d.Sidecar.ASIN)
		s.Identity.ISBN = strings.TrimSpace(d.Sidecar.ISBN)
	}

	// THE AUTHOR COMES FROM THE TREE, for the same reason the title does and
	// then some: a sidecar author field carries narrators and studios,
	// and this name is what decides whether two formats of one title are
	// automatically one work. The folder is the library's own filing, and it
	// cannot disagree with itself.
	if filed := d.FiledAuthor(); filed != "" {
		s.Identity.Authors = []string{filed}
	} else if d.CollectionTop {
		// A collection's folder names nobody; its files do.
		s.Identity.Authors = d.TagAuthors()
	}
	return s
}

// Options tunes a scan. Zero values are the sane defaults.
type Options struct {
	// Format is the owning library's type, 'audiobook' or 'ebook'. Used to
	// raise the mismatch warning, never to skip files: a file in the wrong
	// library must be reported, not silently dropped.
	Format string

	// SkipHashing omits content and stream hashes. Only for a fast inventory
	// pass — grouping cannot merge anything without them.
	SkipHashing bool

	// KnownHashes returns the hashes already recorded for this file, and
	// whether they may be reused — the whole of the incremental scan.
	//
	// THE SKIP IS ON THE HASHES, NOT ON THE READ, and the distinction is the
	// difference between a faster scan and a worse one. ReadFile does two
	// unrelated jobs: it reads tags and probes from HEADERS, which is tens of
	// kilobytes and milliseconds, and it hashes the WHOLE FILE twice, which is
	// where the hours go. The grouping engine's album and track signals are
	// computed from those tags, so skipping the read entirely would make an
	// incremental scan produce quietly worse grouping than a full one — a far
	// nastier failure than being slow.
	//
	// Identity is unaffected: a MOVED file arrives with a path this has never
	// seen, so it is hashed, and UpsertMediaFileByHash finds the same hash and
	// updates the path on the existing row. The book survives, exactly as it
	// does today. Nothing here can change which book a file belongs to.
	//
	// Nil means hash everything, which is what a full rescan passes.
	KnownHashes func(path string, size int64, mtime time.Time) (content, stream string, ok bool)

	// OnFile, when set, is called after each media file is read — which is
	// after it has been HASHED, and hashing is where a scan spends its hours.
	//
	// It exists because the walk is the silent half: ScanRoot reads and hashes
	// every file before it returns, so a caller watching only its return value
	// sees nothing at all for however long that takes. On a large library
	// that is thousands of files and hours of NFS reads, during which a scan is
	// indistinguishable from a hang.
	//
	// `files` counts what has been read, `dirs` how many directories hold
	// content so far. Called on the walking goroutine, so an implementation
	// that blocks slows the scan — throttling is the caller's, which is the
	// same contract ingest.Runner.OnProgress has.
	OnFile func(files, dirs int)

	// MinSettleAge refuses files modified within this window.
	//
	// The import race, not a nicety: a file is copied into place and a scan
	// reads it while the write is still going, so the scanner hashes a
	// truncated file. That hash then becomes the file's identity.
	//
	// LOAD-BEARING WITHOUT A WATCHER: the race is the scan arriving
	// mid-write, and a scheduled or queued scan can do that as easily as an
	// event could.
	// Default 5s when zero.
	MinSettleAge time.Duration

	// ArrivalSettle marks a folder as still arriving (DirectoryScan.Arriving)
	// when the folder itself, or a hidden file in it, changed within this
	// window. Zero turns the check off.
	//
	// The folder's own mtime, not its files': a tool that copies a book in
	// file by file (a hidden temp name, then a rename) often keeps each
	// file's original mtime, so only the folder shows that something just
	// landed in it, and only the temp file shows a copy still going.
	ArrivalSettle time.Duration

	// Only limits the walk to these folders and what is under them:
	// what an import filled. The walk still starts at the root, so a book's
	// place in the tree (author, series) reads as it does in a whole walk;
	// it just goes down no branch that leads to none of them. Empty is the
	// whole root.
	Only []string
}

// reaches reports whether the walk goes into dir: it is one of Only, under
// one, or on the way down to one.
func (o Options) reaches(dir string) bool {
	if len(o.Only) == 0 {
		return true
	}
	for _, target := range o.Only {
		if pathx.Within(dir, target) || pathx.Within(target, dir) {
			return true
		}
	}
	return false
}

// Takes reports whether a file at path is read: it is under one of Only, or
// Only is empty. Ingest asks it too, of the paths it would conclude are gone.
func (o Options) Takes(path string) bool {
	if len(o.Only) == 0 {
		return true
	}
	for _, target := range o.Only {
		if pathx.Within(path, target) {
			return true
		}
	}
	return false
}

// DefaultArrivalSettle is the ArrivalSettle a library scan uses. Long enough
// to span the pause between one file of a book landing and the next starting,
// short beside the hour between scheduled scans.
const DefaultArrivalSettle = 2 * time.Minute

// justChanged reports whether an entry was modified within ArrivalSettle.
func (o Options) justChanged(d fs.DirEntry) bool {
	if o.ArrivalSettle <= 0 {
		return false
	}
	info, err := d.Info()
	return err == nil && time.Since(info.ModTime()) < o.ArrivalSettle
}

func (o Options) settleAge() time.Duration {
	if o.MinSettleAge <= 0 {
		return 5 * time.Second
	}
	return o.MinSettleAge
}

// ScanRoot walks one root folder and returns a DirectoryScan per directory that
// holds content.
//
// The context is honoured between files. A scan of a large library reads
// tens of gigabytes to hash it, and a person who cancels expects it to stop.
func ScanRoot(ctx context.Context, root string, opt Options) ([]DirectoryScan, error) {
	byDir := map[string]*DirectoryScan{}
	filesRead := 0

	// Nil-safe, so every call site stays a bare `progress()`.
	progress := func() {
		if opt.OnFile != nil {
			opt.OnFile(filesRead, len(byDir))
		}
	}

	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			// One unreadable directory must not abandon the rest of the
			// library. It is reported where it happened and the walk goes on.
			if d != nil && d.IsDir() {
				dir := filepath.Dir(path)
				ds := ensureDir(byDir, root, dir)
				ds.Warnings = append(ds.Warnings, fmt.Sprintf("unreadable: %s: %v", path, err))
				return fs.SkipDir
			}
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if d.IsDir() {
			// A DOT-DIRECTORY IS NOT CONTENT, and its whole subtree is skipped
			// rather than walked. By convention in a media tree these are
			// machinery, not books: another tool's `.incoming` staging folder,
			// `.Trash-1000`, `@eaDir`'s dotted siblings, `.stfolder`.
			//
			// This is load-bearing for two things beyond tidiness. A staging
			// folder can live INSIDE a library root, so without this a scan
			// catalogues half-copied files as books — and a supersede stages a
			// verified copy beside the one it replaces, so without this a scan
			// racing the swap catalogues the staged copy as a second edition.
			//
			// Never the root itself: a library root may legitimately be a
			// hidden directory, and skipping it would silently scan nothing
			// while reporting a clean walk.
			if path != root && strings.HasPrefix(d.Name(), ".") {
				return fs.SkipDir
			}
			if !opt.reaches(path) {
				return fs.SkipDir
			}
			if path != root && opt.justChanged(d) {
				ensureDir(byDir, root, path).Arriving = true
			}
			return nil
		}
		name := d.Name()
		if strings.HasPrefix(name, ".") {
			// Dotfiles, and the macOS ._ resource forks that come with them.
			// One still being written is a copy in progress.
			if opt.justChanged(d) {
				ensureDir(byDir, root, filepath.Dir(path)).Arriving = true
			}
			return nil
		}
		if !opt.Takes(path) {
			return nil // on the way down to a folder Only names, not in one
		}
		ext := strings.ToLower(filepath.Ext(name))
		dir := filepath.Dir(path)
		ds := ensureDir(byDir, root, dir)

		switch {
		case name == "metadata.json":
			if sc, err := readSidecar(path); err == nil {
				ds.Sidecar = sc
			} else {
				ds.Warnings = append(ds.Warnings, fmt.Sprintf("unreadable sidecar %s: %v", name, err))
			}
			return nil
		case ext == ".nfo":
			ds.OtherFiles = append(ds.OtherFiles, name)
			if sc, err := ReadNFO(path); err == nil && sc != nil {
				ds.nfos = append(ds.nfos, sc)
			}
			return nil
		case ext == ".cue":
			ds.OtherFiles = append(ds.OtherFiles, name)
			if sheet, err := ReadCue(path); err != nil {
				ds.Warnings = append(ds.Warnings, fmt.Sprintf("unreadable cue sheet %s: %v", name, err))
			} else if sheet != nil {
				ds.CueSheets = append(ds.CueSheets, *sheet)
			}
			return nil
		case ext == ".opf":
			// Kept in OtherFiles too, as it always was: anything reading that
			// list for "what else is in this folder" still sees it.
			ds.OtherFiles = append(ds.OtherFiles, name)
			if t, err := ReadPackageFile(path); err == nil {
				// Librarian's own metadata.opf restates the catalogue; reading
				// it back would turn the catalogue's guesses into claims.
				if !t.OwnRecord {
					ds.PackageFiles = append(ds.PackageFiles, t)
				}
			} else {
				ds.Warnings = append(ds.Warnings, fmt.Sprintf("unreadable package file %s: %v", name, err))
			}
			return nil
		case AudioExtensions[ext], EbookExtensions[ext]:
			// fall through
		default:
			if ImageExtensions[ext] {
				ds.Images = append(ds.Images, path)
			}
			ds.OtherFiles = append(ds.OtherFiles, name)
			return nil
		}

		info, err := d.Info()
		if err != nil {
			ds.Warnings = append(ds.Warnings, fmt.Sprintf("stat %s: %v", name, err))
			return nil
		}
		if age := time.Since(info.ModTime()); age < opt.settleAge() {
			ds.Warnings = append(ds.Warnings,
				fmt.Sprintf("skipped %s: modified %s ago, still settling", name, age.Round(time.Second)))
			return nil
		}

		mf, err := ReadFile(path, root, opt)
		if err != nil {
			ds.Warnings = append(ds.Warnings, fmt.Sprintf("read %s: %v", name, err))
			return nil
		}
		filesRead++
		progress()

		// Sorted by what the file IS, never by what the library expects. The
		// walk reports; deciding which of these two piles is the book belongs
		// to ingest, which is the only place that knows whether the other pile
		// is empty. See ingest.contentOf.
		//
		// No warning per file here: an audiobook with a bonus PDF is perfectly
		// fine, and a genuinely misfiled book would raise one identical alert
		// per file, collapsing into a single row naming whichever file was
		// walked last.
		if AudioExtensions[ext] {
			ds.Audio = append(ds.Audio, mf)
		} else {
			ds.Ebooks = append(ds.Ebooks, mf)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	for _, ds := range byDir {
		adoptPackage(ds)
		adoptNFO(ds)
	}
	foldDiscs(byDir, root)
	foldBonus(byDir, root)

	out := make([]DirectoryScan, 0, len(byDir))
	for _, ds := range byDir {
		// Before the ghost-entry check, not after: a directory with a sidecar
		// and a jacket but no book still reports what it found.
		sortImages(ds)
		if len(ds.Audio) == 0 && len(ds.Ebooks) == 0 {
			if ds.Sidecar != nil || len(ds.PackageFiles) > 0 {
				// A ghost entry: metadata and a cover, no book, or a sidecar
				// alone. Reported, never catalogued.
				//
				// A Calibre OPF counts as metadata too. Many
				// sit in folders with no book file — the leftovers of a copy
				// that moved or went — and before the walk read OPFs those
				// folders were not reported at all.
				ds.Warnings = append(ds.Warnings, "metadata present but no book file — ghost entry")
				out = append(out, *ds)
			}
			continue
		}
		sortFiles(ds.Audio)
		sortFiles(ds.Ebooks)
		out = append(out, *ds)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Dir < out[j].Dir })
	return out, nil
}

func ensureDir(m map[string]*DirectoryScan, root, dir string) *DirectoryScan {
	if ds, ok := m[dir]; ok {
		return ds
	}
	rel, err := filepath.Rel(root, dir)
	if err != nil || rel == "." {
		rel = ""
	}
	ds := &DirectoryScan{Dir: rel, AbsDir: dir}
	m[dir] = ds
	return ds
}

// sortFiles puts a directory in playback order.
//
// Natural sort, shared with the engine rather than reimplemented: media
// filenames commonly end in an unpadded "(N)", so lexical
// order plays 1, 10, 100 and is wrong for every multi-file book.
func sortFiles(files []MediaFile) {
	sort.SliceStable(files, func(i, j int) bool {
		// Bonus material after the book, whatever it is called.
		if files[i].Bonus != files[j].Bonus {
			return !files[i].Bonus
		}
		return grouping.NaturalLess(files[i].RelPath, files[j].RelPath)
	})
}

// ReadSidecar reads an Audiobookshelf metadata.json, for enrichment to read a
// book's own sidecar again.
func ReadSidecar(path string) (*Sidecar, error) { return readSidecar(path) }

func readSidecar(path string) (*Sidecar, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var s Sidecar
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, err
	}
	// A tag writer's placeholder echo is not a subtitle; see
	// grouping.PlaceholderSpellings. Cleared at the read so no consumer can
	// forget to. Series placeholders are rejected by grouping.ParseSeries, the
	// one reader of that field.
	if grouping.IsPlaceholder(s.Subtitle, "subtitle") {
		s.Subtitle = ""
	}
	return &s, nil
}

// ReadFile reads one file's identity, tags and probe.
// MtimeEqual compares two modification times as the DATABASE can store them.
//
// A filesystem reports nanoseconds; Postgres timestamptz keeps microseconds. So
// a round-tripped mtime never equals the one on disk, and a naive == turns the
// incremental scan into a feature that looks implemented and skips nothing,
// forever, with no symptom but slowness.
func MtimeEqual(a, b time.Time) bool {
	return a.Truncate(time.Microsecond).Equal(b.Truncate(time.Microsecond))
}

func ReadFile(path, root string, opt Options) (MediaFile, error) {
	f, err := os.Open(path)
	if err != nil {
		return MediaFile{}, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return MediaFile{}, err
	}
	rel, err := filepath.Rel(root, path)
	if err != nil {
		rel = path
	}
	m := MediaFile{
		Path:      path,
		RelPath:   rel,
		SizeBytes: info.Size(),
		ModTime:   info.ModTime().UTC(),
	}
	ext := strings.ToLower(filepath.Ext(path))

	if t, err := readTags(f, m.SizeBytes, ext); err == nil {
		m.Tags = t
	}
	if p, err := probeFile(f, m.SizeBytes, ext); err == nil {
		m.Probe = p
	}
	if m.Probe.AudioEnd == 0 {
		m.Probe.AudioEnd = m.SizeBytes
	}
	if AudioExtensions[ext] {
		if hollow, err := Hollow(f, m.SizeBytes); err == nil {
			m.Hollow = hollow
		}
	}

	// Reuse before re-reading. mtimeEqual, not ==, because the two clocks
	// disagree about precision and a naive comparison silently never matches.
	if opt.KnownHashes != nil {
		if content, stream, ok := opt.KnownHashes(path, m.SizeBytes, m.ModTime); ok {
			m.ContentHash, m.StreamHash = content, stream
			return m, nil
		}
	}

	if !opt.SkipHashing {
		if m.ContentHash, err = hashRange(f, 0, m.SizeBytes); err != nil {
			return m, err
		}
		// The audio-stream hash is the one that can decide identity. It is
		// computed for audio only: an EPUB has no stream to demux, and the
		// content hash is already the right answer for a file format where
		// tags and payload are not separable.
		if AudioExtensions[ext] && m.Probe.AudioEnd > m.Probe.AudioOffset {
			if m.StreamHash, err = hashRange(f, m.Probe.AudioOffset, m.Probe.AudioEnd); err != nil {
				return m, err
			}
		}
	}
	return m, nil
}

// hashRange hashes [start, end) of the file.
//
// A bounded SectionReader rather than a read-to-EOF, and that is load-bearing
// for the stream hash: reading to the end swallows the trailing ID3v1 tag, which
// is exactly the 128 bytes the audio fingerprint exists to exclude. The fixture
// extractor had this bug and it made one The Beasts of Tarzan file in six hash
// differently.
func hashRange(f *os.File, start, end int64) (string, error) {
	if end <= start {
		return "", nil
	}
	h := sha256.New()
	if _, err := io.Copy(h, io.NewSectionReader(f, start, end-start)); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Fingerprints returns the rows to write to file_fingerprints for a file.
func (m MediaFile) Fingerprints() map[string]string {
	out := map[string]string{}
	if m.ContentHash != "" {
		out[KindSHA256] = m.ContentHash
	}
	if m.StreamHash != "" {
		out[KindAudioStream] = m.StreamHash
	}
	if m.Probe.DurationSeconds > 0 {
		// Rounded to the second. Stored as a fingerprint so near-duplicate
		// search can bucket on it without joining the probe columns, and
		// rounded because sub-second precision would make two encodes of one
		// recording look distinct.
		out[KindDuration] = strconv.Itoa(int(m.Probe.DurationSeconds + 0.5))
	}
	return out
}

// imageRank orders the images beside a book, best cover candidate first.
//
// The ranking exists because directories routinely hold several images and
// picking the wrong one unattended is worse than picking none: Audiobookshelf
// and other audiobook managers write `cover.jpg`, and some directories also carry a
// `folder.jpg` left by a media player and an `author.jpg` that is a photograph
// of a person rather than a book.
//
// Only exact stems match, which is what keeps rank 3 from being reached by
// accident. A prefix match would take `cover-back.jpg` — the back of the
// jacket — as if it were the front.
//
// unattendedCover is the cut: at or below it the walk is willing to name the
// file as CoverPath and let ingest use it with nobody watching. Above it the
// image is still OFFERED — it becomes a candidate the operator can choose —
// but is never chosen for them, because the back of a book is a worse cover
// than no cover at all: no cover falls through to the embedded art, which is
// usually right.
const unattendedCover = 2

func imageRank(path string) int {
	switch strings.ToLower(strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))) {
	case "cover":
		return 1
	case "folder":
		return 2
	default:
		return 3
	}
}

// sortImages puts a directory's images in candidate order and names the winner.
//
// Rank first, then filename, so the order is stable across scans — the strip
// of choices on the book page must not reshuffle itself because the filesystem
// handed the walk its entries in a different order today.
func sortImages(ds *DirectoryScan) {
	sort.SliceStable(ds.Images, func(i, j int) bool {
		ri, rj := imageRank(ds.Images[i]), imageRank(ds.Images[j])
		if ri != rj {
			return ri < rj
		}
		return ds.Images[i] < ds.Images[j]
	})
	if len(ds.Images) > 0 && imageRank(ds.Images[0]) <= unattendedCover {
		ds.CoverPath = ds.Images[0]
	}
}
