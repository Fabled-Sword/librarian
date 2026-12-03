package grouping

import (
	"fmt"
	"math"
	"strings"
)

// Relation is what two candidates are to each other. Four values, not two.
//
// A confident/not-confident model cannot express PartOf, and PartOf is the case
// where being wrong deletes half a book: `A Princess of Mars (2 of 3)` and
// `(3 of 3)` share ASIN B0FAKE0006.
type Relation string

const (
	RelationSame     Relation = "same"     // one recording, filed twice
	RelationVariant  Relation = "variant"  // different recordings of one work
	RelationPartOf   Relation = "part_of"  // halves of one release
	RelationDistinct Relation = "distinct" // unrelated
)

// PairTolerance is how close two stated runtimes must be to make a pair worth
// looking at.
//
// A pairing threshold, never a merge threshold. A couple of percent of
// unrelated directory pairs in a library fall inside it, so on its own it
// proposes far more than it should settle.
const PairTolerance = 0.02

// Identity is the metadata a candidate carries into Stage B. It PROPOSES pairs
// and populates evidence; it never decides.
type Identity struct {
	ASIN  string
	ISBN  string
	Title string // as the sidecar or provider gives it

	// Authors is who this candidate is filed under. A LIST, because the two
	// sides of a cross-format pair answer with different cardinality: a scanned
	// directory has exactly one filed author — the top folder of its path, see
	// FiledAuthor — while an already-ingested work carries every author
	// credited to it. Folding either into the other would mean picking a winner
	// before Reconcile has been asked, which is the decision it exists to make.
	//
	// The TREE rather than the sidecar on the scan side: a sidecar's author
	// field carries narrators, studios and filenames (an audiobook credited to
	// its narrator, say). A folder cannot disagree with itself the way tags
	// can.
	Authors []string
}

// Subject is one side of a reconciliation: an assembled candidate plus what is
// claimed about it.
type Subject struct {
	ID       string
	Dir      string
	Files    []File // playback order
	Identity Identity

	// Format is what these FILES are — 'audiobook' or 'ebook' — not what the
	// library holding them is for. The two differ for a misfiled directory,
	// and the files are the fact (see ingest.contentOf).
	//
	// Empty when the caller does not know, which leaves the format rule below
	// out of the decision entirely rather than guessing a difference.
	Format string
	// StatedRuntimeSeconds is the claim, not the truth. See Candidate.
	StatedRuntimeSeconds float64

	// FilesComplete says whether Files is the WHOLE book or only part of it.
	//
	// Identity cannot be proven from a subset. Six matching files out of 140 is
	// excellent evidence and no proof at all, and the difference decides
	// whether a merge happens on its own or goes to a human. A caller that does
	// not know leaves this false, and gets a proposal instead of an action —
	// the safe direction.
	FilesComplete bool
}

// Proposal is the Stage B result.
type Proposal struct {
	Relation Relation
	// Auto is true only when the relation was PROVEN rather than inferred, and
	// is the only thing that may be applied without a human.
	Auto       bool
	Confidence float64
	Reasons    []string
	// Paired records why these two were compared at all. Empty means they were
	// never candidates for each other.
	Paired []string
}

