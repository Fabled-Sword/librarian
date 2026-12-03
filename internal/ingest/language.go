package ingest

import (
	"context"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/scanner"
)

// The language helpers live in internal/scanner, the package that owns
// DirectoryScan and MediaFile, so every caller reads one fold:
// scanner.Language for the book, scanner.StatedLanguage for a sidecar's claim
// alone.

// recordLanguage writes what language a book is in. It asks nobody anything.
//
// THIS USED TO RAISE A CARD, and the card was the defect — not the detection
// behind it. Its own comment defended the choice: *"which of the two it is
// cannot be decided from metadata — only someone who reads it knows."* True of
// METADATA, and metadata was treated as the only evidence there is. An EPUB
// carries the book's text, and the two cases the card could not separate come
// apart the moment anything reads it:
//
//   - Audiobookshelf matched an English book to a foreign edition and wrote
//     that edition's metadata and cover over English prose. The CLAIM is what
//     is wrong, and correcting it is not a question.
//   - The book really is in another language. Also not a question — it is a
//     fact, recorded on the book, and nobody needs to be asked to confirm
//     it.
//
// The general test: a card asking a human to
// decide a fact the system can determine is a bug; a card asking a human to
// authorize an action on their files is the product.
//
// Prose and claim nearly always agree. A few EPUBs state a language the prose
// would not confirm, such as an English novel claiming `ru`; the prose decides,
// and neither produces a card.
//
// Best-effort and logged rather than fatal: a scan that abandoned a library
// because one language could not be written would be worse than a stale field.
// The query is a no-op when the value has not moved, so an unchanged library
// writes nothing.
func (in *Ingester) recordLanguage(
	ctx context.Context, d scanner.DirectoryScan, files []scanner.MediaFile, editionID pgtype.UUID,
) {
	// ANY OPEN CARD GOES, unconditionally and first. This check raised them for
	// as long as it existed, and a claim the engine can raise and cannot lower
	// is a claim that accumulates. Every one of them is now
	// answerable from the file, so none of them is a person's to dismiss —
	// including on the books this scan has nothing new to say about.
	in.withdrawScanAlert(ctx, editionID, fieldLanguage)

	language := scanner.Language(d, files)
	if language == "" {
		// Nothing stated it and nothing could read it. Leaving the stored value
		// alone is right for the same reason an unprobed scan must not erase a
		// runtime: silence is not a correction, and many editions state no
		// language at all.
		return
	}
	if _, err := in.Q.RefreshEditionLanguageIfUnlocked(ctx, dbq.RefreshEditionLanguageIfUnlockedParams{
		EditionID: editionID, Language: &language,
	}); err != nil {
		in.log().Warn("ingest: could not record the language", "dir", d.Dir, "err", err)
	}
}
