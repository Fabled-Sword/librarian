// Package grouping decides which files constitute one book, and whether a book
// is one the catalogue already holds.
//
// Two stages, because real libraries divide that way:
//
//	Stage A — Assembly.       Which files are one book. Nearly every directory
//	                          resolves on two signals.
//	Stage B — Reconciliation. Is this a book we already have, and in WHAT
//	                          RELATION. All of the difficulty lives here: one
//	                          shared ASIN can reach across several directories.
//
// Everything here is pure functions over plain structs. No database types, no
// dependencies outside the standard library — a scoring function nobody can
// audit is a scoring function nobody should trust, and a test that needs
// Postgres to check a weight is a test that will stop being run.
package grouping

import (
	"fmt"
	"math"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// File is one media file as the scanner found it.
//
// Zero values mean "not known", not "zero": a scan that has not probed audio
// yet leaves DurationSeconds and the profile fields empty, and the signals that
// read them go SILENT rather than dissenting. That distinction is the whole
// reason an untagged directory reaches review for the
// honest reason (no evidence) instead of a wrong one (disagreement).
type File struct {
	ID          string
	Path        string
	SizeBytes   int64
	ModTime     time.Time
	ContentHash string

	// StreamHash is the audio payload with tags excluded — the
	// audio_stream_sha256 fingerprint kind. Empty until computed.
	StreamHash string

	DurationSeconds float64
	// Bonus is a file from a Supplement or Bonus folder beside the book.
	// It is filed with the book under RoleBonus and is evidence of
	// nothing: no signal reads it, and it is not the book's runtime.
	Bonus bool
	// Hollow is a file of zeros, a download that was never fetched:
	// unplayable whatever its header claims.
	Hollow     bool
	Codec      string
	SampleRate int
	Channels   int

	Tags Tags
}

// Tags is the subset of embedded metadata the grouping signals read. Anything
// else belongs to the metadata subsystem, not to this one.
type Tags struct {
	Album       string
	AlbumArtist string
	Title       string
	Track       string // "7" or "7/38"
	Disc        string
}

// Candidate is a set of files proposed as one book, before scoring.
type Candidate struct {
	// Dir is where the files were found. A hint with a modest weight and never
	// a veto — path layout must not leak back into identity.
	Dir   string
	Files []File

	// StatedRuntimeSeconds is what a provider or sidecar CLAIMS the book runs
	// to. Zero when unknown.
	//
	// Claimed, not true. Two sidecars can disagree by a third about a
	// recording whose audio is identical bar a 128-byte trailer, so this
	// corroborates an assembly and is never allowed to decide identity.
	StatedRuntimeSeconds float64
}

// Verdict is one signal's opinion.
type Verdict int

const (
	// Silent means the signal had no data. It leaves the denominator alone, so
	// a missing tag costs nothing — only a DISAGREEING tag does.
	Silent Verdict = iota
	Agree
	Dissent
)

func (v Verdict) String() string {
	switch v {
	case Agree:
		return "agree"
	case Dissent:
		return "dissent"
	default:
		return "silent"
	}
}

// SignalResult is one signal's contribution, with the raw fact behind it.
//
// Observation is not decoration. The review queue renders these, and an
// person asked to confirm a verdict with no evidence is being asked to
// rubber-stamp a guess.
type SignalResult struct {
	Name        string
	Weight      float64
	Verdict     Verdict
	Observation string
	// Veto says this signal does not vote — it decides. A vetoing signal has
	// observed something that is not evidence to be weighed against other
	// evidence but a FACT that settles the question, and averaging it with six
	// agreeable inferences can only bury it.
	//
	// Complete says THE FILES THEMSELVES prove the set is whole, so a signal
	// that merely compares against stated metadata has nothing left to add.
	//
	// Two signals set it. release_naming, when every file names one release —
	// several books carry several titles, and a stray file carries its own.
	// track_completeness, when every file is numbered into one contiguous
	// duplicate-free run — several books give a duplicate track 1, half a book
	// gives a gap. Either is a fact about the directory rather than an
	// inference from a tag.
	Complete bool

	// NOTHING SETS THIS TODAY, deliberately. An inference such as "several
	// books in one folder", read from a number that cannot be verified, would
	// produce review rows nobody can argue with. The bar for a veto is a fact,
	// such as a record naming exactly these files.
	Veto bool
}

// Signal weights. Ordering and magnitudes come from an audit of a real
// library, not from intuition.
//
// They sum to 1.15, which is worth knowing before changing one: with every
// other signal agreeing, a runtime dissent scores 0.90/1.15 = 0.783, just under
// the 0.80 confirm threshold. So a runtime dissent forces a review on its own,
// and that is load-bearing rather than incidental — it is the whole mechanism
// now that the signal no longer vetoes. Re-weighting anything here, or lowering
// ConfirmThreshold, silently turns "several books in one folder" into something
// the engine confirms without asking. Check this arithmetic when you touch a
// weight.
const (
	// The strongest structural evidence short of an acquisition record: in
	// practice every multi-file audio directory reduces to ONE release name. Some audiobook managers write every
	// file of a release as "{pos} - {Series} - {Author} - {Title} ({year}) ({n}).ext",
	// so the names are a record of what was imported rather than a tag anyone
	// edited. Weighted above the album tag because an album tag is metadata
	// and a filename is a filing decision.
	WeightNaming    = 0.30
	WeightAlbum     = 0.30 // consistent in nearly every directory
	WeightProfile   = 0.25 // codec/sample rate/channels — never size, see below
	WeightRuntime   = 0.25 // a stated runtime exists for most books
	WeightTrack     = 0.20 // a track tag is present in most directories
	WeightMtime     = 0.05 // weak; a tiebreak
	WeightDirectory = 0.10 // a hint, never a veto
	// What an ebook set's files state inside them. As heavy as the
	// names, because it is the same question asked of the book instead of the
	// file: `A Dog of Flanders.epub` beside `South Sea Tales.mobi` is two books
	// by either reading.
	WeightEmbeddedTitle = 0.30
)

// Thresholds. Tunable in the admin UI; these are the
// defaults the audit supports.
const (
	// ConfirmThreshold is the score at or above which an assembly is written
	// without asking.
	ConfirmThreshold = 0.80

	// EvidenceFloor is the minimum total applicable weight for a MULTI-FILE
	// score to mean anything. Below it the confidence is capped at
	// CappedConfidence.
	//
	// Without this an untagged, unprobed directory of 39 files scores 1.0 on
	// "they are in one folder and share an mtime" — confidence assembled out of
	// nothing. The floor turns that into an honest review.
	//
	// It does not apply to a single file, which has no togetherness to doubt.
	EvidenceFloor = 0.50

	// CappedConfidence is what a below-floor assembly is worth: enough to say
	// "probably", not enough to act on.
	CappedConfidence = 0.60

	// RuntimeTolerance is how far the summed durations may sit from the stated
	// runtime and still agree.
	RuntimeTolerance = 0.05

	// RuntimeMultipleFactor is the ratio of summed to stated runtime at which
	// the candidate stops being one book that mis-measured and starts being
	// either several books in one directory or a partial chapter list. Above it
	// the runtime signal dissents in stronger words — it does not veto, because
	// it cannot tell those two apart.
	//
	// 1.8 rather than 2.0 so that two books plus a mis-stated runtime still
	// trips it, and high enough that no single-book overrun reaches it: the
	// worst honest single-book disagreement seen in practice is well under half.
	RuntimeMultipleFactor = 1.8

	// MtimeWindow is how far apart file timestamps may sit and still look like
	// one acquisition.
	MtimeWindow = 24 * time.Hour
)

// Disposition is what to do with a scored assembly.
type Disposition string

const (
	DispositionConfirm Disposition = "confirm"
	DispositionReview  Disposition = "review"
)

// Assembly is the Stage A result.
type Assembly struct {
	Confidence  float64
	Disposition Disposition
	Signals     []SignalResult
	// EvidenceWeight is the total weight of signals that had data. Reported
	// because "0.60, and here is why it could not be higher" is a different
	// message from "0.60, the signals disagreed".
	EvidenceWeight float64
	FloorApplied   bool
	// Unplayable are this directory's files that hold no readable audio. They
	// are excluded from every signal and filed under RoleUnplayable, and ingest
	// reports them once — so a broken file is a sentence a person reads
	// rather than a question about whether the book is one book.
	Unplayable []File
	// NothingPlays is every file of a directory none of whose files holds
	// readable audio. Not ejected — there would be nothing left to score —
	// and not filed as unplayable, but ingest says so.
	NothingPlays []File
	// VetoedBy names the signal that settled this on its own, empty when the
	// weighted sum decided. Recorded rather than inferred from a zero
	// confidence, which a total absence of evidence also produces.
	VetoedBy string
	// Ordered is the candidate's files in playback order.
	Ordered []File
	// Roles is the grouping member role for each entry of Ordered, parallel to
	// it — or NIL, which means "they are all content".
	//
	// Nil is the safe zero value on purpose. Only a set of format siblings gets
	// roles assigned, so every other assembly, and every Assembly built by hand
	// in a test, reads every file as content. An index into
	// Ordered would have had the opposite property: zero is a valid index, so a
	// struct nobody filled in would claim its first file was the read copy.
	Roles []string
}

// Assemble scores a candidate and decides whether it can be written without a
// human.
//
// Bonus files are set aside first and come back after the book's own files,
// under RoleBonus: filed with the book, evidence of nothing.
func Assemble(c Candidate) Assembly {
	var bonus []File
	book := c.Files[:0:0]
	for _, f := range c.Files {
		if f.Bonus {
			bonus = append(bonus, f)
			continue
		}
		book = append(book, f)
	}
	if len(bonus) == 0 || len(book) == 0 {
		return assemble(c)
	}
	c.Files = book
	a := assemble(c)
	SortFilesNaturally(bonus)
	roles := a.Roles
	if roles == nil {
		roles = make([]string, len(a.Ordered))
		for i := range roles {
			roles[i] = RoleContent
		}
	}
	for range bonus {
		roles = append(roles, RoleBonus)
	}
	a.Ordered = append(a.Ordered, bonus...)
	a.Roles = roles
	return a
}

// Played is the files a listener hears as the book: bonus files left out.
func Played(files []File) []File {
	out := make([]File, 0, len(files))
	for _, f := range files {
		if !f.Bonus {
			out = append(out, f)
		}
	}
	return out
}

func assemble(c Candidate) Assembly {
	ordered := make([]File, len(c.Files))
	copy(ordered, c.Files)
	SortFilesNaturally(ordered)

	a := Assembly{Ordered: ordered}

	// Computed first so the runtime check can see it, appended in the original
	// order so the review queue renders the same table it always has.
	// Both computed first so the runtime check can see them; appended in
	// reading order so the review queue's table stays stable.
	// Files holding no audio at all are not evidence about the book, and
	// counted they would be the loudest voices in the room: two unprobeable
	// strays in one folder — a fragment of another edition and a small stub —
	// bring a second album, a second technical profile, a duplicate track
	// number and a wide mtime spread. Four dissents from one disk defect would
	// score the whole book low.
	//
	// Ejected from the SIGNALS, never from the book: they stay in Ordered, so
	// they keep a member row and stay visible on the book's page, and they take
	// RoleUnplayable so nothing counts them as content.
	//
	// Only while something playable remains. A directory whose every file is
	// unreadable is a real question — there is no book there to confirm — and
	// scoring it over an empty set would confirm nothing at all.
	//
	// Said all the same: a folder whose only file is a download never
	// fetched, one m4b of zeros, is still catalogued as a book, and its page
	// has to say it does not play.
	scored := ordered
	switch playable, broken := splitPlayable(ordered); {
	case len(broken) > 0 && len(playable) > 0:
		scored, a.Unplayable = playable, broken
	case len(broken) > 0:
		a.NothingPlays = broken
	}

	author := FiledAuthor(c.Dir)
	naming, oneBook := readNames(scored, author, c.Dir)
	track := trackSignal(scored)

	// Only for a set of ebooks: an audio file's title tag names a chapter,
	// and comparing chapters would call every audiobook several books.
	ebooks := allEbooks(scored)
	var embedded SignalResult
	if ebooks {
		embedded = embeddedTitleSignal(scored, author)
	}
	// WHAT THE BOOKS SAY OF THEMSELVES ANSWERS WHAT THEIR NAMES SAY.
	// The two signals ask one question (see WeightEmbeddedTitle), the first
	// of the file name and the second of the book. When every file states a
	// title and they all agree, the files are one book whatever they are
	// called. For example: "Tales of Soldiers" beside "Tales of Soldiers and Civilians", and
	// "Voyages Extraordinaires #1-4" in Michael Strogoff's folder, the same bytes
	// as Michael Strogoff's own PDF. Every file stated the folder's book, and
	// each went to a person at 0.60.
	//
	// EVERY file must state one. A file that says nothing of itself has only
	// its name to speak for it, and that name may be the second book. The
	// reverse is untouched: names that agree over titles that differ are
	// still a question (The Alice beside the Ultimate omnibus).
	insideOneBook := ebooks && embedded.Verdict == Agree && everyFileStatesATitle(scored, author)
	if insideOneBook {
		standDown(&naming, "every file states one book inside it")
	}

	// One book in several containers, which changes what two of the decisions
	// below are allowed to conclude. Computed once, and both the mtime signal
	// and the floor need the same answer.
	siblings := formatSiblings(scored, oneBook || insideOneBook)
	runtime := runtimeSignal(c, scored, naming.Complete, track.Complete)
	mtime := mtimeSignal(scored, siblings)

	// A fact that settles togetherness answers the WEAK signals too.
	//
	// release_naming.Complete already stands the runtime check down — "not
	// needed: every file names the same release" — and the same fact answers
	// the tag-quality pair: if every file names one release, a duplicate track
	// tag and a wide mtime spread are not evidence that several books share the
	// folder. They are evidence that the tags are untidy and that the files
	// were downloaded over time, neither of which is a question for a person.
	//
	// For example, 32 files with one release name, one album and one codec
	// can be held just under the threshold by a duplicate track number and a
	// months-long mtime span. Both objections are about the tags rather than
	// the book.
	//
	// SILENT rather than agreeing: silence leaves the weight out of the
	// denominator (see Verdict), so an answered objection stops counting
	// instead of becoming invented evidence.
	//
	// Album and technical-profile dissents are deliberately NOT stood down: a
	// second album or a second codec inside one named release is how a stray
	// file from another edition announces itself, and that stays a question.
	if naming.Complete {
		standDown(&track, "every file names the same release")
		standDown(&mtime, "every file names the same release")
	}

	a.Signals = append(a.Signals,
		naming,
		albumSignal(scored),
		profileSignal(scored),
		runtime,
		track,
		mtime,
		directorySignal(c),
	)
	if ebooks {
		a.Signals = append(a.Signals, embedded)
	}

	var applicable, agreed float64
	for _, s := range a.Signals {
		if s.Verdict == Silent {
			continue
		}
		applicable += s.Weight
		if s.Verdict == Agree {
			agreed += s.Weight
		}
	}
	a.EvidenceWeight = applicable

	// A veto is checked AFTER the sum, not instead of it: the person opening
	// this in the review queue needs to see what every other signal said, and
	// returning early would leave EvidenceWeight unset and the queue showing a
	// verdict with no working.
	//
	// Confidence goes to zero rather than keeping the weighted score, and that
	// is the honest number: with 416 files summing to six times the stated
	// runtime, "album, codec and track numbers are all consistent" does not
	// mean the files belong together — it means several books were ripped by
	// the same publisher into one folder, which is exactly what it would look
	// like.
	for _, sig := range a.Signals {
		if sig.Veto {
			a.VetoedBy = sig.Name
			a.Confidence = 0
			a.Disposition = DispositionReview
			return a
		}
	}

	switch {
	case applicable == 0:
		a.Confidence = 0
	default:
		a.Confidence = agreed / applicable
	}
	// The floor applies to MULTI-FILE candidates only.
	//
	// Stage A answers one question: do these files belong together? With a
	// single file the answer is trivially yes — there is nothing for evidence
	// to be about, and no amount of missing tags can make one file into the
	// wrong set of files. Applying the floor there sent every single-file
	// book to review, often close to half a library queued for a question that cannot be asked about them.
	//
	// A single file is still scored on the signals that CAN dissent — chiefly
	// the runtime cross-check, where one file running a tenth of the stated
	// length means the rest of the book is missing.
	//
	// A set of FORMAT SIBLINGS is exempt for the same reason, one step further
	// out: with one book in several containers there is no togetherness to
	// doubt either, because there is no order to get wrong and no second book
	// to merge it with. See formatSiblings for the argument and for the
	// arithmetic that made every ebook in the library permanently
	// unconfirmable without this.
	//
	// The exemption removes the FLOOR, not the signals. Anything that actually
	// dissents still drags the confidence below ConfirmThreshold and the book
	// still goes to a person — which is what keeps this from being a blanket
	// pass on the format.
	if len(scored) > 1 && !siblings && applicable < EvidenceFloor && a.Confidence > CappedConfidence {
		a.Confidence = CappedConfidence
		a.FloorApplied = true
	}

	a.Disposition = DispositionReview
	if a.Confidence >= ConfirmThreshold {
		a.Disposition = DispositionConfirm
	}
	// Which copy a reader opens, and which are downloads. Only for siblings:
	// anywhere else "several files" means parts of one book, and demoting a
	// part would hide half a book behind a download link.
	switch {
	case len(a.Unplayable) > 0:
		// Ahead of the sibling case rather than beside it. An unplayable file
		// is audio and a sibling set is ebooks, so the two cannot both apply —
		// and if that ever stops being true, saying "this file holds no audio"
		// outranks saying "this is the copy you download".
		a.Roles = unplayableRoles(a.Ordered, a.Unplayable)
	case siblings:
		a.Roles = containerRoles(a.Ordered)
	}
	return a
}

// unplayable says this file claims to be audio and holds none.
//
// A FACT rather than an inference, which is what makes it safe to act on
// without asking anybody. probeFile derives the codec from the EXTENSION —
// probeMP3 opens with `Probe{Codec: "mp3"}` and returns that same zero-valued
// probe from every error path, and ReadFile keeps a probe only when it
// succeeded. So a file whose audio could not be read arrives carrying a codec
// and nothing else: no duration, no sample rate, no channels. No playable
// audiobook file looks like that.
//
// In practice only a handful of files in a library match, and they are the
// shape this exists for.
//
// Scoped to audio by requiring a codec. An EPUB has no duration either, and
// calling one unplayable would eject every ebook in the library.
func unplayable(f File) bool {
	return f.Hollow || (f.Codec != "" && f.DurationSeconds <= 0 && f.SampleRate == 0)
}

func splitPlayable(files []File) (playable, broken []File) {
	for _, f := range files {
		if unplayable(f) {
			broken = append(broken, f)
			continue
		}
		playable = append(playable, f)
	}
	return playable, broken
}

// unplayableRoles marks the ejected files and leaves everything else content.
func unplayableRoles(ordered, broken []File) []string {
	out := make(map[string]bool, len(broken))
	for _, f := range broken {
		out[roleKey(f)] = true
	}
	roles := make([]string, len(ordered))
	for i, f := range ordered {
		roles[i] = RoleContent
		if out[roleKey(f)] {
			roles[i] = RoleUnplayable
		}
	}
	return roles
}

// roleKey identifies a file the way the STORE does: by its payload where it has
// one, by its path otherwise.
//
// Keyed on the bytes because two names for one payload are one media_files row,
// and roles assigned by position once told the store two different things about
// a single row — content, then alternate_format, and the second write won. See
// containerRoles, which shares this key for the same reason.
func roleKey(f File) string {
	if f.ContentHash != "" {
		return f.ContentHash
	}
	return f.Path
}

// readableContainers is what the app can actually RENDER, in the order a reader
// should be given them.
//
// EPUB and PDF render; MOBI/AZW3 are for converting and are NEVER rendered.
// So this is not a quality ranking that happens to put mobi last — mobi and
// azw3 are absent because no amount of preference makes them openable. A book
// holding only those has no read copy at all, and saying so is the honest
// answer.
var readableContainers = []string{".epub", ".pdf"}

// Renderable says whether the app can open this file for reading.
//
// Exported because the API has to answer the same question for the book page —
// which copy gets a "Read" affordance and which only get a download — and the
// answer must come from the server. A client with its own list of readable
// extensions would eventually offer to read a MOBI, and the two lists would
// drift apart exactly the way scanner's ebook extensions were drifting from
// this package's before they became one list.
func Renderable(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	for _, want := range readableContainers {
		if ext == want {
			return true
		}
	}
	return false
}

// containerRoles decides which of a set of format siblings is the read copy.
//
// The winner is 'content'; every other container is 'alternate_format' — the
// same book in a wrapper a reader keeps and downloads rather than reads.
// When nothing here is renderable, everything stays content: a lone MOBI is
// not an "alternate" to anything, and filing it as one would say a book has a
// spare copy of something it does not have at all.
//
// DETERMINISTIC, which matters more than it looks. The read copy is what a
// reading position is anchored to, so a choice that varied between scans would
// move the reader's place in the book. Preference first, then the order the
// assembly already put them in — never map iteration or filesystem order.
//
// KEYED ON THE BYTES, not on the position. Two names for one payload is a
// real shape: `Journey to the Center of the Earth.epub` and `Jules Verne -
// Journey to the Center of the Earth.epub` can be the same file written twice,
// common in a library filled from several sources, and they arrive as two
// Files sharing one ContentHash. Roles assigned by position would tell the
// store two different things about ONE row: content, then
// alternate_format, and the second write won. The book's only file became an
// alternate format of nothing and the book reported nothing to read.
func containerRoles(files []File) []string {
	// The winning HASH, so every name for the same payload agrees about what it
	// is. A file with no hash yet stands alone under its own path. Shared with
	// unplayableRoles, which needs the same identity for the same reason.
	key := roleKey
	winner := ""
	best := len(readableContainers) // lower is better; this is "none"
	for _, f := range files {
		ext := strings.ToLower(filepath.Ext(f.Path))
		for rank, want := range readableContainers {
			if ext == want && rank < best {
				winner, best = key(f), rank
			}
			// No break on a match: the loop is two entries long and the rank
			// comparison is what decides, so stopping early buys nothing and
			// would only invite a subtle ordering bug later.
		}
	}
	if winner == "" {
		return nil
	}
	roles := make([]string, len(files))
	for i, f := range files {
		if key(f) == winner {
			roles[i] = RoleContent
		} else {
			roles[i] = RoleAlternateFormat
		}
	}
	return roles
}

// DemoteMisfiled takes the read copy away from a file that names another book.
//
// THE CASE. A `E. Nesbit/Five Children and It` folder holds an
// EPUB whose own OPF title is "The Phoenix and the Carpet: A Psammead Story
// (Five Children and It) Hardcover" — a complete copy of the NEXT book in
// the series, prose-verified rather than inferred, and byte-identical to the
// file in the Phoenix and the Carpet folder. Both files are .epub and reduce to one release
// stem, so containerRoles ranked them equal and fell through to POSITION: the
// right book won only because "Five Children and It.epub" sorts ahead
// of "E. Nesbit - Five Children and It.epub". An accident of the
// alphabet was deciding which book a reader opens.
//
// IT ALWAYS SAYS; IT ONLY SOMETIMES ACTS. The asymmetry is the design:
//
//   - The RETURNED files are every ebook here whose own title names another
//     book. That list is what gets reported, and it is returned even for a
//     folder whose only file disagrees — the commonest real shape, and one no
//     role can fix.
//   - ROLES are rewritten only when a readable copy would SURVIVE. Demoting the
//     single file a book has would leave a book reporting nothing to read,
//     which is a worse answer than an honest warning about the file it has.
//
// EBOOK CONTAINERS ONLY, and that gate is load-bearing rather than tidy. a.Roles
// is ALSO non-nil for an audiobook carrying unplayable files, and an audiobook's
// per-track title is "Chapter 1" — which shares no word with the book's title
// and would mark every real track as another book. Gating on the extension
// makes that unreachable.
func DemoteMisfiled(a *Assembly, wrong map[string]bool) []File {
	if len(wrong) == 0 {
		return nil
	}
	// Keyed on the BYTES, for the same reason containerRoles is: two names for
	// one payload are one media_files row, and reporting or filing it twice
	// tells that row two different things about itself.
	var out []File
	seen := map[string]bool{}
	for _, f := range a.Ordered {
		k := roleKey(f)
		if !wrong[k] || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, f)
	}
	if len(out) == 0 {
		return nil
	}

	// Would anything readable be left? containerRoles answers nil when no
	// survivor is renderable, which is exactly the case where demoting leaves a
	// book with nothing to open.
	keep := make([]File, 0, len(a.Ordered))
	for _, f := range a.Ordered {
		if !wrong[roleKey(f)] {
			keep = append(keep, f)
		}
	}
	roles := containerRoles(keep)
	if roles == nil {
		return out
	}

	rewritten := make([]string, len(a.Ordered))
	survivor := 0
	for i, f := range a.Ordered {
		if wrong[roleKey(f)] {
			rewritten[i] = RoleMisfiled
			continue
		}
		rewritten[i] = roles[survivor]
		survivor++
	}
	a.Roles = rewritten
	return out
}