// Reconcile decides what two assembled candidates are to each other.
//
// The cost asymmetry is structural, not a tuned number: a wrong split shows two
// rows in a list, a wrong merge loses a book. So a MERGE is automatic on one
// condition only — a proven identical payload — and everything else is a
// proposal carrying its evidence to a human.
//
// One outcome is automatic without being a merge: two formats of one book, by
// one author, linked as variants. Nothing is absorbed and nothing is deleted,
// so it sits on the cheap side of that same asymmetry. The argument and the
// measurement behind it are at the format rule below.
func Reconcile(a, b Subject) Proposal {
	p := Proposal{Relation: RelationDistinct}

	// --- pairing -----------------------------------------------------------
	//
	// WHY a pair was compared decides what may be concluded from it, so each
	// reason is kept as a fact and not only as a sentence. A shared identifier,
	// an equal normalised title or a matching fingerprint is a claim about the
	// BOOKS. A close stated runtime is a claim about two numbers, and plenty
	// of unrelated pairs in a library satisfy it by coincidence.
	var byIdentifier, byTitle, byRuntime, byAudio bool
	if id := sharedIdentifier(a.Identity, b.Identity); id != "" {
		byIdentifier = true
		p.Paired = append(p.Paired, id)
	}
	if t := a.Identity.Title; t != "" && NormalizeTitle(t) == NormalizeTitle(b.Identity.Title) {
		byTitle = true
		p.Paired = append(p.Paired, fmt.Sprintf("same normalised title %q", t))
	}
	if r, ok := runtimesClose(a.StatedRuntimeSeconds, b.StatedRuntimeSeconds, PairTolerance); ok {
		byRuntime = true
		p.Paired = append(p.Paired, fmt.Sprintf("stated runtimes within %.1f%%", r*100))
	}
	if eq, n, audio := countStreamEqual(a.Files, b.Files); n > 0 && eq > 0 {
		byAudio = true
		p.Paired = append(p.Paired, fmt.Sprintf("%d of %d compared files match by %s", eq, n, comparedBy(n, audio)))
	}
	if len(p.Paired) == 0 {
		p.Reasons = append(p.Reasons, "no shared identifier, title, runtime or fingerprint")
		return p
	}

	// --- different formats are never the same edition ----------------------
	//
	// An EPUB and an audiobook of one book are two EDITIONS of one work, which
	// is what RelationVariant means. They are never `same` and never `part_of`,
	// and the difference is destructive rather than cosmetic: `Applier.Apply`
	// answers RelationSame by absorbing the loser's files as duplicate members
	// and then REMOVING its edition. A person confirming "same" on such a card
	// would delete their EPUB.
	//
	// Nothing below would reach that conclusion honestly, and that is the
	// point: an ebook carries no audio fingerprints, so countStreamEqual
	// compares nothing, `n` is 0, and the switch at the end falls to its
	// `default:` — RelationSame at 0.4, "paired on metadata only". That branch
	// assumes both sides are recordings. This one says they are not.
	//
	// REACHABLE TODAY, which is why it is a guard and not groundwork. A run is
	// scoped to one root folder, so the ordinary ebook/audiobook pair is never
	// proposed at all — but `contentOf` reports the format of the FILES
	// rather than of the library, so a misfiled EPUB sitting in the audiobook
	// root is ingested as an ebook inside an audiobook run, and pairs with the
	// audiobook of the same title.
	//
	// BOTH must be known. A caller that leaves Format empty gets the old
	// behaviour rather than a silent reclassification — absence is not evidence
	// of a difference.
	if a.Format != "" && b.Format != "" && a.Format != b.Format {
		// Two people's books first, as below for one format. Live:
		// C. J. Cutcliffe Hyne's The Purchase of the North Pole audiobook, whose tags name its
		// series "Ralph 124C 41+", asked as "another edition?" of H. Rider Haggard's
		// Ralph 124C 41+ ebook. A shared identifier across two authors still
		// asks — that is a real disagreement about one book.
		if why, ok := onlyANameShared(a, b, byIdentifier, byAudio); ok {
			p.Reasons = append(p.Reasons, why)
			return p
		}
		p.Relation = RelationVariant
		// From the pairing evidence, because that is all there is to go on: a
		// shared identifier across two formats is a real claim about the book,
		// while a shared title is the weakest thing that can pair anything.
		p.Confidence = 0.4
		if byIdentifier {
			p.Confidence = 0.8
		}
		p.Reasons = append(p.Reasons, fmt.Sprintf(
			"%s and %s are different formats, so these are editions of one work rather than one edition filed twice",
			a.Format, b.Format))

		// AND THE SECOND AUTOMATIC OUTCOME IN THIS FUNCTION, which is a
		// deliberate change to the rule stated above it, made against the
		// numbers below.
		//
		// The doc for this function grounds "exactly one automatic outcome" in
		// a cost asymmetry: a wrong split shows two rows in a list, a wrong
		// merge loses a book. That asymmetry is about MERGING. A variant link
		// does not merge: RepointEditionWork moves the second edition onto the
		// first's work and both editions survive, both playable, splittable
		// afterwards. Being wrong here shows one book carrying an edition of
		// another — visible and undoable — which sits on the cheap side of the
		// very asymmetry the rule was drawn from. So the rule is extended for
		// this relation only, and `same` and `part_of` keep it whole.
		//
		// For a title held in both formats, filed authors nearly always agree
		// outright; SamePerson's word-subset test takes most of the rest, which
		// differ only by a middle name (`John Cooke`/`John Esten Cooke`,
		// `Harriet Stowe`/`Harriet E. Beecher Stowe`). Two wholly different
		// authors over one title usually mean one book catalogued wrong, which
		// its file's own title catches, not a question about a pair. Two known
		// authors sharing only a name are answered above.
		//
		// Nearly every pair becomes a link rather than a question. The engine decides and a
		// person sees the rare leftovers.
		//
		// AN UNKNOWN AUTHOR IS NOT AN AGREEMENT. SamePerson is false when
		// either name is empty, so a book filed loose at the root gets the
		// card rather than the link — absence is not evidence, here as
		// everywhere else in this package.
		if who, ok := SharedPerson(a.Identity.Authors, b.Identity.Authors); ok {
			p.Auto = true
			p.Confidence = 1.0
			p.Reasons = append(p.Reasons, fmt.Sprintf(
				"both are filed under %q, so the same author in two formats is one work", who))
		}
		return p
	}

	// --- parts before duplicates -------------------------------------------
	// Checked first on purpose. Two parts of one release share every metadata
	// signal a duplicate does, so asking "are these the same?" before "are these
	// halves?" gets the dangerous answer.
	if rel, why, ok := partRelation(a, b); ok {
		p.Relation = rel
		p.Reasons = append(p.Reasons, why)
		p.Confidence = 0.9
		return p
	}

	// --- the only automatic outcome ----------------------------------------
	if !a.FilesComplete || !b.FilesComplete {
		p.Reasons = append(p.Reasons,
			"file list is a sample on at least one side, so identity cannot be proven from it")
	} else if ok, why := provenIdentical(a.Files, b.Files); ok {
		p.Relation, p.Auto, p.Confidence = RelationSame, true, 1.0
		p.Reasons = append(p.Reasons, why)
		return p
	} else if why != "" {
		p.Reasons = append(p.Reasons, why)
	}

	// --- everything else is a question -------------------------------------
	eq, n, audio := countStreamEqual(a.Files, b.Files)

	// Unless the only thing that ever paired them was a coincidence of length.
	//
	// In a real review queue most pair cards were paired by nothing but two
	// stated runtimes within 2%, and every one of them printed
	// "none of N compared files share an audio fingerprint" as its own
	// evidence. The engine had already established they are different
	// recordings, then asked a person to rule on two books sharing no
	// identifier, no title and not one file — questions with no answer worth
	// giving. PairTolerance's own comment says it proposes far more than it
	// should settle; this is where that stops being a warning and becomes true.
	//
	// DISTINCT loses nothing: with no identifier, no title and no matching
	// audio, there was never evidence of a relationship for a person to
	// confirm. A real duplicate still pairs on its identifier, its title, or a
	// fingerprint, and reaches the queue through those.
	if byRuntime && !byIdentifier && !byTitle && !byAudio {
		compared := "no files could be compared"
		if n > 0 {
			compared = fmt.Sprintf("none of %d compared files match by %s", n, comparedBy(n, audio))
		}
		p.Reasons = append(p.Reasons,
			"a close stated runtime is all these two share: no identifier, no matching title, and "+compared)
		return p
	}

	// Nor when the title is all they share and two different people wrote
	// them. Live: Frederick Marryat's The Wolf and Frank Norris' Wolf, a
	// play; Thomas Middleton' The Changeling and Vernon Lee's Changeling — each
	// asked as "another edition?" at 0.8 on nothing but the name. Filed under
	// two people, with no identifier and no file in common, they are two
	// books, and saying so is the cheap side of the asymmetry above: a wrong
	// split is two rows. Both authors must be KNOWN — a book filed loose at
	// the root still asks.
	if why, ok := onlyANameShared(a, b, byIdentifier, byAudio); ok {
		p.Reasons = append(p.Reasons, why)
		return p
	}

	switch {
	case n > 0 && eq == 0:
		// Compared the files and none of them matched. "Different recordings"
		// only when it was audio that was compared: two ebooks whose bytes
		// differ are different files, which says nothing about recordings.
		p.Relation = RelationVariant
		p.Confidence = 0.8
		conclusion := "so these are different files"
		if audio == n {
			conclusion = "so these are different recordings"
		}
		p.Reasons = append(p.Reasons,
			fmt.Sprintf("none of %d compared files match by %s, %s", n, comparedBy(n, audio), conclusion))

		// NOT LINKED ON ITS OWN, and deliberately. Two copies of one book in
		// one format were linked as editions automatically for a day, and the
		// link keeps one of the two works by UUID order: books lose their
		// Hardcover match to it. So an edition exists only when the metadata
		// says there are two, and a second plain copy is the same book twice —
		// the later one goes.
	case n > 0:
		p.Relation = RelationSame
		p.Confidence = float64(eq) / float64(n)
		p.Reasons = append(p.Reasons,
			fmt.Sprintf("%d of %d compared files match; not every file could be compared, so this is a proposal", eq, n))
	default:
		// Paired on metadata alone, with no audio to check. Deliberately the
		// weakest outcome available: sidecar runtimes can disagree by a third
		// about two copies whose audio is identical.
		p.Relation = RelationSame
		p.Confidence = 0.4
		p.Reasons = append(p.Reasons,
			"paired on metadata only — no audio fingerprints available on either side")
	}
	return p
}

