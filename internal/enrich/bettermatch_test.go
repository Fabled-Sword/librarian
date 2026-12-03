package enrich

import (
	"testing"

	"github.com/Fabled-Sword/librarian/internal/providers"
)

// The chooser on three real cases, and its falsifiers: a
// move is a match nobody confirms, so each rule that keeps it to the same book
// is shown refusing.

func waterlooRecord() recordQuestion {
	return recordQuestion{
		title: "Waterloo", authors: []string{"Erckmann-Chatrian"},
		current: providers.CatalogueBook{ID: "2780484", Title: "Waterloo", Readers: 2,
			Authors: []providers.Credit{{ID: "160994", Name: "Émile Erckmann"}, {ID: "250812", Name: "Alexandre Chatrian"}}},
		candidates: []providers.CatalogueBook{{ID: "434434", Title: "Waterloo", Readers: 3466,
			Authors: []providers.Credit{{ID: "85052", Name: "Erckmann-Chatrian"}}, Languages: []string{"en"}}},
	}
}

func TestTheBetterReadRecordOfTheSameBookIsChosen(t *testing.T) {
	cases := []struct {
		name string
		q    recordQuestion
		want string
	}{
		// The shelf files the pen name; the thin record names its writers.
		{"a pen name the shelf files", waterlooRecord(), "434434"},
		{"a subtitle on the shelf's title", recordQuestion{
			title: "The Gods of Mars: Book Two of Barsoom", authors: []string{"Edgar Rice Burroughs"},
			current: providers.CatalogueBook{ID: "2949643", Title: "The Gods of Mars: Book Two of Barsoom", Readers: 1,
				Authors: []providers.Credit{{ID: "204214", Name: "Edgar Rice Burroughs"}}},
			candidates: []providers.CatalogueBook{{ID: "427383", Title: "The Gods of Mars", Readers: 6879,
				Authors: []providers.Credit{{ID: "204214", Name: "Edgar Rice Burroughs"}}}},
		}, "427383"},
		// Hardcover files two people as one author here.
		{"a joint credit", recordQuestion{
			title: "The Wrong Box: A Comic Novel", authors: []string{"Lloyd Osbourne"},
			current: providers.CatalogueBook{ID: "5001", Title: "The Wrong Box: A Comic Novel",
				Readers: 1, Authors: []providers.Credit{{ID: "5002", Name: "Lloyd Osbourne"}}},
			candidates: []providers.CatalogueBook{{ID: "5003", Title: "The Wrong Box", Readers: 31,
				Authors: []providers.Credit{{ID: "5004", Name: "Robert Louis Stevenson and Lloyd Osbourne"}, {ID: "5005", Name: "Robert Louis Stevenson"}}}},
		}, "5003"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := betterRecord(c.q)
			if !ok || got.ID != c.want {
				t.Errorf("chose %q (%v), want %q", got.ID, ok, c.want)
			}
		})
	}
}

func TestTheMostReadOfSeveralIsChosen(t *testing.T) {
	q := waterlooRecord()
	q.candidates = append(q.candidates, providers.CatalogueBook{ID: "9", Title: "Waterloo", Readers: 40,
		Authors: []providers.Credit{{ID: "85052", Name: "Erckmann-Chatrian"}}})
	q.candidates[0], q.candidates[1] = q.candidates[1], q.candidates[0]
	if got, ok := betterRecord(q); !ok || got.ID != "434434" {
		t.Errorf("chose %q (%v), want the most read", got.ID, ok)
	}
}

func TestARecordNotPlainlyTheSameBookOrPlainlyBetterIsNotChosen(t *testing.T) {
	cases := map[string]func(q *recordQuestion){
		// The relaxed title rules see past a franchise prefix, which is not
		// enough for a move nobody confirms.
		"a decorated title": func(q *recordQuestion) {
			q.title, q.current.Title = "A Princess of Mars", "A Princess of Mars"
			q.candidates[0].Title = "Barsoom: A Princess of Mars"
		},
		"no author shared": func(q *recordQuestion) {
			q.authors = []string{"Talbot Mundy"}
		},
		"an omnibus": func(q *recordQuestion) { q.candidates[0].Compilation = true },
		"a part":     func(q *recordQuestion) { q.candidates[0].Partial = true },
		"a split":    func(q *recordQuestion) { q.candidates[0].Split = true },
		"another language": func(q *recordQuestion) {
			q.candidates[0].Languages = []string{"ja"}
		},
		"a duplicate Hardcover marks": func(q *recordQuestion) { q.candidates[0].CanonicalID = "1" },
		"not twice the readers": func(q *recordQuestion) {
			q.current.Readers, q.candidates[0].Readers = 100, 199
		},
		"too few more readers": func(q *recordQuestion) {
			q.current.Readers, q.candidates[0].Readers = 0, betterReadersGain-1
		},
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			q := waterlooRecord()
			change(&q)
			if got, ok := betterRecord(q); ok {
				t.Errorf("chose %q", got.ID)
			}
		})
	}
}

func TestAJointCreditIsComparedNameByName(t *testing.T) {
	got := creditNames("Robert Louis Stevenson and Lloyd Osbourne")
	if len(got) != 2 || got[0] != "Robert Louis Stevenson" || got[1] != "Lloyd Osbourne" {
		t.Errorf("creditNames = %q", got)
	}
	if got := creditNames("Erckmann-Chatrian"); len(got) != 1 || got[0] != "Erckmann-Chatrian" {
		t.Errorf("creditNames = %q", got)
	}
}