// standDown turns one signal's dissent into silence, because a FACT has
// answered the question that signal was inferring an answer to.
//
// The observation is KEPT and extended rather than replaced: the review queue
// renders these, and a reader looking at a confirmed book deserves to see that
// the track numbers really are duplicated and why nobody was asked about it.
//
// A no-op on anything but a dissent. Standing down an agreement would remove
// real evidence from the numerator and lower the very score it is meant to
// unblock.
func standDown(s *SignalResult, because string) {
	if s.Verdict != Dissent {
		return
	}
	s.Verdict = Silent
	s.Observation += " — not compared: " + because
}

// albumKey is an album tag as the book it names.
//
// One book's parts are tagged "Barsoom 02 - The Gods of Mars pt 1" …
// "pt 3", or "The Return of Tarzan (2 of 5)"; a ripper with no tag to give writes
// "Unknown Album (7/9/2013 5:21:15 PM)", a different one per file. Read raw,
// each is several albums and the book goes to a person. A part number and a placeholder say
// nothing about which book it is: the part's number is track_completeness's
// to read, and a placeholder is no album at all.
func albumKey(album string) string {
	if albumPlaceholder.MatchString(album) {
		return ""
	}
	return NormalizeTitle(albumPart.ReplaceAllString(album, " "))
}

