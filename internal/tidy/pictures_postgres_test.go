package tidy

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"testing"
	"time"

	"github.com/Fabled-Sword/librarian/internal/assets"
	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/db/dbtest"
)

// A picture nothing shows or offers goes, row and file. One that is a book's
// cover, an author's portrait, a provider's cover, one of a book's cover
// choices, or stored within the day stays.
func TestTheTidyRemovesOnlyPicturesNothingUsesPostgres(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.Pool(t, "TRUNCATE libraries, works, people, provider_covers, assets CASCADE")
	q := dbq.New(pool)
	f := dbtest.On(t, pool)
	one, exec := f.One, f.Exec
	store := assets.New(t.TempDir(), q, nil)

	shade := uint8(0)
	picture := func() dbq.Asset {
		t.Helper()
		shade++
		img := image.NewGray(image.Rect(0, 0, 1, 1))
		img.Set(0, 0, color.Gray{Y: shade})
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			t.Fatal(err)
		}
		a, err := store.Put(ctx, buf.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		return a
	}

	unused, fresh := picture(), picture()
	cover, portrait, provided, offered, facts := picture(), picture(), picture(), picture(), picture()
	exec(`UPDATE assets SET created_at = now() - interval '2 days' WHERE id <> $1`, fresh.ID)

	library := one(`INSERT INTO libraries (name, format) VALUES ('Books', 'ebook') RETURNING id`)
	edition := one(`INSERT INTO editions (library_id, format, cover_asset_id) VALUES ($1, 'ebook', $2) RETURNING id`,
		library, cover.ID)
	exec(`INSERT INTO people (name, sort_name, image_asset_id) VALUES ('Jules Verne', 'Verne, Jules', $1)`, portrait.ID)
	exec(`INSERT INTO provider_covers (provider_code, external_id, asset_id) VALUES ('hardcover', '1', $1)`, provided.ID)
	exec(`INSERT INTO field_candidates (entity_kind, entity_id, field_name, source_kind, value)
	      VALUES ('edition', $1, 'cover', 'filetag', $2)`, edition, db.UUIDString(offered.ID))
	work := one(`INSERT INTO works (title, sort_title) VALUES ('Around the World in Eighty Days', 'around the world in eighty days') RETURNING id`)
	exec(`INSERT INTO catalogue_facts (work_id, provider_code, cover_asset_id) VALUES ($1, 'hardcover', $2)`, work, facts.ID)

	p := &Poller{Q: q, Pictures: store}
	n, err := p.unusedPictures(ctx, time.Now().Add(-strayAge))
	if err != nil || n != 1 {
		t.Fatalf("removed %d pictures (%v), want only the unused one", n, err)
	}
	if f.Count(`SELECT count(*) FROM assets WHERE id = $1`, unused.ID) != 0 || store.Has(unused.ContentHash) {
		t.Error("the unused picture is still there")
	}
	for name, a := range map[string]dbq.Asset{
		"stored within the day": fresh, "a book's cover": cover, "an author's portrait": portrait,
		"a provider's cover": provided, "a book's cover choice": offered, "a catalogue record's cover": facts,
	} {
		if f.Count(`SELECT count(*) FROM assets WHERE id = $1`, a.ID) != 1 || !store.Has(a.ContentHash) {
			t.Errorf("%s was removed", name)
		}
	}
}
