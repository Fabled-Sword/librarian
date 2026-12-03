package enrich

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/ingest"
	"github.com/Fabled-Sword/librarian/internal/providers"
)

// AudioSource answers about one RECORDING, keyed by ASIN. *providers.Client
// satisfies it.
//
// A separate interface from CatalogueSource because it asks a different kind of
// question: the bibliography source is asked about an author and answers with
// their books, and this one is asked about a single recording. Nil is a
// supported value — an instance with no audio source still builds its
// catalogue, and nothing here may gate a scan.
type AudioSource interface {
	AudioBookFor(context.Context, string) (providers.AudioBook, bool, error)
	AudioChaptersFor(context.Context, string) (providers.AudioChapters, bool, error)
}

// audioProvider is the source code these writes are stamped under.
const audioProvider = providers.AudioProvider

// recordingsPerRun bounds one pass.
//
// Audnexus is paced at 30 calls a minute and this pass makes up to two
// calls per recording, so 200 recordings is about fifteen minutes of asking —
// long enough to make real progress on a first run, short enough that the pass
// ends rather than appearing hung. The list is re-read next run, so a shelf
// bigger than this finishes over several.
const recordingsPerRun = 200

// AudioReport is what one audio pass did.
type AudioReport struct {
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished"`
	// Considered is how many recordings could still be improved when the run
	// began: audiobook editions holding an ASIN, with no chapters or no
	// narrator.
	Considered int `json:"considered"`
	// Narrated had a narrator written from the provider's answer.
	Narrated int `json:"narrated"`
	// Chaptered had a chapter list written.
	Chaptered int `json:"chaptered"`
	// Chapters is how many chapter rows that came to.
	Chapters int `json:"chapters"`
	// Unknown is how many ASINs the provider does not hold. Not a failure:
	// Audnexus is Audible's catalogue, and a library holds recordings that
	// were never sold there.
	Unknown int `json:"unknown"`
	Reach
}

// FillAudio asks Audnexus about the recordings on the shelf, and writes what
// only it knows: the narrator and the chapters.
//
// WHY THIS IS THE HALF THAT COMES FIRST. `field_priorities` ranks audnexus
// FIRST for narrator and chapters, because it is the only source that has them.
// Without this pass that ranking describes an intent nothing can act on, which
// is also why splitting that ranking by format had nothing to split: the
// audio-specific source did not answer.
//
// CHAPTERS ARE FILLED, NEVER REPLACED. metadata.sql states the rule — chapters
// are locked from the moment they exist and the list is replaced wholesale by a
// person's accept or not at all — so a book that has chapters is finished with,
// whoever wrote them. The narrator goes through field_write_allowed like every
// other provider write, so a person's answer and a better-ranked source both
// stand.
//
// A named result for the deferred Finished stamp, as FillCatalogue.
func (s *Service) FillAudio(ctx context.Context) (rep AudioReport) {
	rep.Started = time.Now()
	defer func() { rep.Finished = time.Now() }()

	if s.Audio == nil {
		rep.Unconfigured = true
		return rep
	}

	rows, err := s.Q.ListRecordingsToAsk(ctx, recordingsPerRun)
	if err != nil {
		rep.Error = fmt.Sprintf("list recordings: %v", err)
		return rep
	}
	rep.Considered = len(rows)

	for _, r := range rows {
		if ctx.Err() != nil {
			rep.Error = ctx.Err().Error()
			return rep
		}

		book, ok, err := s.Audio.AudioBookFor(ctx, r.Asin)
		if err != nil {
			if rep.failed(err) {
				return rep
			}
			continue
		}
		rep.answered()
		if !ok {
			// Audnexus does not hold this ASIN. Counted rather than logged as
			// a problem: absence is not evidence of absence, and the miss is
			// cached on the short negative TTL so tomorrow asks again.
			rep.Unknown++
			continue
		}

		if r.WantsNarrator && len(book.Narrators) > 0 {
			wrote, err := s.storeNarrators(ctx, r.EditionID, book)
			if err != nil {
				s.log().Warn("enrich: could not store narrators", "edition", r.EditionID, "err", err)
			} else if wrote {
				rep.Narrated++
			}
		}

		if !r.WantsChapters {
			continue
		}
		chapters, ok, err := s.Audio.AudioChaptersFor(ctx, r.Asin)
		if err != nil {
			if rep.failed(err) {
				return rep
			}
			continue
		}
		rep.answered()
		if !ok {
			// A book Audnexus holds with no chapter list. Not counted as
			// Unknown — the recording IS known — and not an error either.
			continue
		}
		n, err := s.storeChapters(ctx, r.EditionID, chapters)
		if err != nil {
			s.log().Warn("enrich: could not store chapters", "edition", r.EditionID, "err", err)
			continue
		}
		if n > 0 {
			rep.Chaptered++
			rep.Chapters += n
		}
	}
	return rep
}