var (
	albumPart        = regexp.MustCompile(`(?i)\(\s*\d+\s*of\s*\d+\s*\)|\b\d+\s*of\s*\d+\b|\b(?:pt|part|disc|disk|cd)\.?\s*\d+\b`)
	albumPlaceholder = regexp.MustCompile(`(?i)^\s*unknown\s+album\b`)
)

func albumSignal(files []File) SignalResult {
	r := SignalResult{Name: "album_consistency", Weight: WeightAlbum}
	seen := map[string]string{} // normalised -> first raw value
	for _, f := range files {
		if f.Tags.Album == "" {
			continue
		}
		k := albumKey(f.Tags.Album)
		if k == "" {
			continue
		}
		if _, ok := seen[k]; !ok {
			seen[k] = f.Tags.Album
		}
	}
	switch len(seen) {
	case 0:
		r.Observation = "no album tag on any file"
		return r
	case 1:
		for _, raw := range seen {
			r.Verdict = Agree
			r.Observation = fmt.Sprintf("one album across %d files: %q", len(files), raw)
		}
		return r
	default:
		r.Verdict = Dissent
		vals := make([]string, 0, len(seen))
		for _, raw := range seen {
			vals = append(vals, raw)
		}
		r.Observation = fmt.Sprintf("%d distinct albums after normalisation: %q", len(seen), vals)
		return r
	}
}

