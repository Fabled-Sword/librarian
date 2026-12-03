package enrich

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/providers"
)

// Author portraits, against a real database.
//
// The property worth protecting is not that a picture arrives — it is that
// NOTHING ELSE BREAKS WHEN ONE DOES NOT. A portrait is decoration on a
// bibliography that is already stored, and the provider field it comes from is
// one we are inferring, so every failure path here has to leave the author
// with their books.

// portraits is a stand-in for *assets.Store that needs no data directory.
//
// It writes a real assets row, because SetPersonImage points a foreign key at
// one — a fake returning an invented id would pass while the real thing failed
// on the constraint.
type portraits struct {
	l      *lib
	refuse error
	puts   int
}

func (p *portraits) Put(ctx context.Context, data []byte) (dbq.Asset, error) {
	p.puts++
	if p.refuse != nil {
		return dbq.Asset{}, p.refuse
	}
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	var id pgtype.UUID
	err := p.l.pool.QueryRow(ctx,
		`INSERT INTO assets (content_hash, media_type, byte_size) VALUES ($1, 'image/jpeg', $2)
		 ON CONFLICT (content_hash) DO UPDATE SET media_type = EXCLUDED.media_type
		 RETURNING id`, hash, len(data)).Scan(&id)
	if err != nil {
		return dbq.Asset{}, err
	}
	return dbq.Asset{ID: id, ContentHash: hash}, nil
}

// authorWithBooks is the smallest fixture the bibliography pass will accept:
// a person with one book on the shelf, and that book in their bibliography,
// so the name the pass finds them by is confirmed as them.
func (l *lib) authorWithBooks(t *testing.T, name string) (pgtype.UUID, *catalogue) {
	t.Helper()
	person := l.person(name)
	l.shelfBook("A Book", person, 0)
	src := &catalogue{
		authors:   map[string]providers.Author{name: {Provider: "hardcover", ID: "77", Name: name}},
		books:     map[string][]providers.CatalogueBook{"77": {record(providers.CatalogueBook{ID: "9001", Title: "A Book", Readers: 900})}},
		portraits: map[string][]byte{},
	}
	return person, src
}

func (l *lib) portraitOf(t *testing.T, person pgtype.UUID) (pgtype.UUID, bool) {
	t.Helper()
	var id pgtype.UUID
	if err := l.pool.QueryRow(context.Background(),
		`SELECT image_asset_id FROM people WHERE id = $1`, person).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id, id.Valid
}

func TestAPortraitIsStoredAndPointedAtPostgres(t *testing.T) {
	l := newLib(t)
	person, src := l.authorWithBooks(t, "Jules Verne")
	src.portraits["77"] = []byte("jpeg-bytes")
	store := &portraits{l: l}

	svc := &Service{Pool: l.pool, Q: dbq.New(l.pool), Catalogue: src, Portraits: store}
	rep := svc.FillCatalogue(context.Background())

	if rep.Matched != 1 {
		t.Fatalf("matched = %d, want 1 (%s)", rep.Matched, rep.Error)
	}
	if rep.Portraits != 1 {
		t.Errorf("portraits = %d, want 1", rep.Portraits)
	}
	if _, ok := l.portraitOf(t, person); !ok {
		t.Error("the author is not pointed at a portrait")
	}

	// A SECOND RUN MUST NOT RE-FETCH. ListAuthorsDue reports needs_portrait
	// from image_asset_id, so an author who has one is never asked again —
	// otherwise every refresh would re-download every face in the catalogue.
	l.Exec(`UPDATE people SET bibliography_checked_at = NULL WHERE id = $1`, person)
	before := store.puts
	if rep2 := svc.FillCatalogue(context.Background()); rep2.Portraits != 0 {
		t.Errorf("a second run stored %d portraits, want 0", rep2.Portraits)
	}
	if store.puts != before {
		t.Errorf("a second run fetched the portrait again (%d puts, was %d)", store.puts, before)
	}
}

func TestAnAuthorKeepsTheirBooksWhenThePortraitFailsPostgres(t *testing.T) {
	// Four ways a portrait can come to nothing. In every one the bibliography
	// is still stored, because that is the whole point of fetching the picture
	// last and in its own request.
	for _, c := range []struct {
		name  string
		setup func(src *catalogue, store *portraits)
	}{
		{"the provider has no picture for them", func(src *catalogue, _ *portraits) {
			// portraits map left empty: the common case, and not a failure.
		}},
		{"the provider could not be asked", func(src *catalogue, _ *portraits) {
			src.portraitErr = errors.New("unreachable")
		}},
		{"the field we asked for does not exist", func(src *catalogue, _ *portraits) {
			// What a wrong guess about Hardcover's column looks like from
			// here: the query is rejected, and ONLY the portrait suffers.
			src.portraitErr = errors.New(`graphql: field "cached_image" not found`)
		}},
		{"the bytes are not an image", func(src *catalogue, store *portraits) {
			src.portraits["77"] = []byte("<html>not a jpeg</html>")
			store.refuse = errors.New("unknown image format")
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			l := newLib(t)
			person, src := l.authorWithBooks(t, "Jules Verne")
			store := &portraits{l: l}
			c.setup(src, store)

			svc := &Service{Pool: l.pool, Q: dbq.New(l.pool), Catalogue: src, Portraits: store}
			rep := svc.FillCatalogue(context.Background())

			if rep.Matched != 1 {
				t.Errorf("matched = %d, want 1 — a portrait failure cost the author their bibliography (%s)",
					rep.Matched, rep.Error)
			}
			if rep.Error != "" {
				t.Errorf("a portrait failure became a run error: %s", rep.Error)
			}
			if rep.Portraits != 0 {
				t.Errorf("portraits = %d, want 0", rep.Portraits)
			}
			if _, ok := l.portraitOf(t, person); ok {
				t.Error("the author points at a portrait that was never stored")
			}
		})
	}
}

