package enrich

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/providers"
)

// AN IDENTIFIER TWO EDITIONS CLAIM, SETTLED BY WHAT IT NAMES.
//
// edition_identifiers is unique on (scheme, value), so the second edition
// whose files carry an ISBN or ASIN gets a card, "identifier … already names
// another edition", which a person can do nothing useful with. Hardcover
// says which book the identifier is, and each edition's Hardcover link says
// which book it is:
//
//   - The claimant's book alone: the holder's data is wrong. The identifier
//     moves to the claimant.
//   - The holder's book alone: the claimant's data is wrong (its files carry
//     another book's ISBN). The holder keeps it.
//   - Both: one book in two places, which pairing and the one-copy pass
//     settle. The holder keeps it.
//   - Neither: it names no book here — a two-book collection's ISBN on a
//     single volume, or a wrong number.
//
// Every outcome withdraws the card and records a verdict against the edition
// refused the identifier, which is what keeps that edition's next scan from
// claiming it again and raising the card a second time.

// IdentifierReport is what one settling pass did.
type IdentifierReport struct {
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished"`
	// Considered open cards; Settled of them withdrawn, Given of those by
	// moving the identifier to the edition it names.
	Considered  int    `json:"considered"`
	Settled     int    `json:"settled"`
	Given       int    `json:"given"`
	Unreachable bool   `json:"unreachable,omitempty"`
	Error       string `json:"error,omitempty"`
}

// identifierOutcome is what settling one collision does: whether the
// identifier moves to the claimant, and the verdict recorded against the
// edition that does not keep it.
type identifierOutcome struct {
	Give    bool
	Verdict string
}

// settleIdentifier decides from the books each edition is linked to (0 when
// none) and the books Hardcover says the identifier names.
func settleIdentifier(claimantBook, ownerBook int, named []providers.HardcoverEdition) identifierOutcome {
	names := map[int]bool{}
	for _, h := range named {
		names[h.BookID] = true
	}
	claimant := claimantBook != 0 && names[claimantBook]
	owner := ownerBook != 0 && names[ownerBook]
	switch {
	case claimant && owner:
		return identifierOutcome{Verdict: "same_book"}
	case claimant:
		return identifierOutcome{Give: true, Verdict: "another_book"}
	case owner:
		return identifierOutcome{Verdict: "another_book"}
	}
	return identifierOutcome{Verdict: "no_book_here"}
}

// identifierAsk is how a scheme is put to Hardcover: asin, isbn13, isbn10.
func identifierAsk(scheme, value string) (asin, isbn13, isbn10 string) {
	switch scheme {
	case "isbn13":
		return "", value, ""
	case "isbn10":
		return "", "", value
	case "asin", "audible_asin":
		return value, "", ""
	}
	return "", "", ""
}

func noEdition(u pgtype.UUID) bool { return !u.Valid || u.Bytes == [16]byte{} }

// SettleIdentifierCollisions settles every open identifier card it can.
func (s *Service) SettleIdentifierCollisions(ctx context.Context) (rep IdentifierReport) {
	rep.Started = time.Now()
	defer func() { rep.Finished = time.Now() }()
	if s.Hardcover == nil {
		return rep
	}
	rows, err := s.Q.ListIdentifierCollisions(ctx)
	if err != nil {
		rep.Error = fmt.Sprintf("list identifier cards: %v", err)
		return rep
	}
	rep.Considered = len(rows)
	for _, r := range rows {
		if ctx.Err() != nil {
			rep.Error = ctx.Err().Error()
			return rep
		}
		asin, isbn13, isbn10 := identifierAsk(r.Scheme, r.Value)
		if r.Value == "" || asin+isbn13+isbn10 == "" {
			continue // a card this pass cannot read stays for a person
		}

		// NOTHING LEFT TO SETTLE: the identifier is free, already the
		// claimant's, or held by another copy of the same book.
		if noEdition(r.Owner) || r.Owner == r.Claimant ||
			(!noEdition(r.ClaimantWork) && r.ClaimantWork == r.OwnerWork) {
			if s.withdrawIdentifierCard(ctx, r) {
				rep.Settled++
			}
			continue
		}

		named, err := s.Hardcover.EditionsByIdentifiers(ctx, asin, isbn13, isbn10)
		if err != nil {
			if !errors.Is(err, providers.ErrUnconfigured) {
				rep.Unreachable = true
				rep.Error = err.Error()
			}
			return rep // the rest wait for the next run
		}
		out := settleIdentifier(int(r.ClaimantBook), int(r.OwnerBook), named)
		if err := s.inTx(ctx, func(q *dbq.Queries) error {
			return applyIdentifierOutcome(ctx, q, r, out, named)
		}); err != nil {
			s.log().Warn("enrich: could not settle an identifier two editions claim",
				"claimant", db.UUIDString(r.Claimant), "identifier", r.Scheme+"="+r.Value, "err", err)
			continue
		}
		rep.Settled++
		if out.Give {
			rep.Given++
		}
		s.log().Info("enrich: settled an identifier two editions claimed",
			"identifier", r.Scheme+"="+r.Value, "claimant", db.UUIDString(r.Claimant),
			"holder", db.UUIDString(r.Owner), "verdict", out.Verdict, "moved", out.Give)
	}
	return rep
}

// applyIdentifierOutcome writes one settlement in one transaction.
func applyIdentifierOutcome(ctx context.Context, q *dbq.Queries, r dbq.ListIdentifierCollisionsRow,
	out identifierOutcome, named []providers.HardcoverEdition) error {
	refused := r.Claimant
	if out.Give {
		refused = r.Owner
		if _, err := q.GiveIdentifierTo(ctx, dbq.GiveIdentifierToParams{
			Claimant: r.Claimant, Scheme: r.Scheme, Value: r.Value, Owner: r.Owner,
		}); err != nil {
			return fmt.Errorf("move the identifier: %w", err)
		}
		// Both editions' identifiers changed, so both are due a fresh link.
		if err := q.ForgetHardcoverLinks(ctx, []pgtype.UUID{r.Claimant, r.Owner}); err != nil {
			return fmt.Errorf("forget the old links: %w", err)
		}
	}
	var book *int32
	if len(named) > 0 {
		b := int32(named[0].BookID)
		book = &b
	}
	if err := q.RecordIdentifierVerdict(ctx, dbq.RecordIdentifierVerdictParams{
		EditionID: refused, Scheme: r.Scheme, Value: r.Value, Verdict: out.Verdict, HardcoverBook: book,
	}); err != nil {
		return fmt.Errorf("record the verdict: %w", err)
	}
	_, err := q.WithdrawScanAlert(ctx, dbq.WithdrawScanAlertParams{
		EntityKind: "edition", EntityID: r.Claimant, FieldName: r.FieldName, Kind: "scan_warning",
	})
	return err
}

// withdrawIdentifierCard takes back a card whose collision is gone.
func (s *Service) withdrawIdentifierCard(ctx context.Context, r dbq.ListIdentifierCollisionsRow) bool {
	n, err := s.Q.WithdrawScanAlert(ctx, dbq.WithdrawScanAlertParams{
		EntityKind: "edition", EntityID: r.Claimant, FieldName: r.FieldName, Kind: "scan_warning",
	})
	if err != nil {
		s.log().Warn("enrich: could not withdraw an identifier card", "err", err)
		return false
	}
	return n > 0
}
