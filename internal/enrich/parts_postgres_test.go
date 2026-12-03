package enrich

import (
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

// audioPart is one part of an audiobook a scan catalogued as a book of its
// own: a work credited to author, and an edition holding one folder's file.
func (l *lib) audioPart(title string, author pgtype.UUID, part, of, seconds int) (work, edition pgtype.UUID) {
	l.t.Helper()
	work = l.One(`INSERT INTO works (title, sort_title) VALUES ($1, $1) RETURNING id`, title)
	edition = l.One(`INSERT INTO editions (library_id, format, part_index, part_count, runtime_seconds, edition_marker)
	                 VALUES ($1, 'audiobook', $2, $3, $4, 'Dramatized Adaptation') RETURNING id`, l.id, part, of, seconds)
	l.Exec(`INSERT INTO edition_works (edition_id, work_id) VALUES ($1, $2)`, edition, work)
	l.Exec(`INSERT INTO work_contributors (work_id, person_id, role) VALUES ($1, $2, 'author')`, work, author)
	l.filesFrom(edition, fmt.Sprintf("%s %d", title, part), 1)
	return work, edition
}

// princessOfMars is GraphicAudio's Barsoom in three separately catalogued parts,
// as a real folder names them.
func (l *lib) princessOfMars(parts ...int) (works, editions []pgtype.UUID) {
	l.t.Helper()
	burroughs := l.person("Edgar Rice Burroughs")
	for _, n := range parts {
		w, e := l.audioPart(fmt.Sprintf("1, part %d - A Princess of Mars", n), burroughs, n, 3, 100*n)
		works, editions = append(works, w), append(editions, e)
	}
	return works, editions
}

// An audiobook's parts are moved to a single book entry, without asking. Part 1
// is kept and the others follow it in order.
func TestAFullSetOfPartsBecomesOneBookPostgres(t *testing.T) {
	l := newLib(t)
	works, editions := l.princessOfMars(3, 1, 2) // shelved out of order
	part1, part2, part3 := editions[1], editions[2], editions[0]

	rep := l.adopt()
	if rep.PartsJoined != 1 || rep.Fragments != 0 {
		t.Fatalf("report %+v, want one book joined and no fragment left", rep)
	}
	if n := l.Count(`SELECT count(*) FROM editions WHERE id IN ($1, $2, $3)`, part1, part2, part3); n != 1 {
		t.Fatalf("%d of the three part editions remain, want one", n)
	}
	if n := l.Count(`SELECT count(*) FROM editions WHERE id = $1`, part1); n != 1 {
		t.Fatal("part 1 was not the edition kept")
	}
	// In order: part 1's file, then part 2's, then part 3's.
	got := l.text(`SELECT string_agg(media_files.current_path, '|' ORDER BY grouping_members.ordinal)
	               FROM book_groupings
	               JOIN grouping_members ON grouping_members.grouping_id = book_groupings.id
	               JOIN media_files ON media_files.id = grouping_members.media_file_id
	               WHERE book_groupings.edition_id = $1`, part1)
	order := strings.Split(got, "|")
	if len(order) != 3 || !strings.Contains(order[0], "part 1") || !strings.Contains(order[1], "part 2") ||
		!strings.Contains(order[2], "part 3") {
		t.Errorf("files play as %v, want parts 1, 2, 3", order)
	}
	// The departed parts' works fold into part 1's: one book entry.
	if n := l.Count(`SELECT count(*) FROM works WHERE id IN ($1, $2, $3)`, works[0], works[1], works[2]); n != 1 {
		t.Errorf("%d works remain for one book, want one", n)
	}
	if msgs := l.cards(works[1]); len(msgs) != 0 {
		t.Errorf("the joined book carries cards: %v", msgs)
	}
}

// The ebook shares part 2's work, as when the catalogue matched part 2 to the
// book the ebook holds. The joined audiobook joins that work, so the book is
// one book in both formats; part 1's emptied work goes.
func TestJoinedPartsStayOneBookWithTheirEbookPostgres(t *testing.T) {
	l := newLib(t)
	works, editions := l.princessOfMars(1, 2, 3)
	ebooks := l.One(`INSERT INTO libraries (name, format) VALUES ('Ebooks', 'ebook') RETURNING id`)
	ebook := l.One(`INSERT INTO editions (library_id, format) VALUES ($1, 'ebook') RETURNING id`, ebooks)
	l.Exec(`INSERT INTO edition_works (edition_id, work_id) VALUES ($1, $2)`, ebook, works[1])

	if rep := l.adopt(); rep.PartsJoined != 1 {
		t.Fatalf("report %+v, want the three parts joined", rep)
	}
	if n := l.Count(`SELECT count(*) FROM edition_works WHERE edition_id = $1 AND work_id = $2`, editions[0], works[1]); n != 1 {
		t.Error("the joined audiobook is not in the work its ebook holds")
	}
	if n := l.Count(`SELECT count(*) FROM works WHERE id IN ($1, $2)`, works[0], works[2]); n != 0 {
		t.Errorf("%d emptied part works remain, want none", n)
	}
}

// Falsifiers. A set missing a part is not joined — the missing part
// would arrive after the ones here and play in the wrong place — and asks
// nobody anything.
func TestAnIncompleteSetWaitsForItsPartsPostgres(t *testing.T) {
	l := newLib(t)
	works, editions := l.princessOfMars(1, 3)

	if rep := l.adopt(); rep.PartsJoined != 0 || rep.Fragments != 2 {
		t.Fatalf("report %+v, want nothing joined and both parts still parts", rep)
	}
	if n := l.Count(`SELECT count(*) FROM editions WHERE id IN ($1, $2)`, editions[0], editions[1]); n != 2 {
		t.Error("an incomplete set was joined")
	}
	for _, w := range works {
		if msgs := l.cards(w); len(msgs) != 0 {
			t.Errorf("a part whose set is not whole carries cards: %v", msgs)
		}
	}
}

// A person's correction on a part that would be removed stops the join, and
// the card says so — the one case a person is asked about.
func TestACorrectedPartStopsTheJoinAndSaysWhyPostgres(t *testing.T) {
	l := newLib(t)
	works, editions := l.princessOfMars(1, 2, 3)
	l.setBy(works[1], "title", "human", "", false)

	if rep := l.adopt(); rep.PartsJoined != 0 {
		t.Fatalf("report %+v: joined a set whose part 2 a person corrected", rep)
	}
	if n := l.Count(`SELECT count(*) FROM editions WHERE id IN ($1, $2, $3)`, editions[0], editions[1], editions[2]); n != 3 {
		t.Error("a part a person corrected was removed")
	}
	msgs := l.cards(works[0])
	if len(msgs) != 1 || !strings.Contains(msgs[0], "corrected part 2") {
		t.Errorf("cards = %v, want one saying part 2 was corrected", msgs)
	}

	// Dismissing the card is the answer: the next lookup does not ask again.
	l.Exec(`UPDATE metadata_alerts SET resolved_at = now(), resolution = 'dismissed'
	        WHERE entity_id = $1 AND kind = 'catalogue_held' AND resolved_at IS NULL`, editions[0])
	l.adopt()
	if msgs := l.cards(works[0]); len(msgs) != 0 {
		t.Errorf("a dismissed card was raised again: %v", msgs)
	}
}

// A set whose parts are named two ways is still one book, and a person saying
// which part a copy is does not stop the join. Here the catalogue has matched
// part 2 and given it the catalogue's title, and a person set its part by
// hand, while parts 1 and 3 still carry their folders' titles. All three sit
// at one place in one series, and that is what shows they are one book.
func TestPartsNamedTwoWaysJoinByTheirPlaceInASeriesPostgres(t *testing.T) {
	l := newLib(t)
	works, editions := l.princessOfMars(1, 2, 3)
	l.Exec(`UPDATE works SET title = 'Barsoom: A Princess of Mars', sort_title = 'barsoom a princess of mars'
	        WHERE id = $1`, works[1])
	l.Exec(`INSERT INTO field_provenance (entity_kind, entity_id, field_name, source_kind, locked)
	        VALUES ('edition', $1, 'naming', 'human', true)`, editions[1])
	barsoom := l.One(`INSERT INTO series (name, sort_name) VALUES ('Barsoom', 'barsoom') RETURNING id`)
	placeAll := func() {
		for _, w := range works {
			l.Exec(`INSERT INTO work_series (work_id, series_id, position) VALUES ($1, $2, '1')
			        ON CONFLICT DO NOTHING`, w, barsoom)
		}
	}

	// The falsifier first: without the series, the titles disagree and
	// nothing joins.
	if rep := l.adopt(); rep.PartsJoined != 0 {
		t.Fatalf("report %+v: joined parts sharing neither a title nor a series place", rep)
	}

	placeAll()
	if rep := l.adopt(); rep.PartsJoined != 1 {
		t.Fatalf("report %+v, want the three parts joined by their series place", rep)
	}
	if n := l.Count(`SELECT count(*) FROM editions WHERE id IN ($1, $2, $3)`,
		editions[0], editions[1], editions[2]); n != 1 {
		t.Errorf("%d of the three part editions remain, want one", n)
	}
}