// profileSignal compares the technical PROFILE, never the magnitude.
//
// Size and duration uniformity look like the same idea and are not: about half
// of multi-file directories hold a file well outside the size distribution, and they are chapter-split rips whose chapters
// are honestly different lengths. An ejector built on size would discard real
// content in a large share of a library.
func profileSignal(files []File) SignalResult {
	r := SignalResult{Name: "technical_profile", Weight: WeightProfile}
	type profile struct {
		codec string
		rate  int
		chans int
	}
	seen := map[profile]int{}
	for _, f := range files {
		if f.Codec == "" && f.SampleRate == 0 && f.Channels == 0 {
			continue // unprobed
		}
		seen[profile{f.Codec, f.SampleRate, f.Channels}]++
	}
	switch len(seen) {
	case 0:
		r.Observation = "no probed codec/sample rate/channel data"
		return r
	case 1:
		for p, n := range seen {
			r.Verdict = Agree
			r.Observation = fmt.Sprintf("%d files share one profile: %s %dHz %dch", n, p.codec, p.rate, p.chans)
		}
		return r
	default:
		r.Verdict = Dissent
		r.Observation = fmt.Sprintf("%d distinct technical profiles across %d files", len(seen), len(files))
		return r
	}
}

// runtimeSignal cross-checks summed durations against the stated runtime.
//
// It also catches the failure mode that matters most for over-inclusive
// candidate generation: files summing to a MULTIPLE of the stated runtime mean
// several books are sitting in one directory.
func runtimeSignal(c Candidate, files []File, namedRelease, completeTracks bool) SignalResult {
	r := SignalResult{Name: "runtime_cross_check", Weight: WeightRuntime}
	if c.StatedRuntimeSeconds <= 0 {
		r.Observation = "no stated runtime to check against"
		return r
	}
	// STANDS DOWN when the track numbers already settle it: 39 files carrying
	// a contiguous 1..39, one album, one encoding, written within seconds of
	// each other, say "one chapter-split book" as plainly as anything can. A
	// runtime invented by a two-chapter sidecar stub is no reason to doubt
	// that.
	//
	// This check exists to catch several books in one folder, or half a book.
	// A complete contiguous run across EVERY file rules out both — several
	// books give a duplicate track 1 or a restarting run, half a book gives a
	// gap — so there is nothing left for a runtime to add. Saying so is more
	// honest than dissenting about a number that cannot outrank the files.
	// Named, so the reader knows WHICH fact stood it down. Saying "the track
	// numbers" for a directory whose track numbers are a mess — The Beasts of Tarzan has
	// 140 files and 139 tags — would be a check reporting something untrue
	// about itself.
	switch {
	case namedRelease:
		r.Observation = "not needed: every file names the same release"
		return r
	case completeTracks:
		r.Observation = "not needed: the track numbers already account for every file"
		return r
	}
	var sum float64
	probed := 0
	for _, f := range files {
		if f.DurationSeconds > 0 {
			sum += f.DurationSeconds
			probed++
		}
	}
	if probed == 0 {
		r.Observation = "no probed durations to sum"
		return r
	}
	if probed < len(files) {
		// A partial sum understates and would read as a false dissent.
		r.Observation = fmt.Sprintf("only %d of %d files probed; sum not comparable", probed, len(files))
		return r
	}
	ratio := sum / c.StatedRuntimeSeconds
	delta := math.Abs(ratio - 1)
	// Show the arithmetic, not a verdict: this is the line a person reads in
	// the review queue to decide whether to trust the rest.
	r.Observation = fmt.Sprintf("%d files summing to %.2fh against a stated %.2fh (%+.1f%%)",
		len(files), sum/3600, c.StatedRuntimeSeconds/3600, (ratio-1)*100)
	switch {
	case delta <= RuntimeTolerance:
		r.Verdict = Agree
	case ratio >= RuntimeMultipleFactor:
		// A DISSENT, not a veto. A multiple has two readings — several books in one folder, or
		// a chapter list that only covers part of one book — and this signal
		// cannot tell them apart. A veto would assert the first, making an
		// unappealable review row out of a guess. StatedRuntime refuses stub
		// chapter lists; what survives is real doubt,
		// worth a vote and worth reading, and it still forces a review by
		// arithmetic (see the weights below).
		r.Verdict = Dissent
		r.Observation += fmt.Sprintf(" — %.1fx the stated runtime: either several books share this folder, or the chapter list covers only part of one", ratio)
	default:
		r.Verdict = Dissent
	}
	return r
}

// A trailing "N of M": "01 of 44", "(2 of 5)".
var partOfIndex = regexp.MustCompile(`(?i)[\s_-]*[\(\[]?\d{1,4}\s*of\s*\d{1,4}[\)\]]?$`)

// A trailing part index: "(1)", "[12]", " 003".
var partIndex = regexp.MustCompile(`[\s_]*[\(\[]?\d{1,4}[\)\]]?$`)

// A filed year, which some files in a release carry and others do not.
var namedYear = regexp.MustCompile(`\s*\((?:1[89]|20)\d{2}\)\s*$`)

// SpareQualifiers are the words earlier versions of Librarian put in brackets
// after a file that is not the book's reading copy — "The Mad King (alternate
// format).epub", "The Monster Men (duplicate 2).epub". Libraries those
// versions filed still hold such names, so the grouping engine reads them
// back as the same release.
var SpareQualifiers = []string{
	"bonus", "sample", "companion", "duplicate", "alternate format",
	"unplayable", "another book", "spare",
}

var spareQualifier = regexp.MustCompile(`(?i)\s*\((?:` +
	strings.Join(SpareQualifiers, "|") + `)(?:\s+\d+)?\)$`)

// StripSpareQualifier takes a spare's bracketed role word off a file stem.
func StripSpareQualifier(stem string) string {
	return strings.TrimSpace(spareQualifier.ReplaceAllString(stem, ""))
}

// releaseStem reduces a filename to the name of the release it belongs to.
//
// "1 - Dark Tales - Bram Stoker - 1601 (2013) (17).mp3"
//
//	-> "Dark Tales - Bram Stoker - 1601"
//
// The year comes off as well as the index because a directory is sometimes
// named inconsistently within itself — the files of one audiobook carry the
// year on some files and not on others. That is one book named carelessly,
// not two books, and without this it would read as a false dissent.
func releaseStem(path, author string) string {
	base := filepath.Base(path)
	base = strings.TrimSuffix(base, filepath.Ext(base))
	// A SPARE'S ROLE WORD comes off first. "X (alternate format)" beside "X"
	// is the same release, and reading the bracket as a second one would drop
	// a confirmed book to needs_review.
	base = StripSpareQualifier(base)
	// "The Moon Pool - 01 of 44" whole: the trailing number alone came
	// off below and left "01 of" behind, a different name on every file.
	base = strings.TrimRight(partOfIndex.ReplaceAllString(base, ""), " -_")
	base = strings.TrimRight(partIndex.ReplaceAllString(base, ""), " -_")
	base = strings.TrimSpace(namedYear.ReplaceAllString(base, ""))
	// A LEADING track number too: `01 Frank Mildmay` … `04 Frank Mildmay`
	// is one release, and read without this it was four. Only when a name is
	// left after it.
	if rest := strings.TrimSpace(leadingIndex.ReplaceAllString(base, "")); rest != "" && rest != base {
		base = rest
	}
	// A LEADING PART CODE — initials and "N-M", part N of M: "BSW1-3 Edgar Rice
	// Burroughs - The Outlaw of Torn" … "BSW3-3 …". Only when N
	// is not past M and a name is left after it.
	if m := leadingPartCode.FindStringSubmatch(base); m != nil {
		n, _ := strconv.Atoi(m[1])
		of, _ := strconv.Atoi(m[2])
		if rest := strings.TrimSpace(base[len(m[0]):]); n >= 1 && n <= of && rest != "" {
			base = rest
		}
	}
	// A name that is only a numbering word — `Chapter 2.33`, `Track 07` — names
	// no release, however it is numbered.
	if numberedOnly.MatchString(base) {
		return ""
	}
	return stripAuthorAffix(strings.TrimRight(base, " -_"), author)
}

