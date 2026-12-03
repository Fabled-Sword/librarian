package enrich

import (
	"context"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/providers"
)

// A matched ebook takes the catalogue's cover, against a real
// database: the ranking that keeps a rescan from putting the file's picture
// back is SQL, and so is every book the pass must leave alone.

// images answers a fetch from a table keyed by url, and counts what it was asked.
type images struct {
	byURL map[string][]byte
	asked []string
	// held answers every fetch as a provider hold does after a 429.
	held bool
}

func (i *images) FetchImage(_ context.Context, url string) ([]byte, error) {
	i.asked = append(i.asked, url)
	if i.held {
		return nil, fmt.Errorf("%w: hardcover asked to be left alone (HTTP 429)", providers.ErrUnreachable)
	}
	return i.byURL[url], nil
}

const jacketURL = "https://assets.hardcover.app/a-study-in-scarlet.jpg"

// wearing gives an edition a cover its files offered, as a scan chooses one.
func (l *lib) wearing(edition pgtype.UUID, picture string) pgtype.UUID {
	l.t.Helper()
	a, err := (&portraits{l: l}).Put(context.Background(), []byte(picture))
	if err != nil {
		l.t.Fatal(err)
	}
	l.Exec(`UPDATE editions SET cover_asset_id = $2 WHERE id = $1`, edition, a.ID)
	l.Exec(`INSERT INTO field_provenance (entity_kind, entity_id, field_name, source_kind, source_ref)
	        VALUES ('edition', $1, 'cover', 'filetag', 'cover.jpg')`, edition)
	return a.ID
}

// recordFor says the edition's book has taken its Hardcover record, naming a cover.
func (l *lib) recordFor(edition pgtype.UUID, url string) pgtype.UUID {
	l.t.Helper()
	work := l.One(`SELECT work_id FROM edition_works WHERE edition_id = $1`, edition)
	l.Exec(`INSERT INTO catalogue_facts (work_id, provider_code, cover_url, applied_at)
	        VALUES ($1, 'hardcover', $2, now())`, work, url)
	return work
}

func (l *lib) coverOf(edition pgtype.UUID) pgtype.UUID {
	l.t.Helper()
	var id pgtype.UUID
	if err := l.pool.QueryRow(context.Background(),
		`SELECT cover_asset_id FROM editions WHERE id = $1`, edition).Scan(&id); err != nil {
		l.t.Fatal(err)
	}
	return id
}

func (l *lib) coverService(img *images) *Service {
	s := &Service{Pool: l.pool, Q: dbq.New(l.pool), Portraits: &portraits{l: l}}
	if img != nil {
		s.Images = img
	}
	return s
}

// withImages gives the service a fetcher of another shape than images.
func (s *Service) withImages(img Images) *Service {
	s.Images = img
	return s
}

// The Lost Special: an English book wearing the Russian jacket its file carried. It
// takes Hardcover's, says so, keeps the file's picture on offer — and a rescan
// choosing from the files again is refused.
func TestAMatchedEbookTakesTheCatalogueCoverPostgres(t *testing.T) {
	l := newLib(t)
	ed := l.copyOf("The Lost Special", l.person("Arthur Conan Doyle"), "ebook")
	russian := l.wearing(ed, "russian jacket")
	work := l.recordFor(ed, jacketURL)
	img := &images{byURL: map[string][]byte{jacketURL: []byte("english jacket")}}

	rep := l.coverService(img).CatalogueCovers(context.Background())

	if rep.Considered != 1 || rep.Covered != 1 || rep.Error != "" {
		t.Fatalf("report = %+v, want the one book covered", rep)
	}
	english := l.coverOf(ed)
	if english == russian || !english.Valid {
		t.Fatal("the book still wears the picture from its file")
	}
	if n := l.Count(`SELECT count(*) FROM catalogue_facts WHERE work_id = $1 AND cover_asset_id = $2`, work, english); n != 1 {
		t.Error("the fetched picture was not remembered on the record, so the book page would fetch it again")
	}
	if n := l.Count(`SELECT count(*) FROM field_provenance WHERE entity_kind = 'edition' AND entity_id = $1
	                 AND field_name = 'cover' AND source_kind = 'provider' AND source_ref = 'hardcover' AND NOT locked`, ed); n != 1 {
		t.Error("the cover is not stamped as Hardcover's")
	}
	if n := l.Count(`SELECT count(*) FROM field_candidates WHERE entity_id = $1 AND field_name = 'cover'
	                 AND source_ref = $2 AND value = $3`, ed, CatalogueCoverSource, db.UUIDString(english)); n != 1 {
		t.Error("the catalogue's cover is not filed among the book's choices")
	}

	// The rescan: ingest choosing the file's picture again goes through this.
	n, err := dbq.New(l.pool).SetEditionCoverIfUnlocked(context.Background(), dbq.SetEditionCoverIfUnlockedParams{
		EditionID: ed, AssetID: russian,
	})
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 || l.coverOf(ed) != english {
		t.Error("a rescan put the file's picture back over the catalogue's cover")
	}

	// Converged: a second pass has nothing to do and fetches nothing.
	again := l.coverService(img).CatalogueCovers(context.Background())
	if again.Considered != 0 || len(img.asked) != 1 {
		t.Errorf("second pass = %+v after %d fetches, want nothing considered and the one fetch", again, len(img.asked))
	}
}

