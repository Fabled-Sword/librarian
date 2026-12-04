package ingest

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/grouping"
	"github.com/Fabled-Sword/librarian/internal/scanner"
)

// chapterSpec is one chapter before it becomes a row. Seconds from the start of
// the BOOK, not of a file — the same frame reading_positions uses, so a
// position and a chapter boundary are directly comparable without anything
// having to know which file either landed in.
type chapterSpec struct {
	Title string
	Start float64
	// End is 0 when unknown, which a sidecar chapter list can legitimately be
	// for its final entry.
	End float64
}

// chapters writes the edition's chapter list, and never fails an ingest.
//
// Same posture as covers: a book with no chapter list is a book you can still
// play from beginning to end, so every failure here is logged and swallowed.
func (in *Ingester) chapters(ctx context.Context, d scanner.DirectoryScan, a grouping.Assembly, editionID pgtype.UUID) {
	// Asked first, so a rescan does not rewrite a list that is already there.
	// That guard is also what will protect a hand-edited chapter list the day
	// there is a surface to edit one from: this must never be the thing that
	// silently replaces a human's work, which is Audiobookshelf complaint #1.
	n, err := in.Q.CountChapters(ctx, editionID)
	if err != nil {
		in.log().Info("ingest: could not check for existing chapters", "dir", d.Dir, "err", err)
		return
	}
	if n > 0 {
		return
	}

	specs := chapterSpecs(d, a)
	if len(specs) == 0 {
		return
	}

	// WHAT THESE CHAPTERS ARE WORTH, recorded before they are written.
	//
	// This was missing, and it mattered on real data. `field_priorities` ranks
	// chapters audnexus 1 against filetag 2, so Audnexus's real chapter
	// names are meant to displace the file's — but nothing stamped provenance
	// here, so the rows existed with no recorded source at all. A copy of
	// `1601` came out of a scan with TWO chapters for a 12h34m book, both
	// titled `1 - Dark Tales - Bram Stoker - 1601 (2013)` from the album tag, and
	// the audio pass had no way to tell that from a list worth keeping.
	//
	// The lock is checked for the same reason cover.go checks it: a person who
	// fixed this list said so, and a rescan is not allowed to argue.
	ok, err := in.Q.FieldWriteAllowed(ctx, dbq.FieldWriteAllowedParams{
		EntityKind: "edition", EntityID: editionID, FieldName: "chapters",
		SourceKind: "filetag", SourceRef: "",
	})
	if err != nil {
		in.log().Info("ingest: could not check the chapters field", "dir", d.Dir, "err", err)
		return
	}
	if !ok {
		in.log().Info("ingest: chapters left alone, a better source or a person has them",
			"edition", db.UUIDString(editionID), "dir", d.Dir)
		return
	}
	for i, c := range specs {
		var end pgtype.Numeric
		if c.End > 0 {
			end = db.Numeric(c.End, 3)
		}
		if _, err := in.Q.InsertChapter(ctx, dbq.InsertChapterParams{
			EditionID:    editionID,
			Ordinal:      int32(i),
			Title:        c.Title,
			StartSeconds: db.Numeric(c.Start, 3),
			EndSeconds:   end,
		}); err != nil {
			in.log().Error("ingest: could not write a chapter",
				"edition", db.UUIDString(editionID), "ordinal", i, "err", err)
			return
		}
	}

	// Provenance in the same breath as the value, as cover.go's comment puts
	// it. Without this row the list reads as having no source, and a source
	// that is not recorded cannot be outranked — which is how a filename came
	// to outrank the only provider that knows a recording's real chapters.
	if _, err := in.Q.UpsertFieldProvenance(ctx, dbq.UpsertFieldProvenanceParams{
		EntityKind: "edition",
		EntityID:   editionID,
		FieldName:  "chapters",
		SourceKind: "filetag",
		Locked:     false,
	}); err != nil {
		in.log().Error("ingest: chapters written but provenance not recorded",
			"edition", db.UUIDString(editionID), "dir", d.Dir, "err", err)
	}
}