// A leading part code: initials, then part and parts — "BSW1-3 ".
var leadingPartCode = regexp.MustCompile(`^[A-Za-z]{2,6}(\d{1,3})-(\d{1,3})[\s._-]+`)

// A leading track number: "01 ", "01 - ", "003_".
var leadingIndex = regexp.MustCompile(`^[\(\[]?\d{1,4}[\)\]]?(?:[\s._-]+|$)`)

// A name that is a numbering word and numbers, and nothing else.
var numberedOnly = regexp.MustCompile(`(?i)^(?:chapter|chap|ch|track|part|pt|disc|disk|cd|file)?[\s\d._-]*$`)

// EbookContainers is every extension that holds a book to READ rather than
// listen to.
//
// The canonical copy lives HERE and not in scanner, for two reasons. scanner
// imports grouping and not the reverse, so this is the only direction the
// dependency can run. And both packages have to agree about it — the walk uses
// it to decide what counts as content, formatSiblings below uses it to decide
// whether a directory holds one book in several wrappers, and two lists that
// drifted apart would surface as a grouping bug rather than as a missing
// extension.
//
// Deliberately a SET and not an ordered preference. Which of these a reader
// opens is a different question with a different answer — MOBI and AZW3 are
// downloads rather than lower-ranked read copies — and
// encoding that ordering here would invite the walk to inherit it.
//
// AZW is the MOBI container under Amazon's older name: the same PalmDB
// record 0 and EXTH block the scanner already reads for MOBI and AZW3. Without it
// an AZW file in a library folder was never seen by the walk.
var EbookContainers = map[string]bool{
	".epub": true, ".pdf": true, ".azw3": true, ".azw": true, ".mobi": true,
}

// AudioContainers is every extension that holds a book to LISTEN to, kept
// here beside EbookContainers for the same reasons: the walk and the release
// matcher both ask it, and the matcher must refuse a download the walk would
// never shelve.
//
// NOT .mp4: an audiobook library's .mp4 is as likely a film as a book, and
// every audiobook release names its files .m4b or .m4a. Not AAC or WMA
// either: nothing here reads their tags or their length yet, so a book in
// one would sit on the shelf with no runtime and no author.
var AudioContainers = map[string]bool{
	".mp3": true, ".m4b": true, ".m4a": true, ".flac": true, ".ogg": true, ".opus": true,
}

// The two grouping_members roles this package hands out. Named here rather than
// spelled as literals at the call site because they are CHECK-gated in the
// schema, so a typo is a runtime constraint violation on a
// user's library rather than a compile error.
const (
	RoleContent = "content"
	// RoleBonus is a file from a Supplement or Bonus folder beside the book:
	// the author's notes, outtakes. Kept with the book and listed on
	// its page; never played as it (playback reads content only).
	RoleBonus           = "bonus"
	RoleAlternateFormat = "alternate_format"
	// RoleUnplayable is a file that claims to be audio and holds none. Not the
	// book, not a copy of it, and not a sample either — see unplayable.
	RoleUnplayable = "unplayable"
	// RoleMisfiled is a file whose OWN metadata names a different book than the
	// folder it sits in — a readable file, but of another book.
	//
	// Deliberately NOT RoleAlternateFormat, which asserts the same work in
	// another wrapper. That is the precise falsehood this value exists to stop
	// telling: a real `Five Children and It` folder holds a
	// complete copy of `The Phoenix and the Carpet`, and calling it an alternate
	// format of the first book says the second one is the first.
	RoleMisfiled = "misfiled"
)

// formatSiblings asks whether a candidate is one book in several wrappers.
//
// True when every file reduces to ONE release stem and every extension is an
// ebook container: `The Blue Castle.epub`, `The Blue Castle.mobi`, `The Blue Castle.pdf`. That is
// not evidence ABOUT one book — it is one book, written down three times.
//
// WHY THIS EARNS AN EXEMPTION FROM THE EVIDENCE FLOOR, where a directory of
// audio does not: there is nothing to get wrong. A multi-file audiobook has to
// be assembled in order, and merging two books into one is a mistake the
// reader sees and cannot undo. A set of format siblings has no order and no
// assembly, and the worst outcome of being wrong is a book carrying a file it
// did not need. The floor exists to stop confidence being manufactured where
// an error is expensive; this is the case where an error costs nothing.
//
// It is also the difference between 49 review cards and none. Four of the
// seven signals are structurally silent for an EPUB — no album tag, no codec,
// no track number, no stated runtime — so the most an ebook can ever score is
// 0.45 against a floor of 0.50, and every ebook was
// therefore unconfirmable no matter how completely it agreed with itself.
//
// ONE DIRECTORY, and that is not incidental. Two identically named EPUBs filed
// in separate folders are two copies somebody put in two places, and
// deciding they are one book is a real decision with a real answer — exactly
// the kind the floor is there to send to a person. The no-cost argument above
// only holds for files sitting side by side.
//
// Two files minimum. One file is already exempt on its own grounds and has no
// siblings to be consistent with.
//
// WHETHER THE NAMES SAY ONE BOOK is readNames' answer, not a second reading
// here: "Graustark - The Eternal Savage" beside "Graustark The Eternal Savage", or "The States General"
// beside "The States General A Romans Nationaux Novella" in a folder named for it, are one
// book in two wrappers, and two rules for what a file is called would disagree.
func formatSiblings(files []File, namesOneBook bool) bool {
	if len(files) < 2 || !namesOneBook {
		return false
	}
	dir := filepath.Dir(files[0].Path)
	for _, f := range files {
		if !EbookContainers[strings.ToLower(filepath.Ext(f.Path))] || filepath.Dir(f.Path) != dir {
			return false
		}
	}
	return true
}

// stripAuthorAffix removes a leading "<author> - " or trailing " - <author>".
//
// The ebook library uses two filename conventions in the SAME directory, which
// is a trap:
//
//	Edgar Rice Burroughs/The Mad King/The Mad King.epub
//	Edgar Rice Burroughs/The Mad King/The Mad King - Edgar Rice Burroughs.epub
//
// Those are one book named twice, and comparing stems for equality called them
// two releases — each one arriving in the review queue with
// a confident sentence that was not true.
//
// LEADING OR TRAILING ONLY. Some audiobook managers put the author in the
// MIDDLE of an audio file's name — "1 - Dark Tales - Bram Stoker - 1601" — and taking it out of there
// would rewrite every audio stem in the library to no purpose, since they
// already agree with each other.
//
// The author comes from the path rather than from a tag: it is the folder the
// book was filed under, which is the same fact for every file in the
// directory and cannot disagree with itself.
//
// THE SAME PERSON, NOT THE SAME SPELLING, and both ends. Calibre's
// export names and titles a book "Merritt, Abraham - The Metal Monster" and "Bradbury,
// Ray - Tales of Soldiers and Civilians - Bierce, Ambrose", and read as written each would raise
// a review card against "The Metal Monster" under `Abraham Merritt`.
func stripAuthorAffix(stem, author string) string {
	if author == "" {
		return stem
	}
	const sep = " - "
	if lead, rest, ok := strings.Cut(stem, sep); ok && strings.TrimSpace(rest) != "" &&
		SamePerson(strings.TrimSpace(lead), author) {
		stem = strings.TrimSpace(rest)
	}
	if i := strings.LastIndex(stem, sep); i > 0 && SamePerson(strings.TrimSpace(stem[i+len(sep):]), author) {
		stem = strings.TrimSpace(stem[:i])
	}
	return stem
}

// FileTitleReadings is every fair reading of the title a file's metadata
// states: as written, without a lead or tail naming one of its own creators
// (calibre's "Rohmer, Sax - Fu Manchu 01 - Sunrise"), and without a
// series lead. A check that raises a card only when EVERY reading disagrees
// can only grow quieter by these.
func FileTitleReadings(title string, creators []string) []string {
	out := []string{title}
	for _, c := range creators {
		if t := stripAuthorAffix(title, c); t != title {
			out = append(out, t)
		}
	}
	for _, t := range out {
		if led := SeriesLedTitle(t); led != t {
			out = append(out, led)
		}
	}
	return out
}

