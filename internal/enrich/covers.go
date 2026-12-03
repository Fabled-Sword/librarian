package enrich

import (
	"context"
	"errors"
	"strconv"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/providers"
)

// A matched ebook takes the catalogue's cover.
//
// An English MOBI can carry a foreign edition's jacket, embedded by whoever
// built the file. Nothing about the file says so — it declares English — so
// the scan chooses the picture it finds, and Hardcover's English jacket would
// sit unchosen in the picker. Only the catalogue knows what the book looks like
// in the reader's language.

// Images fetches a picture a provider named. *providers.Client satisfies it,
// through the same pacing every other Hardcover call takes.
type Images interface {
	FetchImage(ctx context.Context, url string) ([]byte, error)
}

// coverFinder names a Hardcover book's cover by its id, for a record whose
// facts name none. *providers.Client satisfies it too; an Images that cannot
// covers only the books whose facts carry a url.
type coverFinder interface {
	HardcoverBookCoverURL(ctx context.Context, id int) (string, error)
}

// CatalogueCoverSource is how the catalogue's cover is filed among a book's
// cover candidates, and what the picker says under it. The book page files it
// under the same name (api.catalogueCoverOption), so the two meet on one row.
const CatalogueCoverSource = "From the catalogue"

// coversPerPass bounds one pass. Each book whose record's picture is not yet
// held costs one fetch; a shelf of a thousand ebooks converges over a few
// hourly runs rather than in one burst at somebody else's image host.
const coversPerPass = 200

// CoverReport is what one pass did.
type CoverReport struct {
	Considered int `json:"considered"`
	Covered    int `json:"covered"`
	Unfetched  int `json:"unfetched"`
	// Stopped is a pass that gave up on an image host it could not reach,
	// leaving the rest for the next run.
	Stopped bool   `json:"stopped,omitempty"`
	Error   string `json:"error,omitempty"`
}

// CatalogueCovers puts the catalogue's cover on every due ebook.
//
// The file's pictures are not lost: they stay filed as candidates, so the book
// page still offers them, and choosing one locks it as any choice does. A
// cover a person already chose is locked, and the worklist leaves it out.
func (s *Service) CatalogueCovers(ctx context.Context) (rep CoverReport) {
	if s.Images == nil || s.Portraits == nil {
		return rep
	}
	due, err := s.Q.ListEbooksDueCatalogueCover(ctx, coversPerPass)
	if err != nil {
		rep.Error = err.Error()
		return rep
	}
	// One fetch per book, though two ebooks of one book share it.
	fetched := map[pgtype.UUID]pgtype.UUID{}
	unreachableInARow := 0
	for _, row := range due {
		if ctx.Err() != nil {
			break
		}
		rep.Considered++
		asset := row.CoverAssetID
		if !asset.Valid {
			got, ok := fetched[row.WorkID]
			if !ok {
				var err error
				if row.CoverUrl != "" {
					got, err = s.FetchCatalogueCover(ctx, row.WorkID, row.CoverUrl)
				} else {
					got, err = s.FetchHardcoverCover(ctx, row.HardcoverID)
				}
				if errors.Is(err, providers.ErrUnreachable) {
					// The host, not the picture: Hardcover holding every
					// call after a 429. Not remembered against the record, and after
					// a few in a row the pass leaves the rest for its next run.
					rep.Unfetched++
					if unreachableInARow++; unreachableInARow >= giveUpAfter {
						rep.Stopped, rep.Error = true, err.Error()
						break
					}
					continue
				}
				unreachableInARow = 0
				fetched[row.WorkID] = got
			}
			if !got.Valid {
				rep.Unfetched++
				continue
			}
			asset = got
		}
		if s.coverFromCatalogue(ctx, row.EditionID, asset) {
			rep.Covered++
		}
	}
	return rep
}

// FetchCatalogueCover downloads and stores a record's picture, and remembers
// it on the record so the book page and the next pass need not fetch it again.
// A failure is remembered too, for the hour the worklist waits out — but not
// a host that could not be reached, which is returned as
// providers.ErrUnreachable for the caller to judge: the pass counts it against
// its patience, and a page view remembers it as a miss.
func (s *Service) FetchCatalogueCover(ctx context.Context, workID pgtype.UUID, url string) (pgtype.UUID, error) {
	if s.Images == nil || s.Portraits == nil {
		return pgtype.UUID{}, nil
	}
	asset, err := s.downloadPicture(ctx, url)
	if errors.Is(err, providers.ErrUnreachable) {
		return pgtype.UUID{}, err
	}
	if asset.Valid {
		if err := s.Q.SetCatalogueCoverAsset(ctx, dbq.SetCatalogueCoverAssetParams{
			WorkID: workID, AssetID: asset,
		}); err != nil {
			s.log().Warn("enrich: could not record a catalogue cover", "work", db.UUIDString(workID), "err", err)
		}
		return asset, nil
	}
	if err != nil {
		s.log().Warn("enrich: could not fetch a catalogue cover", "work", db.UUIDString(workID), "err", err)
	}
	if err := s.Q.MarkCatalogueCoverChecked(ctx, workID); err != nil {
		s.log().Warn("enrich: could not mark a cover attempt", "work", db.UUIDString(workID), "err", err)
	}
	return pgtype.UUID{}, nil
}

