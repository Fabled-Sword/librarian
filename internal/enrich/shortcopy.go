package enrich

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
)

// A COPY FAR SHORTER THAN ITS BOOK MAY BE ONE PART OF IT.
//
// A book sold in parts is joined once every part is on the shelf (parts.go),
// but only a copy known to be a part takes part in that. A copy whose folder
// never said "(2 of 3)" passes for the whole book: it is matched to the whole
// book's record and is never joined. Its running time gives it away. The
// catalogue states how long the book's audiobook runs, and a copy running a
// fraction of that holds a fraction of the book.
//
// It is a CARD, not an act, because the running time cannot say which part a
// copy is, and because an abridged or dramatized recording of the whole book
// runs short too. The card asks which part it is and takes the answer in
// place. Dismissing it says the copy is the whole book, and it is not asked
// again.

// The card this sweep raises. Exported because a person setting a copy's part
// anywhere (Edit details as well as the card) answers it, and the handler
// doing that settles it.
const (
	ShortCopyKind  = "catalogue_short"
	ShortCopyField = "catalogue_runtime"
)

// shortShare is how much of the stated runtime a copy may fall short of
// before it is asked about. Under 0.6 catches a half and a third of a book; a
// whole recording rarely runs that short of the standard reading except when
// abridged or dramatized, and Dismiss is the answer for those.
const shortShare = 0.6

// cardShortCopies cards every audiobook running far short of its book, and
// takes back the cards whose copy has since been answered or no longer runs
// short (a part was set, or the copy was matched to another record).
func (s *Service) cardShortCopies(ctx context.Context) int {
	rows, err := s.Q.ListShortAudiobooks(ctx, dbq.ListShortAudiobooksParams{
		FieldName: ShortCopyField, Kind: ShortCopyKind, Share: shortShare,
	})
	if err != nil {
		s.log().Warn("enrich: could not list the shelf's short audiobooks", "err", err)
		return 0
	}
	short := make(map[[16]byte]bool, len(rows))
	for _, r := range rows {
		short[r.EditionID.Bytes] = true
		if r.Carded {
			continue
		}
		if err := s.raiseCard(ctx, r.EditionID, r.LibraryID, ShortCopyKind, ShortCopyField,
			shortMessage(r.RuntimeSeconds, r.StatedSeconds)); err != nil {
			s.log().Warn("enrich: could not card a short audiobook", "title", r.Title, "err", err)
		}
	}
	open, err := s.Q.ListOpenEditionCards(ctx, dbq.ListOpenEditionCardsParams{
		FieldName: ShortCopyField, Kind: ShortCopyKind,
	})
	if err != nil {
		s.log().Warn("enrich: could not list short-audiobook cards", "err", err)
		return len(rows)
	}
	for _, edition := range open {
		if short[edition.Bytes] {
			continue
		}
		s.withdrawShortCard(ctx, edition)
	}
	return len(rows)
}

func (s *Service) withdrawShortCard(ctx context.Context, edition pgtype.UUID) {
	if _, err := s.Q.WithdrawScanAlert(ctx, dbq.WithdrawScanAlertParams{
		EntityKind: "edition", EntityID: edition, FieldName: ShortCopyField, Kind: ShortCopyKind,
	}); err != nil {
		s.log().Warn("enrich: could not withdraw a card", "err", err)
	}
}

// shortMessage is the card on a copy running far short of its book.
func shortMessage(runtime, stated int32) string {
	return fmt.Sprintf("This copy runs %s, and the catalogue says the audiobook of this book runs %s. "+
		"A copy that much shorter is often one part of a book sold in parts. If it is, say which part, "+
		"and it is joined to the other parts once they are all here. If it is the whole book, an abridged "+
		"or dramatized recording, dismiss this and it is not asked again.",
		hoursMinutes(runtime), hoursMinutes(stated))
}

// hoursMinutes is a running time as a person reads one: "7h 05m", "45m".
func hoursMinutes(seconds int32) string {
	m := (seconds + 30) / 60
	if m < 60 {
		return fmt.Sprintf("%dm", m)
	}
	return fmt.Sprintf("%dh %02dm", m/60, m%60)
}