// BeginsTitle says a name is a title cut short: some packs cut their MOBIs'
// names at forty characters, "The Strange Case of Dr Jekyll and Mr Hyd".
// The cut must keep CutShortAt letters and digits, so "Dracula" never
// begins "Dracula's Guest", and the full title must go on past it.
func BeginsTitle(cut, full string) bool {
	k, f := NormalizeTitle(cut), NormalizeTitle(full)
	return len(k) >= CutShortAt && len(f) > len(k) && strings.HasPrefix(f, k)
}

// CutShortAt is how many letters and digits a cut name must keep. A name cut
// at forty characters folds to thirty or more.
const CutShortAt = 25

// FiledAuthor is the top folder of a directory's path.
//
// Both common layouts put the author first — Author/Title for ebooks,
// Author/Series/Book for audiobooks — so one rule reads both. An empty result
// is fine and means the affix strip does nothing.
//
// It is the library's OWN statement of authorship, which is why ingest leans
// on it when a sidecar names nobody: it is the same fact for every file in the
// directory and it cannot disagree with itself the way tags can.
//
// A ONE-SEGMENT path yields nothing. There is no such directory in the library
// today — all 88 are two or three deep — but a book sitting loose at the root
// would otherwise be credited to its own title, which is worse than leaving it
// authorless.
func FiledAuthor(dir string) string {
	top, rest, ok := strings.Cut(dir, "/")
	if !ok || strings.TrimSpace(rest) == "" {
		return ""
	}
	return strings.TrimSpace(top)
}

// namingSignal asks whether every file names the same release.
//
// A library filed by an audiobook manager is the common case, and such a
// manager renames every file of a release to one stem, so "do these files belong together" is
// answered by the names themselves. In practice every multi-file audio
// directory reduces to exactly one stem.
//
// It is a FILING FACT rather than an inference. Several books in one folder
// carry several titles and therefore several stems; a stray file from
// elsewhere carries its own. Nothing about a tag, a duration or a chapter list
// can override what was written on disk.
//
// A degenerate stem is not a pattern. Files named "01.mp3", "02.mp3" reduce to
// the empty string, which is shared by every such directory in the world and
// says nothing about whether they are one book.
func namingSignal(files []File, author, dir string) SignalResult {
	r, _ := readNames(files, author, dir)
	return r
}

// readNames is namingSignal, and whether the names say these files are ONE
// BOOK — which is more than agreeing: a folder of ebooks whose names all carry
// the folder's title, one with a subtitle, is one book by its names, and the
// signal abstains there rather than agreeing so that what the files state
// inside can still speak.
//
// "The files name different releases" is a choice the engine should make
// itself. Most such cards turn out to be one book whose names the stem reader
// could not see past — punctuation (`Graustark - The Eternal Savage` / `Graustark The Eternal Savage`), an
// article and a hyphen (`Maneaters` / `The Man-Eaters`), part
// numbering (`The Moon Pool - 01 of 44`, `Pellucidar … 1-5`) and chapter titles
// (`001 - Chapter 1 - The Castaway`). Each rule below is one of those shapes, and
// each keeps the cases that really are two books a dissent:
//
//   - FOLDED: equal after NormalizeTitle's folding. Two titles that differ in
//     a word still differ.
//   - CHAPTERS: every file numbered, no number twice, and the words after the
//     numbers are chapter words. `01 Frank Mildmay` / `02 Peter Simple` are
//     numbered too, and are not chapters.
//   - THE FOLDER'S TITLE in every name, with nothing after it but part
//     numbering. `Sherlock Holmes 01 - A Study in Scarlet` has a title after it.
//   - AN EBOOK FOLDER whose every name carries its title, some with more
//     words: abstain, and let the files' own metadata decide. For audio this
//     stays a dissent — two recordings of one book in one folder is a real
//     question (the two Man-Eaters recordings).
func readNames(files []File, author, dir string) (SignalResult, bool) {
	r := SignalResult{Name: "release_naming", Weight: WeightNaming}
	if len(files) < 2 {
		r.Observation = "single file: no naming pattern to compare"
		return r, false
	}
	stems := map[string]int{}
	for _, f := range files {
		st := releaseStem(f.Path, author)
		if st == "" {
			r.Observation = "files are numbered with no release name to compare"
			return r, false
		}
		stems[st]++
	}
	agree := func(format string, args ...any) (SignalResult, bool) {
		r.Verdict = Agree
		r.Complete = true
		r.Observation = fmt.Sprintf(format, args...)
		return r, true
	}
	if len(stems) == 1 {
		for st := range stems {
			return agree("%d files share one release name: %q", len(files), st)
		}
	}
	names := make([]string, 0, len(stems))
	for st := range stems {
		names = append(names, st)
	}
	sort.Strings(names)

	folded := map[string]bool{}
	for _, st := range names {
		folded[NormalizeTitle(st)] = true
	}
	if len(folded) == 1 && !folded[""] {
		return agree("%d files name one release, spelled %d ways: %q and %q",
			len(files), len(names), names[0], names[1])
	}
	if long, ok := cutFrom(names); ok {
		return agree("%d files name one release, some cut short: %q", len(files), long)
	}
	if numberedChapters(files) {
		return agree("%d files are the numbered chapters of one release", len(files))
	}
	if trackNumbered(names) {
		return agree("%d files are one release numbered inside its name: %q to %q",
			len(files), names[0], names[len(names)-1])
	}
	// LED BY ITS SERIES: "The Lost Continent. Tom 6. Atlantis"
	// beside "Atlantis" is one book, one name carrying its series and number
	// in front. Two different books of a series keep different tails.
	tails := map[string]bool{}
	for _, st := range names {
		tails[NormalizeTitle(SeriesLedTitle(st))] = true
	}
	if len(tails) == 1 && !tails[""] {
		return agree("%d files name one release, some led by its series: %q and %q",
			len(files), names[0], names[1])
	}
	if own := dirTitle(dir); len(own) >= 4 {
		carries, partsOnly := true, true
		for k := range folded {
			rest, ok := strings.CutPrefix(k, own)
			if !ok {
				if i := strings.Index(k, own); i >= 0 {
					rest, ok = k[:i]+k[i+len(own):], true
				}
			}
			if !ok {
				carries = false
				break
			}
			if !partMarks.MatchString(rest) {
				partsOnly = false
			}
		}
		if carries && partsOnly {
			return agree("%d files are parts of the folder's book, %q", len(files), filepath.Base(dir))
		}
		if carries && allEbooks(files) {
			r.Observation = fmt.Sprintf("every file names the folder's book %q, some with more words (%q and %q): what the files state inside decides",
				filepath.Base(dir), names[0], names[1])
			return r, true
		}
	}
	r.Verdict = Dissent
	r.Observation = fmt.Sprintf("%d files carry %d different release names, including %q and %q",
		len(files), len(stems), names[0], names[1])
	return r, false
}

// trackNumbered says whether names are one release numbered INSIDE the name,
// as LibriVox names its chapter files: `wizardofoz_00_baum_64kb` …
// `wizardofoz_24_baum_64kb`. A number at the front or the end is already gone
// from a stem; this is the one in the middle.
//
// Every name must read the same with its numbers set aside, one number must be
// the only thing that changes, and its values must run without a gap across
// three or more files. Two books of a series differ in more than a number, and
// a pair numbered 1 and 2 is too few to tell parts from volumes.
func trackNumbered(names []string) bool {
	if len(names) < 3 {
		return false
	}
	skeleton := ""
	varying := -1
	var firstNums []string
	for i, n := range names {
		nums := digitRun.FindAllString(n, -1)
		shape := digitRun.ReplaceAllString(n, "#")
		if i == 0 {
			if len(nums) == 0 || !strings.ContainsFunc(shape, unicode.IsLetter) {
				return false
			}
			skeleton, firstNums = shape, nums
			continue
		}
		if shape != skeleton || len(nums) != len(firstNums) {
			return false
		}
		for j := range nums {
			a, _ := strconv.Atoi(nums[j])
			b, _ := strconv.Atoi(firstNums[j])
			if a == b {
				continue
			}
			if varying >= 0 && varying != j {
				return false
			}
			varying = j
		}
	}
	if varying < 0 {
		return false
	}
	values := make([]int, 0, len(names))
	for _, n := range names {
		v, err := strconv.Atoi(digitRun.FindAllString(n, -1)[varying])
		if err != nil {
			return false
		}
		values = append(values, v)
	}
	sort.Ints(values)
	for i := 1; i < len(values); i++ {
		if values[i] != values[i-1]+1 {
			return false
		}
	}
	return true
}

// digitRun is one run of digits in a name.
var digitRun = regexp.MustCompile(`[0-9]+`)

// cutFrom is the one name every other name begins, when each other name is
// that name cut short (BeginsTitle) or the same name spelled another way.
func cutFrom(names []string) (string, bool) {
	long := ""
	for _, n := range names {
		if len(NormalizeTitle(n)) > len(NormalizeTitle(long)) {
			long = n
		}
	}
	for _, n := range names {
		if NormalizeTitle(n) != NormalizeTitle(long) && !BeginsTitle(n, long) {
			return "", false
		}
	}
	return long, long != ""
}