// THE BOOKS IT MUST LEAVE ALONE (a falsifier). "Put the catalogue's
// cover on every book" passes the test above; each of these would show it.
func TestTheCatalogueCoverLeavesAloneWhatIsNotItsToChangePostgres(t *testing.T) {
	l := newLib(t)
	author := l.person("Arthur Conan Doyle")

	// A cover a person chose.
	chosen := l.copyOf("The Return of Sherlock Holmes", author, "ebook")
	chosenCover := l.wearing(chosen, "the one they picked")
	l.Exec(`UPDATE field_provenance SET source_kind = 'human', source_ref = NULL, locked = true
	        WHERE entity_id = $1 AND field_name = 'cover'`, chosen)
	l.recordFor(chosen, "https://assets.hardcover.app/the-return-of-sherlock-holmes.jpg")

	// An audiobook: its square art is the right shape, the jacket is not.
	audio := l.copyOf("The White Company", author, "audiobook")
	audioCover := l.wearing(audio, "square art")
	l.recordFor(audio, "https://assets.hardcover.app/white-night.jpg")

	// A book the catalogue has not matched: its facts were never applied.
	unmatched := l.copyOf("The Memoirs of Sherlock Holmes", author, "ebook")
	unmatchedCover := l.wearing(unmatched, "its own jacket")
	work := l.recordFor(unmatched, "https://assets.hardcover.app/the-memoirs-of-sherlock-holmes.jpg")
	l.Exec(`UPDATE catalogue_facts SET applied_at = NULL WHERE work_id = $1`, work)

	// An omnibus: its cover is not any one novel's.
	omnibus := l.copyOf("Round the Red Lamp", author, "ebook")
	omnibusCover := l.wearing(omnibus, "the collection's jacket")
	l.recordFor(omnibus, "https://assets.hardcover.app/round-the-red-lamp.jpg")
	other := l.One(`INSERT INTO works (title, sort_title) VALUES ('Restoration of Faith', 'restoration of faith') RETURNING id`)
	l.Exec(`INSERT INTO edition_works (edition_id, work_id, ordinal) VALUES ($1, $2, 1)`, omnibus, other)

	img := &images{byURL: map[string][]byte{}}
	rep := l.coverService(img).CatalogueCovers(context.Background())

	if rep.Considered != 0 || len(img.asked) != 0 {
		t.Errorf("report = %+v, fetched %v; want nothing considered and nothing fetched", rep, img.asked)
	}
	for name, c := range map[string]struct{ ed, want pgtype.UUID }{
		"the chosen cover":   {chosen, chosenCover},
		"the audiobook":      {audio, audioCover},
		"the unmatched book": {unmatched, unmatchedCover},
		"the omnibus":        {omnibus, omnibusCover},
	} {
		if l.coverOf(c.ed) != c.want {
			t.Errorf("%s lost its cover", name)
		}
	}
}

// A picture that would not come is not asked for again on the next pass.
func TestACatalogueCoverThatWouldNotComeWaitsPostgres(t *testing.T) {
	l := newLib(t)
	ed := l.copyOf("The Lost Special", l.person("Arthur Conan Doyle"), "ebook")
	mine := l.wearing(ed, "russian jacket")
	l.recordFor(ed, jacketURL)
	img := &images{byURL: map[string][]byte{}} // the host answers with nothing

	rep := l.coverService(img).CatalogueCovers(context.Background())
	if rep.Unfetched != 1 || rep.Covered != 0 || l.coverOf(ed) != mine {
		t.Fatalf("report = %+v; want it unfetched and the book's own cover kept", rep)
	}
	if again := l.coverService(img).CatalogueCovers(context.Background()); again.Considered != 0 || len(img.asked) != 1 {
		t.Errorf("second pass = %+v after %d fetches, want the record left to wait", again, len(img.asked))
	}
}