func TestNoPortraitStoreMeansNoPortraitsAndNoComplaintPostgres(t *testing.T) {
	// An instance whose data directory is unwritable has no asset store, and
	// must still build its catalogue — the posture internal/api already takes.
	l := newLib(t)
	person, src := l.authorWithBooks(t, "Jules Verne")
	src.portraits["77"] = []byte("jpeg-bytes")

	svc := &Service{Pool: l.pool, Q: dbq.New(l.pool), Catalogue: src} // Portraits nil
	rep := svc.FillCatalogue(context.Background())

	if rep.Matched != 1 || rep.Error != "" {
		t.Fatalf("matched = %d, err = %q, want 1 and none", rep.Matched, rep.Error)
	}
	if rep.Portraits != 0 {
		t.Errorf("portraits = %d with no store, want 0", rep.Portraits)
	}
	if _, ok := l.portraitOf(t, person); ok {
		t.Error("a portrait was pointed at with no store to hold it")
	}
}

func TestAPortraitSomebodySetByHandIsNotReplacedPostgres(t *testing.T) {
	l := newLib(t)
	person, src := l.authorWithBooks(t, "Jules Verne")
	src.portraits["77"] = []byte("provider-bytes")
	store := &portraits{l: l}

	// A picture already on the person, as a hand-set one would be.
	mine, err := store.Put(context.Background(), []byte("the-one-i-chose"))
	if err != nil {
		t.Fatal(err)
	}
	l.Exec(`UPDATE people SET image_asset_id = $2 WHERE id = $1`, person, mine.ID)

	svc := &Service{Pool: l.pool, Q: dbq.New(l.pool), Catalogue: src, Portraits: store}
	svc.FillCatalogue(context.Background())

	// SetPersonImage is guarded on the column being NULL, so the pass claims
	// an empty slot and never overwrites an answer. Clearing the column is how
	// you ask for a fresh one.
	got, ok := l.portraitOf(t, person)
	if !ok || got != mine.ID {
		t.Error("the provider replaced a portrait that was already set")
	}
}

// pictureFiles is portraits with a data folder that has lost some files.
type pictureFiles struct {
	portraits
	gone map[string]bool
}

func (p *pictureFiles) Has(hash string) bool { return !p.gone[hash] }

// A picture whose file left the data folder is let go of wherever a pass will
// fetch it again, and a picture still on disk is left exactly where it is.
func TestPicturesWhoseFilesAreGoneAreFetchedAgainPostgres(t *testing.T) {
	l := newLib(t)
	ctx := context.Background()
	store := &pictureFiles{portraits: portraits{l: l}, gone: map[string]bool{}}
	lost, err := store.Put(ctx, []byte("a lost jacket"))
	if err != nil {
		t.Fatal(err)
	}
	kept, err := store.Put(ctx, []byte("a jacket still on disk"))
	if err != nil {
		t.Fatal(err)
	}
	store.gone[lost.ContentHash] = true

	author := l.person("An Author")
	other := l.person("Another Author")
	l.Exec(`UPDATE people SET image_asset_id = $1 WHERE id = $2`, lost.ID, author)
	l.Exec(`UPDATE people SET image_asset_id = $1 WHERE id = $2`, kept.ID, other)
	work := l.shelfBook("A Book", author, 0)
	l.Exec(`INSERT INTO catalogue_facts (work_id, provider_code, cover_url, cover_asset_id, cover_checked_at)
	        VALUES ($1, 'hardcover', 'https://covers.example.com/1.jpg', $2, now())`, work, lost.ID)
	l.Exec(`INSERT INTO provider_covers (provider_code, external_id, cover_url, asset_id)
	        VALUES ('hardcover', 'gone-1', 'https://covers.example.com/1.jpg', $1),
	               ('hardcover', 'gone-2', 'https://covers.example.com/2.jpg', $2)`, lost.ID, kept.ID)

	svc := &Service{Pool: l.pool, Q: dbq.New(l.pool), Portraits: store}
	if n := svc.RecoverMissingPictures(ctx); n != 1 {
		t.Fatalf("missing = %d, want 1", n)
	}

	if _, has := l.portraitOf(t, author); has {
		t.Error("the author whose portrait file is gone still points at it, so no pass asks for a new one")
	}
	if got, has := l.portraitOf(t, other); !has || got != kept.ID {
		t.Error("an author whose portrait is still on disk lost it")
	}
	var asset pgtype.UUID
	var checked pgtype.Timestamptz
	if err := l.pool.QueryRow(ctx, `SELECT cover_asset_id, cover_checked_at FROM catalogue_facts WHERE work_id = $1`,
		work).Scan(&asset, &checked); err != nil {
		t.Fatal(err)
	}
	if asset.Valid || checked.Valid {
		t.Error("the catalogue record still holds a cover whose file is gone, or reads as recently tried")
	}
	var ids []string
	rows, err := l.pool.Query(ctx,
		`SELECT external_id FROM provider_covers WHERE external_id LIKE 'gone-%' ORDER BY external_id`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if len(ids) != 1 || ids[0] != "gone-2" {
		t.Errorf("provider covers left = %v, want only the one still on disk", ids)
	}
}