// embeddedTitleSignal asks whether an ebook set's files STATE one book.
//
// The names say what the files were called; this says what they say they are.
// `A Dog of Flanders.epub` and `South Sea Tales.mobi` are two books by their
// names and by their titles; `The States General.epub` and `The States General An Romans Nationaux
// Novella.pdf` differ by name and state one title. Only files that state a
// title have a voice, and two at least must, or it abstains.
//
// Every reading of a title is offered — its colon halves (StatedTitles), the
// title without a trailing bracket ("The Green Flag (Sherlock Holmes)"), without
// the folder's author ("Graustark The Eternal Savage - Edward Bellamy") and as a filed name
// ("3 - Title") — and two files agree when any readings meet. Each extra
// reading can only move a set towards agreeing, so the only dissent left is
// two titles no reading can bring together.
func embeddedTitleSignal(files []File, author string) SignalResult {
	r := SignalResult{Name: "embedded_title", Weight: WeightEmbeddedTitle}
	type stated struct {
		file, title string
		keys        map[string]bool
	}
	var said []stated
	for _, f := range files {
		title := strings.TrimSpace(f.Tags.Title)
		if keys := titleReadings(title, author); len(keys) > 0 {
			said = append(said, stated{filepath.Base(f.Path), title, keys})
		}
	}
	if len(said) < 2 {
		r.Observation = "fewer than two files state a title of their own"
		return r
	}
	for _, s := range said[1:] {
		meet := false
		for k := range s.keys {
			if said[0].keys[k] {
				meet = true
				break
			}
		}
		if !meet {
			r.Verdict = Dissent
			r.Observation = fmt.Sprintf("%q states it is %q, and %q states %q",
				said[0].file, said[0].title, s.file, s.title)
			return r
		}
	}
	r.Verdict = Agree
	r.Observation = fmt.Sprintf("%d files state one book: %q", len(said), said[0].title)
	return r
}

// everyFileStatesATitle says each file carries a title that can be read as one.
func everyFileStatesATitle(files []File, author string) bool {
	for _, f := range files {
		if len(titleReadings(strings.TrimSpace(f.Tags.Title), author)) == 0 {
			return false
		}
	}
	return len(files) > 0
}

// titleReadings is every comparison key a stated title fairly reads as.
func titleReadings(title, author string) map[string]bool {
	out := map[string]bool{}
	if title == "" {
		return out
	}
	for _, t := range []string{
		title,
		trailingBracket.ReplaceAllString(title, ""),
		stripAuthorAffix(title, author),
		ParseName(title).Title,
		SeriesLedTitle(title),
	} {
		for k := range StatedTitles(strings.TrimSpace(t)) {
			out[k] = true
		}
	}
	return out
}

var trailingBracket = regexp.MustCompile(`\s*[\(\[][^\)\]]*[\)\]]\s*$`)

// SeriesLedTitle is a name with its series and position taken off the front:
// "Romans Nationaux 05 - The Plebiscite", "Romans Nationaux 1.1 - The Bells"
// and "The Lost Continent. Tom 6. Atlantis" name the books
// after the separator. The name itself when it has no such lead, or when
// what follows is not a title — "Voyages Extraordinaires #1-4" leaves "4".
func SeriesLedTitle(name string) string {
	m := seriesLed.FindStringSubmatch(strings.TrimSpace(name))
	if m == nil || strings.IndexFunc(m[1], unicode.IsLetter) < 0 {
		return name
	}
	return strings.TrimSpace(m[1])
}

var seriesLed = regexp.MustCompile(`(?i)^.*?\pL.*?[\s.,]+(?:#|no\.?\s*|book\s+|bk\.?\s*|vol\.?\s*|volume\s+|tom\s+)?\d{1,3}(?:\.\d{1,2})?\s*\.?\s*[-–:.]\s+(.{3,})$`)

// SeriesPosition is the series of a title that is nothing but a series and a
// place in it: "Sherlock Holmes, Book 18", "Doctor Ox and Other Stories,
// Volume 2", "Beyond Thirty, Vol. 2". Such a title names a position, not a book —
// which book is 18th is the catalogue's to say. ok is false for any title
// that names a book of its own, "Tales of Soldiers and Civilians" included: a bare number is
// not a position without a word that says so.
func SeriesPosition(title string) (series string, ok bool) {
	m := placeInSeries.FindStringSubmatch(strings.TrimSpace(title))
	if m == nil || strings.IndexFunc(m[1], unicode.IsLetter) < 0 {
		return "", false
	}
	return strings.TrimSpace(m[1]), true
}

var placeInSeries = regexp.MustCompile(`(?i)^(.+?)[\s,:.\-–]+(?:#\s*|no\.\s*|book\s+|bk\.?\s*|vol\.?\s*|volume\s+|part\s+|tom\s+)(?:\d{1,3}(?:\.\d{1,2})?|one|two|three|four|five|six|seven|eight|nine|ten)$`)

// StatedTitles is every name a file's own metadata can fairly be said to give
// itself, as comparison keys.
//
// MEASURED, and the reason this is a set rather than one string. The first
// version compared the folder against the whole `dc:title` and so did nothing
// at all in practice: the case it was built for was untouched. The Nesbit file states:
//
//	The Phoenix and the Carpet: A Psammead Story (Five Children and It) Hardcover
//
// against a folder named `The Phoenix and the Carpet`. Equal they are not.
//
// THE COLON IS A CONVENTION, NOT A THRESHOLD, which is what makes it safe to
// use here. What precedes the first colon is the title and what
// follows it is a subtitle — so both halves of that reading are offered as
// candidates and each is still matched by EXACT equality. Nothing is scored,
// so there is no cutoff to tune and no way for a near-miss to creep in.
//
// AND THAT TITLE IS EXACTLY WHY OVERLAP WOULD HAVE BEEN WRONG: it contains the
// words "Five Children and It", the name of the OTHER folder — the one
// holding the spare copy. A token-overlap rule would have matched both folders
// and could have removed the wrong one. The subtitle names the series the book
// belongs to, which is a fact about the book and not about where it is filed.
func StatedTitles(raw string) map[string]bool {
	out := map[string]bool{}
	add := func(s string) {
		if k := NormalizeTitle(s); k != "" {
			out[k] = true
		}
	}
	add(raw)
	// A SERIES NUMBER IN FRONT OF THE TITLE. A copy of
	// The Hunting of the Snark calls itself "05 The Hunting of the Snark" in both its MOBI name
	// and its EXTH title, so it named neither of the two folders holding its
	// bytes and the spare one was never settled. A folder's leading position
	// comes off in ParseName; this is the same courtesy for a file's own
	// title, offered BESIDE the whole string rather than instead of it.
	//
	// One or two digits only, and only before a word: "1601" and "1001 Nights"
	// keep their numbers, because a number of three
	// or more digits is far likelier to be the title than a place in a series.
	if m := statedPosition.FindStringSubmatch(raw); m != nil {
		add(m[1])
	}
	if main, sub, found := strings.Cut(raw, ":"); found {
		// BOTH HALVES, and the second one is a safety measure rather than a
		// convenience. "Zenda: Rupert of Hentzau" would otherwise offer only `zenda`, so a
		// SERIES folder would count as naming the book while the folder
		// actually called `Rupert of Hentzau` would not — and the spare-copy rule would
		// then keep the series folder's copy and remove the correctly named
		// one. Offering `rupert of hentzau` as well makes that pair match twice, which
		// is ambiguous, which removes nothing. Every extra candidate can only
		// push a case towards refusal, never towards a delete.
		add(main)
		add(sub)
	}
	return out
}

// statedPosition is a one- or two-digit series position in front of a stated
// title — "05 The Hunting of the Snark", "05_White_Fang", "3. The Beasts of Tarzan" — and
// the title after it.
var statedPosition = regexp.MustCompile(`^\d{1,2}(?:[\s._]+|\s*-\s*)(\pL.*)$`)

// dirTitle is the book a candidate's folder is named for, as a comparison key.
func dirTitle(dir string) string {
	if dir == "" || dir == "." {
		return ""
	}
	return NormalizeTitle(ParseName(filepath.Base(dir)).Title)
}

// What may follow a folder's title in a part's name, once folded: numbers,
// and "of" between them — "01 of 44", "1-5", "3".
var partMarks = regexp.MustCompile(`^\d*(?:of\d*)?$`)

func allEbooks(files []File) bool {
	for _, f := range files {
		if !EbookContainers[strings.ToLower(filepath.Ext(f.Path))] {
			return false
		}
	}
	return true
}