// storeNarrators writes the recording's narrators, reporting whether any
// landed.
//
// CLEAR THEN WRITE, inside one transaction, because narrators are a SET and
// AddEditionContributor upserts one row at a time — so without the clear a
// changed cast could only ever grow. The same shape as the scan's contributor
// refresh, and gated the same way: the clear only happens once the write is
// known to be allowed.
func (s *Service) storeNarrators(ctx context.Context, editionID pgtype.UUID, book providers.AudioBook) (bool, error) {
	wrote := false
	err := s.inTx(ctx, func(q *dbq.Queries) error {
		ok, err := q.FieldWriteAllowed(ctx, dbq.FieldWriteAllowedParams{
			EntityKind: "edition", EntityID: editionID, FieldName: "narrators",
			SourceKind: "provider", SourceRef: audioProvider,
		})
		if err != nil || !ok {
			return err
		}
		if err := q.ClearEditionNarrators(ctx, editionID); err != nil {
			return fmt.Errorf("clear narrators: %w", err)
		}
		if err := ingest.AddNarrators(ctx, q, editionID, book.Narrators); err != nil {
			return err
		}
		wrote = true
		return provenance(ctx, q, "edition", editionID, "narrators", audioProvider)
	})
	return wrote, err
}

// storeChapters REPLACES a recording's chapter list, reporting how many rows.
//
// It replaces rather than skipping an edition that already has chapters,
// because nearly every audiobook does: the scanner derives a list from the
// filenames and tags, which for a single-file book can be two rows both named
// after the album. `field_priorities` ranks Audnexus above a file tag for this
// field (audnexus 1, filetag 2), and a row count is not a trust ranking —
// skipping on one would let the worse source win.
//
// What protects a person's list is the lock inside field_write_allowed, checked
// below and ahead of the delete. The DELETE and the INSERTs share one
// transaction, so a failure part-way through leaves the old list intact rather
// than half of each; and because the whole thing is atomic, two passes reaching
// the same edition serialise instead of colliding on UNIQUE (edition_id,
// ordinal).
func (s *Service) storeChapters(ctx context.Context, editionID pgtype.UUID, ch providers.AudioChapters) (int, error) {
	n := 0
	err := s.inTx(ctx, func(q *dbq.Queries) error {
		n = 0
		ok, err := q.FieldWriteAllowed(ctx, dbq.FieldWriteAllowedParams{
			EntityKind: "edition", EntityID: editionID, FieldName: "chapters",
			SourceKind: "provider", SourceRef: audioProvider,
		})
		if err != nil || !ok {
			return err
		}
		// Paired with the inserts, as the query comment requires: a wholesale
		// replacement, never a merge. A no-op on an edition that has none.
		if err := q.DeleteChapters(ctx, editionID); err != nil {
			return fmt.Errorf("clear chapters: %w", err)
		}
		for i, c := range ch.Chapters {
			if _, err := q.InsertChapter(ctx, dbq.InsertChapterParams{
				EditionID:    editionID,
				Ordinal:      int32(i),
				Title:        c.Title,
				StartSeconds: seconds(c.StartSeconds),
				EndSeconds:   seconds(c.EndSeconds),
			}); err != nil {
				return fmt.Errorf("chapter %d: %w", i, err)
			}
			n++
		}
		return provenance(ctx, q, "edition", editionID, "chapters", audioProvider)
	})
	return n, err
}

// seconds is a chapter offset as the numeric column wants it.
//
// Three decimal places, because the source is milliseconds and that is exactly
// what fits: rounding to whole seconds would put every chapter mark up to half
// a second away from the words it belongs to, which on a chapter boundary is
// audible.
func seconds(f float64) pgtype.Numeric {
	var n pgtype.Numeric
	if err := n.Scan(strconv.FormatFloat(f, 'f', 3, 64)); err != nil {
		return pgtype.Numeric{}
	}
	return n
}