// provenIdentical is the auto-merge proof obligation: same file count, and every
// file matching its counterpart AT THE SAME ORDINAL POSITION.
//
// Position, never a number parsed out of the filename. Two copies of
// The Monster Men can hold the same 416 files numbered 1..416 and
// 8..423; index-matching pairs 409 and calls seven missing on each side, while
// position-matching pairs all 416.
//
// Whole-file hashes are accepted as proof, but cannot be relied on to find it:
// two copies can differ in every file by exactly 128 bytes of ID3v1 trailer
// while the audio is identical. StreamHash is what settles those.
func provenIdentical(a, b []File) (bool, string) {
	if len(a) == 0 || len(b) == 0 {
		return false, ""
	}
	if len(a) != len(b) {
		return false, fmt.Sprintf("file counts differ (%d vs %d), so this cannot be a proven duplicate", len(a), len(b))
	}
	streamed, content := 0, 0
	for i := range a {
		switch {
		case a[i].StreamHash != "" && a[i].StreamHash == b[i].StreamHash:
			streamed++
		case a[i].ContentHash != "" && a[i].ContentHash == b[i].ContentHash:
			content++
		default:
			return false, fmt.Sprintf("file %d of %d does not match its counterpart", i+1, len(a))
		}
	}
	switch {
	case streamed == len(a):
		return true, fmt.Sprintf("all %d files share an audio fingerprint, in order", len(a))
	case content == len(a):
		return true, fmt.Sprintf("all %d files are byte-identical, in order", len(a))
	default:
		return true, fmt.Sprintf("all %d files match in order (%d by audio fingerprint, %d byte-identical)",
			len(a), streamed, content)
	}
}