// numberedChapters says the files are one release's chapters, numbered: after
// whatever prefix they all share, each name starts with a number no other file
// has, and what follows the numbers is chapter words — "Chapter 12", "Prologue",
// "Interlude 3", "End Credits". Three files at least, and three quarters of
// them must read as chapters, because a book's front and back matter
// ("Glossary") is not always named for its role.
//
// Two books numbered in one folder ("01 Frank Mildmay", "02 Peter Simple")
// carry titles after their numbers, not chapter words, and stay two.
func numberedChapters(files []File) bool {
	if len(files) < 3 {
		return false
	}
	bases := make([]string, len(files))
	for i, f := range files {
		b := filepath.Base(f.Path)
		bases[i] = StripSpareQualifier(strings.TrimSuffix(b, filepath.Ext(b)))
	}
	// The shared prefix, cut back to a separator so it never ends inside a
	// number: "London-Love_of_Life_0" becomes "London-Love_of_Life_".
	prefix := bases[0]
	for _, b := range bases[1:] {
		for !strings.HasPrefix(b, prefix) {
			prefix = prefix[:len(prefix)-1]
		}
	}
	if i := strings.LastIndexAny(prefix, " _-."); i >= 0 {
		prefix = prefix[:i+1]
	} else {
		prefix = ""
	}
	seen := map[int]bool{}
	chapters, numbered, loose := 0, 0, 0
	for i, b := range bases {
		m := chapterNumbered.FindStringSubmatch(strings.TrimPrefix(b, prefix))
		if m == nil {
			// A SHORT UNNUMBERED FILE at the front or back — the publisher's
			// credits or a preview of the next book — is not a second
			// release. The Four Just Men: `Z00123_PRE`, one
			// minute, beside `Z00123_001_IN` … `Z00123_031_C027`. Two at
			// most, and only when it is measurably short: a file whose length
			// is unknown is not assumed to be a preview.
			if loose++; loose > 2 || !shortFile(files[i]) {
				return false
			}
			continue
		}
		numbered++
		n, _ := strconv.Atoi(m[1])
		if seen[n] {
			return false
		}
		seen[n] = true
		if rest := strings.TrimSpace(m[2]); rest == "" || chapterWord.MatchString(rest) ||
			publisherMark.MatchString(rest) {
			chapters++
		}
	}
	return numbered >= 3 && chapters*4 >= numbered*3
}

// shortFile is a file measured to be a few minutes at most: by its probed
// length, or, unprobed, by its size.
func shortFile(f File) bool {
	if f.DurationSeconds > 0 {
		return f.DurationSeconds <= 15*60
	}
	return f.SizeBytes > 0 && f.SizeBytes <= 15<<20
}

var (
	// A publisher's chapter code after the track number: `C001`, `CH12`, and
	// the front and back matter abbreviated — IN(tro), PR(ologue), PRE(view),
	// EP(ilogue), CR(edits). The Four Just Men's `Z00123_004_C001`.
	publisherMark   = regexp.MustCompile(`(?i)^(?:c|ch|chp)\d{1,3}$|^(?:in|intro|pr|pre|pro|ep|epi|cr|end|oc|ec)$`)
	chapterNumbered = regexp.MustCompile(`^(\d{1,4})(?:[\s._-]+(.*))?$`)
	chapterWord     = regexp.MustCompile(`(?i)\b(?:chapter|ch|prologue|epilogue|interlude|intro|introduction|outro|credits|preface|foreword|afterword|acknowledg\w*|part|dedication|appendix|opening|closing)\b`)
)

func trackSignal(files []File) SignalResult {
	r := SignalResult{Name: "track_completeness", Weight: WeightTrack}
	if len(files) < 2 {
		// A book ripped as one file has no sequence to be complete about.
		// Dissenting here called `2 - The Rider (2015)` — a single m4a tagged
		// "track 2 of the series" — incomplete, which it is not.
		r.Observation = "single file: no track sequence to check"
		return r
	}
	// A BOOK ON SEVERAL DISCS numbers its tracks per disc: every disc starts
	// again at 1. So when the files span more than one disc, each
	// disc is its own run, and "complete" means every disc's run is.
	byDisc := map[int][]File{}
	for _, f := range files {
		d := discOf(f)
		byDisc[d] = append(byDisc[d], f)
	}
	if len(byDisc) > 1 {
		if _, unknown := byDisc[0]; !unknown {
			discs := make([]int, 0, len(byDisc))
			for d := range byDisc {
				discs = append(discs, d)
			}
			sort.Ints(discs)
			for _, d := range discs {
				if len(byDisc[d]) < 2 {
					continue // one file on a disc has no run to check
				}
				dr := trackSignal(byDisc[d])
				if dr.Verdict == Dissent {
					r.Verdict = Dissent
					r.Observation = fmt.Sprintf("disc %d: %s", d, dr.Observation)
					return r
				}
			}
			r.Verdict = Agree
			r.Complete = true
			r.Observation = fmt.Sprintf("%d discs, each in track order", len(discs))
			return r
		}
	}
	nums := make([]int, 0, len(files))
	total := 0
	for _, f := range files {
		n, t := parseTrack(f.Tags.Track)
		if n > 0 {
			nums = append(nums, n)
		}
		if t > total {
			total = t
		}
	}
	if len(nums) == 0 {
		r.Observation = "no track numbers"
		return r
	}
	if len(nums) < len(files) {
		r.Verdict = Dissent
		r.Observation = fmt.Sprintf("only %d of %d files carry a track number", len(nums), len(files))
		return r
	}
	seen := make(map[int]bool, len(nums))
	lo, hi := nums[0], nums[0]
	for _, n := range nums {
		if seen[n] {
			r.Verdict = Dissent
			r.Observation = fmt.Sprintf("duplicate track number %d", n)
			return r
		}
		seen[n] = true
		if n < lo {
			lo = n
		}
		if n > hi {
			hi = n
		}
	}
	// A CONTIGUOUS RUN is what completeness means — wherever it starts.
	// Requiring it to begin at 1 encodes an assumption real libraries
	// falsify: The Beasts of Tarzan's 140 files are tagged 02..141, contiguous and
	// complete, and demanding 1..140 called the whole book broken.
	if hi-lo+1 != len(nums) {
		r.Verdict = Dissent
		r.Observation = fmt.Sprintf("%d track numbers spanning %d..%d, so the run has gaps", len(nums), lo, hi)
		return r
	}
	if total > 0 && total != len(nums) && total != hi {
		r.Verdict = Dissent
		r.Observation = fmt.Sprintf("tags claim %d tracks, found %d numbered %d..%d", total, len(nums), lo, hi)
		return r
	}
	r.Verdict = Agree
	r.Complete = true
	r.Observation = fmt.Sprintf("tracks %d..%d contiguous across %d files", lo, hi, len(nums))
	return r
}

func parseTrack(s string) (num, total int) {
	if s == "" {
		return 0, 0
	}
	i := 0
	for i < len(s) && isDigit(s[i]) {
		num = num*10 + int(s[i]-'0')
		i++
		if num > 1<<20 {
			return 0, 0
		}
	}
	if i < len(s) && (s[i] == '/') {
		i++
		for i < len(s) && isDigit(s[i]) {
			total = total*10 + int(s[i]-'0')
			i++
			if total > 1<<20 {
				return num, 0
			}
		}
	}
	return num, total
}

// mtimeSignal asks whether the files look like one acquisition.
//
// The `siblings` argument is what stops it answering a question it cannot see.
func mtimeSignal(files []File, siblings bool) SignalResult {
	r := SignalResult{Name: "mtime_clustering", Weight: WeightMtime}
	var min, max time.Time
	n := 0
	for _, f := range files {
		if f.ModTime.IsZero() {
			continue
		}
		n++
		if min.IsZero() || f.ModTime.Before(min) {
			min = f.ModTime
		}
		if f.ModTime.After(max) {
			max = f.ModTime
		}
	}
	if n == 0 {
		r.Observation = "no mtimes"
		return r
	}
	span := max.Sub(min)
	r.Observation = fmt.Sprintf("%d files spanning %s", n, span.Round(time.Second))
	if span <= MtimeWindow {
		r.Verdict = Agree
		return r
	}
	// SILENT, not dissenting, across a set of format siblings.
	//
	// "One acquisition at one moment" is an AUDIO assumption: a rip arrives as
	// a unit, so files scattered across weeks really are suspicious. A format
	// sibling arrives whenever it was found — real cards read
	// `2 files spanning 5073h21m52s` because the EPUB and the MOBI of one book
	// were added years apart. The timestamps carry nothing about whether
	// this is one book, and dissenting on them argued against the right answer
	// on most of the ebook queue.
	if siblings {
		r.Observation += ": not compared, one book in several formats arrives piecemeal"
		return r
	}
	r.Verdict = Dissent
	return r
}

// directorySignal is the baseline. It agrees whenever a candidate came from one
// place, which is nearly always — hence the small weight. It exists so that a
// candidate with no other evidence still has a named, weighted reason rather
// than an unexplained score.
func directorySignal(c Candidate) SignalResult {
	r := SignalResult{Name: "directory", Weight: WeightDirectory}
	if c.Dir == "" {
		r.Observation = "no directory"
		return r
	}
	r.Verdict = Agree
	r.Observation = fmt.Sprintf("all files under %q", c.Dir)
	return r
}