// chapterSpecs decides what the chapters are.
func chapterSpecs(d scanner.DirectoryScan, a grouping.Assembly) []chapterSpec {
	// The sidecar first, and only when it is talking about THIS book. A sidecar
	// naming a different novel carries that novel's chapter list too, and
	// importing it would put someone else's chapter titles on 40 hours of
	// audio. A fair share of ebook sidecars name a different
	// book than their own directory.
	if d.SidecarIsAboutThisBook() && len(d.Sidecar.Chapters) > 0 {
		return fromSidecar(d.Sidecar.Chapters)
	}
	played := grouping.Played(a.Ordered)
	if cues := fromCues(d, played); len(cues) > 0 {
		return cues
	}
	return fromFiles(played)
}

// fromCues reads the chapters a download's .cue sheets give: each
// file's tracks, offset by where that file starts in the book. A file with no
// sheet of its own is one chapter, as fromFiles would make it. Nil when no
// sheet matched a file, or when a duration is missing — an offset after a
// missing one would be wrong, and so would everything after it.
func fromCues(d scanner.DirectoryScan, files []grouping.File) []chapterSpec {
	if len(d.CueSheets) == 0 || len(files) == 0 {
		return nil
	}
	var out []chapterSpec
	var at float64
	matched := false
	for i, f := range files {
		if f.DurationSeconds <= 0 {
			return nil
		}
		tracks := d.CueTracksFor(f.Path)
		// Tracks that start past the file's end describe a different rip.
		var kept []scanner.CueTrack
		for _, t := range tracks {
			if t.Start < f.DurationSeconds {
				kept = append(kept, t)
			}
		}
		if len(kept) == 0 {
			out = append(out, fileChapter(f, i, at))
			at += f.DurationSeconds
			continue
		}
		matched = true
		for j, t := range kept {
			end := f.DurationSeconds
			if j+1 < len(kept) {
				end = kept[j+1].Start
			}
			title := strings.TrimSpace(t.Title)
			if title == "" {
				title = "Chapter " + strconv.Itoa(len(out)+1)
			}
			out = append(out, chapterSpec{Title: title, Start: at + t.Start, End: at + end})
		}
		at += f.DurationSeconds
	}
	if !matched || len(out) < 2 {
		return nil
	}
	return out
}

func fromSidecar(cs []scanner.SidecarChapter) []chapterSpec {
	out := make([]chapterSpec, 0, len(cs))
	for i, c := range cs {
		title := strings.TrimSpace(c.Title)
		if title == "" {
			title = "Chapter " + strconv.Itoa(i+1)
		}
		out = append(out, chapterSpec{Title: title, Start: c.Start, End: c.End})
	}
	return out
}

// fromFiles makes one chapter per file at cumulative offsets.
//
// NOT a fallback so much as the right answer for the layout most of this
// library is in: a chapter-split rip's files ARE its chapters, and 416 of them
// with no sidecar is otherwise 40 hours with no way to navigate.
//
// A single file is left alone. One chapter spanning the whole book tells a
// listener nothing they did not already know and puts a useless entry in every
// chapter menu.
func fromFiles(files []grouping.File) []chapterSpec {
	if len(files) < 2 {
		return nil
	}
	// Every duration or none. A missing one makes every offset after it wrong,
	// and chapter marks that drift are worse than no chapter marks — you stop
	// trusting the ones that are right.
	for _, f := range files {
		if f.DurationSeconds <= 0 {
			return nil
		}
	}

	out := make([]chapterSpec, 0, len(files))
	var at float64
	for i, f := range files {
		out = append(out, fileChapter(f, i, at))
		at += f.DurationSeconds
	}
	return out
}

// fileChapter is one whole file as a chapter starting at `at`.
func fileChapter(f grouping.File, i int, at float64) chapterSpec {
	title := strings.TrimSpace(f.Tags.Title)
	if title == "" {
		// The filename without its extension. Usually "01 - The Emperor's
		// Soul" or similar, which is a better chapter name than "Chapter 1"
		// and is what the ripper actually knew.
		base := filepath.Base(f.Path)
		title = strings.TrimSpace(strings.TrimSuffix(base, filepath.Ext(base)))
	}
	if title == "" {
		title = "Chapter " + strconv.Itoa(i+1)
	}
	return chapterSpec{Title: title, Start: at, End: at + f.DurationSeconds}
}