// FetchHardcoverCover is the cover Hardcover gives for one of its books by id,
// downloaded, stored and remembered under that id — where the book page's
// picker finds it too. Failures are remembered as FetchCatalogueCover's are.
func (s *Service) FetchHardcoverCover(ctx context.Context, hardcoverID string) (pgtype.UUID, error) {
	if s.Portraits == nil {
		return pgtype.UUID{}, nil
	}
	finder, ok := s.Images.(coverFinder)
	id, err := strconv.Atoi(hardcoverID)
	if !ok || err != nil || id <= 0 {
		return pgtype.UUID{}, nil
	}
	url, err := finder.HardcoverBookCoverURL(ctx, id)
	if errors.Is(err, providers.ErrUnreachable) {
		return pgtype.UUID{}, err
	}
	if err != nil {
		s.log().Warn("enrich: could not ask hardcover for a cover", "book", hardcoverID, "err", err)
		url = ""
	}
	return s.storeHardcoverCover(ctx, hardcoverID, url)
}

// storeHardcoverCover downloads the picture at url and keeps it as the cover
// of Hardcover's book hardcoverID, in provider_covers. An empty url, or a
// picture that would not download, is remembered as a miss so the book is not
// asked about again for a while; a host that could not be reached is returned
// for the pass to judge, and not remembered.
func (s *Service) storeHardcoverCover(ctx context.Context, hardcoverID, url string) (pgtype.UUID, error) {
	record := func(asset pgtype.UUID) {
		if err := s.Q.RecordProviderCover(ctx, dbq.RecordProviderCoverParams{
			ProviderCode: "hardcover", ExternalID: hardcoverID, CoverUrl: url, AssetID: asset,
		}); err != nil {
			s.log().Warn("enrich: could not record a hardcover cover", "book", hardcoverID, "err", err)
		}
	}
	if url == "" {
		record(pgtype.UUID{})
		return pgtype.UUID{}, nil
	}
	asset, err := s.downloadPicture(ctx, url)
	if errors.Is(err, providers.ErrUnreachable) {
		return pgtype.UUID{}, err
	}
	if err != nil {
		s.log().Warn("enrich: could not fetch a hardcover cover", "book", hardcoverID, "err", err)
	}
	record(asset)
	return asset, nil
}

// downloadPicture fetches the picture at url and stores it, returning its
// asset id. The id is zero when the host sent nothing, or when the download
// or the store failed, and then err says which. A host that could not be
// reached comes back as providers.ErrUnreachable, so a pass can count it
// against its patience rather than remember it as a miss.
func (s *Service) downloadPicture(ctx context.Context, url string) (pgtype.UUID, error) {
	data, err := s.Images.FetchImage(ctx, url)
	if err != nil || len(data) == 0 {
		return pgtype.UUID{}, err
	}
	asset, err := s.Portraits.Put(ctx, data)
	if err != nil {
		return pgtype.UUID{}, err
	}
	return asset.ID, nil
}

// coverFromCatalogue sets the edition's cover, files it as a candidate, and
// says where it came from, in one transaction: a cover stamped Hardcover's that
// is not on the edition, or the reverse, would mislead the next rescan.
func (s *Service) coverFromCatalogue(ctx context.Context, editionID, asset pgtype.UUID) bool {
	id := db.UUIDString(asset)
	set := false
	err := s.inTx(ctx, func(q *dbq.Queries) error {
		n, err := q.SetEditionCoverFromCatalogue(ctx, dbq.SetEditionCoverFromCatalogueParams{
			EditionID: editionID, AssetID: asset,
		})
		if err != nil || n == 0 {
			// Zero rows: a person locked the cover since the worklist was read.
			return err
		}
		if _, err := q.UpsertFieldCandidate(ctx, dbq.UpsertFieldCandidateParams{
			EntityKind: "edition", EntityID: editionID, FieldName: "cover",
			SourceKind: "provider", SourceRef: CatalogueCoverSource, Value: &id,
		}); err != nil {
			return err
		}
		if err := provenance(ctx, q, "edition", editionID, "cover", catalogueProvider); err != nil {
			return err
		}
		set = true
		return nil
	})
	if err != nil {
		s.log().Warn("enrich: could not put the catalogue's cover on a book",
			"edition", db.UUIDString(editionID), "err", err)
		return false
	}
	return set
}

// fileChecker says whether a picture's file is in the data folder.
// *assets.Store satisfies it, alongside Portraits.
type fileChecker interface {
	Has(contentHash string) bool
}

// RecoverMissingPictures finds the stored pictures whose files have gone from
// the data folder and lets go of the ones a provider gave, so this run's
// passes fetch them again: the catalogue's covers, series gaps' covers and
// author portraits. The same bytes come back as the same asset row, so a
// book wearing one of those covers shows it again with nothing else changed.
// A book's own pictures come back from its files on the next scan instead.
//
// It reads every picture's hash and checks the disk for each, which on a
// healthy data folder finds nothing and costs one stat per picture.
func (s *Service) RecoverMissingPictures(ctx context.Context) (missing int) {
	files, ok := s.Portraits.(fileChecker)
	if !ok {
		return 0
	}
	rows, err := s.Q.ListAssetHashes(ctx)
	if err != nil {
		s.log().Warn("enrich: could not list stored pictures", "err", err)
		return 0
	}
	var gone []pgtype.UUID
	for _, r := range rows {
		if !files.Has(r.ContentHash) {
			gone = append(gone, r.ID)
		}
	}
	if len(gone) == 0 {
		return 0
	}
	if err := s.Q.ReleaseMissingAssets(ctx, gone); err != nil {
		s.log().Warn("enrich: could not release pictures whose files are gone", "missing", len(gone), "err", err)
		return 0
	}
	return len(gone)
}
