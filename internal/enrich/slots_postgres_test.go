package enrich

import (
	"context"
	"slices"
	"testing"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/grouping"
	"github.com/Fabled-Sword/librarian/internal/providers"
)

// The series slots pass against a real database: a series' places come out
// of its authors' stored records, one per position, and only real books stand
// at them.

func TestASeriesSlotsAreThePlacesItsAuthorsRecordsListPostgres(t *testing.T) {
	l := newLib(t)
	author := l.person("Edgar Rice Burroughs")
	empire := l.shelfBook("A Princess of Mars", author, 0)
	series := l.One(`INSERT INTO series (name, sort_name) VALUES ('Barsoom', $1) RETURNING id`,
		grouping.NormalizeTitle("Barsoom"))
	l.Exec(`INSERT INTO work_series (work_id, series_id, position, position_sort) VALUES ($1, $2, '1', 1)`, empire, series)

	in := func(pos string) []providers.Series {
		return []providers.Series{{Name: "Barsoom", Position: pos, Provider: "hardcover"}}
	}
	for _, b := range []providers.CatalogueBook{
		{ID: "7677101", Title: "A Princess of Mars", Readers: 900, Series: in("1")},
		{ID: "7677102", Title: "The Gods of Mars", Readers: 700, Series: in("2"),
			CoverURL: "https://assets.hardcover.app/well.jpeg"},
		// A duplicate of book 2, and a less read record at book 3's place.
		{ID: "7677122", Title: "Gods of Mars", Readers: 40, CanonicalID: "7677102", Series: in("2")},
		{ID: "7677103", Title: "The Warlord of Mars", Readers: 600, Series: in("3")},
		{ID: "7677133", Title: "El señor de la guerra de Marte", Readers: 30, Series: in("3")},
		// Neither a box set, nor a part of a book, nor a record nobody reads
		// is a place in the series.
		{ID: "7677104", Title: "The Barsoom Trilogy", Readers: 300, Compilation: true, Series: in("4")},
		{ID: "7677105", Title: "The Warlord of Mars, Part 1", Readers: 20, Series: in("3.1")},
		{ID: "7677106", Title: "Barsoom 9", Readers: 0, Series: in("9")},
		{ID: "7677107", Title: "The Chessmen of Mars", Readers: 200, Series: in("0.5")},
		// Another series of the same author's, not on the shelf.
		{ID: "7677108", Title: "The Monster Men", Readers: 800,
			Series: []providers.Series{{Name: "The Monster Men", Position: "1", Provider: "hardcover"}}},
	} {
		l.stored(b, author)
	}

	svc := &Service{Pool: l.pool, Q: dbq.New(l.pool)}
	slots := func() []string {
		t.Helper()
		rep := svc.FillSeriesSlots(context.Background())
		if rep.Error != "" {
			t.Fatalf("slots: %s", rep.Error)
		}
		rows, err := l.pool.Query(context.Background(),
			`SELECT position || ' ' || title || ' ' || external_id || ' ' || cover_url FROM series_slots
			 WHERE series_id = $1 ORDER BY position_sort`, series)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			out = append(out, s)
		}
		return out
	}

	want := []string{
		"0.5 The Chessmen of Mars 7677107 ",
		"1 A Princess of Mars 7677101 ",
		"2 The Gods of Mars 7677102 https://assets.hardcover.app/well.jpeg",
		"3 The Warlord of Mars 7677103 ",
	}
	if got := slots(); !slices.Equal(got, want) {
		t.Fatalf("slots = %q, want %q", got, want)
	}
	// Written again, not added to.
	if got := slots(); !slices.Equal(got, want) {
		t.Errorf("a second pass gave %q, want %q", got, want)
	}
	if n := l.Count(`SELECT count(*) FROM series_slots`); n != len(want) {
		t.Errorf("%d slots in all, want %d: a series not on the shelf has none", n, len(want))
	}
	if n := l.bookless(); n != 0 {
		t.Errorf("%d works without files: a slot is never a work", n)
	}
}