// A HOST THAT IS HOLDING US OFF is not a picture that failed: Hardcover can
// hold every call for an hour after a 429, and a pass must not mark each
// record as a failed fetch. The pass stops after a
// few, and every book is fetched by the next pass once the host answers.
func TestACoverPassStopsOnAHeldHostAndForgetsNothingPostgres(t *testing.T) {
	l := newLib(t)
	author := l.person("Arthur Conan Doyle")
	titles := []string{"A Study in Scarlet", "The Sign of the Four", "The Hound of the Baskervilles", "The White Company", "The Mystery of Cloomber", "The Parasite", "The Lost Special"}
	byURL := map[string][]byte{}
	var eds []pgtype.UUID
	for _, title := range titles {
		ed := l.copyOf(title, author, "ebook")
		l.wearing(ed, "russian "+title)
		url := "https://assets.hardcover.app/" + title + ".jpg"
		l.recordFor(ed, url)
		byURL[url] = []byte("english " + title)
		eds = append(eds, ed)
	}

	img := &images{byURL: byURL, held: true}
	rep := l.coverService(img).CatalogueCovers(context.Background())
	if !rep.Stopped || len(img.asked) != giveUpAfter || rep.Covered != 0 {
		t.Fatalf("report = %+v after %d fetches; want the pass stopped after %d", rep, len(img.asked), giveUpAfter)
	}

	img.held = false
	if again := l.coverService(img).CatalogueCovers(context.Background()); again.Covered != len(titles) {
		t.Errorf("once the host answered, the pass covered %d of %d: %+v", again.Covered, len(titles), again)
	}
}

// idImages is images that can also name a Hardcover book's cover by its id, as
// *providers.Client can.
type idImages struct {
	*images
	byID  map[int]string
	named []int
}

func (f *idImages) HardcoverBookCoverURL(_ context.Context, id int) (string, error) {
	f.named = append(f.named, id)
	return f.byID[id], nil
}

// The Hunting of the Snark: its record was written with no cover url, so the pass never
// saw it, while the book page's picker found Hardcover's jacket by the book's
// Hardcover id and offered it, unchosen. The pass looks where the picker does:
// the jacket already fetched under that id, else Hardcover asked by id.
func TestAMatchedEbookWhoseRecordNamesNoCoverTakesHardcoversByIdPostgres(t *testing.T) {
	l := newLib(t)
	author := l.person("Lewis Carroll")
	// provider_covers outlives a test's truncate, so its rows here are cleared.
	l.Exec(`DELETE FROM provider_covers WHERE provider_code = 'hardcover' AND external_id IN ('86100001', '86100002')`)

	// Fetched before, by the picker: taken without asking anybody.
	harmless := l.copyOf("The Hunting of the Snark", author, "ebook")
	l.wearing(harmless, "russian jacket")
	work := l.recordFor(harmless, "")
	l.Exec(`INSERT INTO work_identifiers (work_id, scheme, value) VALUES ($1, 'hardcover', '86100001')`, work)
	held, err := (&portraits{l: l}).Put(context.Background(), []byte("english jacket"))
	if err != nil {
		t.Fatal(err)
	}
	l.Exec(`INSERT INTO provider_covers (provider_code, external_id, cover_url, asset_id, checked_at)
	        VALUES ('hardcover', '86100001', 'https://assets.hardcover.app/the-hunting-of-the-snark.jpg', $1, now())`, held.ID)

	// Never fetched: Hardcover is asked for the url by id, then the picture.
	fish := l.copyOf("Feeding the Mind, and Other Essays", author, "ebook")
	l.wearing(fish, "russian jacket two")
	work = l.recordFor(fish, "")
	l.Exec(`INSERT INTO work_identifiers (work_id, scheme, value) VALUES ($1, 'hardcover', '86100002')`, work)
	fishURL := "https://assets.hardcover.app/fish.jpg"

	// Nothing to look up by: no url and no Hardcover id. Left alone, unasked.
	bare := l.copyOf("Phantasmagoria", author, "ebook")
	bareCover := l.wearing(bare, "its own jacket")
	l.recordFor(bare, "")

	img := &idImages{
		images: &images{byURL: map[string][]byte{fishURL: []byte("english fish")}},
		byID:   map[int]string{86100002: fishURL},
	}
	rep := l.coverService(nil).withImages(img).CatalogueCovers(context.Background())

	if rep.Covered != 2 || rep.Error != "" {
		t.Fatalf("report = %+v, want both books with a Hardcover id covered", rep)
	}
	if l.coverOf(harmless) != held.ID {
		t.Error("The Hunting of the Snark does not wear the jacket already fetched under its Hardcover id")
	}
	if fishCover := l.coverOf(fish); !fishCover.Valid ||
		l.Count(`SELECT count(*) FROM provider_covers WHERE external_id = '86100002' AND asset_id = $1`, fishCover) != 1 {
		t.Error("the jacket asked for by id was not put on the book and remembered under that id")
	}
	if l.coverOf(bare) != bareCover {
		t.Error("a book with nothing to look its cover up by lost its own")
	}
	if len(img.named) != 1 || img.named[0] != 86100002 || len(img.asked) != 1 {
		t.Errorf("asked hardcover for %v and fetched %v; want only the unfetched book asked, once", img.named, img.asked)
	}

	// Converged: nothing left to do, nothing asked.
	again := l.coverService(nil).withImages(img).CatalogueCovers(context.Background())
	if again.Considered != 0 || len(img.named) != 1 {
		t.Errorf("second pass = %+v after %d lookups, want nothing considered", again, len(img.named))
	}
}