// partRelation looks for the "(N of M)" token that separates parts of one
// release from copies of it.
func partRelation(a, b Subject) (Relation, string, bool) {
	pa, ta, oka := partOfSubject(a)
	pb, tb, okb := partOfSubject(b)
	if !oka || !okb {
		return "", "", false
	}
	if ta != tb {
		// Both claim to be parts, of different wholes. Not our call to make.
		return "", "", false
	}
	if pa == pb {
		// The same part of the same whole — a duplicate, not a pair of halves.
		return "", "", false
	}
	return RelationPartOf, fmt.Sprintf(
		"parts %d and %d of %d of one release; merging joins them, deduplicating would discard one",
		pa, pb, ta), true
}

// partOfSubject reads the token from the directory name or, failing that, from
// the files. Directory first: the token describes the release, and a release is
// what a directory holds.
func partOfSubject(s Subject) (part, total int, ok bool) {
	if p, t, ok := PartOf(s.Dir); ok {
		return p, t, true
	}
	for _, f := range s.Files {
		if p, t, ok := PartOf(f.Path); ok {
			return p, t, true
		}
	}
	return 0, 0, false
}

// countStreamEqual compares files pairwise by position, using the audio
// fingerprint where both sides have one and the whole-file hash otherwise.
// Returns how many matched, how many could be compared at all, and how many
// of the comparisons were by AUDIO — which the evidence needs, because the two
// kinds of match mean different things and are not printed as one.
func countStreamEqual(a, b []File) (equal, compared, byAudio int) {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	for i := 0; i < n; i++ {
		switch {
		case a[i].StreamHash != "" && b[i].StreamHash != "":
			compared++
			byAudio++
			if a[i].StreamHash == b[i].StreamHash {
				equal++
			}
		case a[i].ContentHash != "" && b[i].ContentHash != "":
			compared++
			if a[i].ContentHash == b[i].ContentHash {
				equal++
			}
		}
	}
	return equal, compared, byAudio
}

// comparedBy names what a comparison of n files actually compared.
//
// SAYS "AUDIO FINGERPRINT" ONLY WHEN IT WAS ONE. A comparison that fell back
// to the whole-file hash says so. For two ebooks that is every comparison,
// since an ebook has no audio to fingerprint, and "1 of 1 compared files share
// an audio fingerprint" would read as audio evidence about books that have
// none.
func comparedBy(n, byAudio int) string {
	switch byAudio {
	case n:
		return "audio fingerprint"
	case 0:
		return "whole-file hash"
	default:
		return fmt.Sprintf("audio fingerprint or whole-file hash (%d by audio)", byAudio)
	}
}

func sharedIdentifier(a, b Identity) string {
	if a.ASIN != "" && strings.EqualFold(a.ASIN, b.ASIN) {
		// Named as a pairing reason and nothing more. One ASIN can span two
		// halves of a single book, so this must never read
		// as authority to merge.
		return fmt.Sprintf("shared ASIN %s", a.ASIN)
	}
	if a.ISBN != "" && strings.EqualFold(a.ISBN, b.ISBN) {
		return fmt.Sprintf("shared ISBN %s", a.ISBN)
	}
	return ""
}

func runtimesClose(a, b, tol float64) (float64, bool) {
	if a <= 0 || b <= 0 {
		return 0, false
	}
	lo, hi := a, b
	if lo > hi {
		lo, hi = hi, lo
	}
	d := math.Abs(hi/lo - 1)
	return d, d <= tol
}

// onlyANameShared says why two subjects are two books when all that paired
// them is a name and they are filed under two different people: no shared
// identifier, no matching file, and both authors KNOWN — an author nobody
// filed is no disagreement.
func onlyANameShared(a, b Subject, byIdentifier, byAudio bool) (string, bool) {
	if byIdentifier || byAudio || len(a.Identity.Authors) == 0 || len(b.Identity.Authors) == 0 {
		return "", false
	}
	if _, ok := SharedPerson(a.Identity.Authors, b.Identity.Authors); ok {
		return "", false
	}
	return fmt.Sprintf(
		"a title is all these two share: one is filed under %q and the other under %q, with no identifier or file in common",
		a.Identity.Authors[0], b.Identity.Authors[0]), true
}

// SharedPerson names a person both lists credit, if there is one, by
// SamePerson.
//
// ANY pair across the two lists, not the first of each: a work with two authors
// is still the same work as its audiobook filed under one of them, which is how
// a collaboration is shelved. Returns the name as the first side wrote it, for
// the evidence line a person reads.
func SharedPerson(a, b []string) (string, bool) {
	for _, x := range a {
		for _, y := range b {
			if SamePerson(x, y) {
				return x, true
			}
		}
	}
	return "", false
}
