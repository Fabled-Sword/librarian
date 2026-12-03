package enrich

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/providers"
)

// Adoption against a real database. Its falsifiers live here: two different
// books are never made one edition, a book nothing matches keeps its place, a
// locked field survives the record being written, and no book without files is
// made on the way.

func (l *lib) adopt() AdoptionReport {
	l.t.Helper()
	svc := &Service{Pool: l.pool, Q: dbq.New(l.pool)}
	rep := svc.AdoptCatalogue(context.Background())
	if rep.Error != "" {
		l.t.Fatalf("adoption: %s", rep.Error)
	}
	return rep
}

func (l *lib) person(name string) pgtype.UUID {
	l.t.Helper()
	return l.One(`INSERT INTO people (name, sort_name) VALUES ($1, lower($1)) RETURNING id`, name)
}

// shelfBook is a book a scan catalogued: a work credited to author, with one
// edition holding one folder's files. part is the edition's part_index, 0 for a
// whole book; a part claims to be one of `of` parts.
func (l *lib) shelfBook(title string, author pgtype.UUID, part int, of ...int) pgtype.UUID {
	l.t.Helper()
	count := 0
	if part > 0 {
		count = 3
		if len(of) > 0 {
			count = of[0]
		}
	}
	w := l.One(`INSERT INTO works (title, sort_title) VALUES ($1, $1) RETURNING id`, title)
	ed := l.One(`INSERT INTO editions (library_id, format, part_index, part_count) VALUES ($1, 'ebook', NULLIF($2, 0), NULLIF($3, 0)) RETURNING id`,
		l.id, part, count)
	l.Exec(`INSERT INTO edition_works (edition_id, work_id) VALUES ($1, $2)`, ed, w)
	l.Exec(`INSERT INTO work_contributors (work_id, person_id, role) VALUES ($1, $2, 'author')`, w, author)
	l.filesFrom(ed, title, 1)
	return w
}

// filesFrom gives an edition's grouping one file from each of `folders`
// directories, which is what edition_holds_whole_book measures: a book
// whose parts have been joined holds files from as many folders as it has
// parts.
func (l *lib) filesFrom(edition pgtype.UUID, name string, folders int) {
	l.t.Helper()
	if l.root.Valid == false {
		l.root = l.One(`INSERT INTO root_folders (library_id, path)
		                VALUES ($1, '/books-' || gen_random_uuid()) RETURNING id`, l.id)
	}
	g := l.One(`INSERT INTO book_groupings (edition_id, status, signals, decided_by)
	            VALUES ($1, 'confirmed', '{}'::jsonb, 'auto')
	            ON CONFLICT (edition_id) DO UPDATE SET status = 'confirmed' RETURNING id`, edition)
	n := l.Count(`SELECT count(*)::int FROM grouping_members WHERE grouping_id = $1`, g)
	for i := 0; i < folders; i++ {
		f := l.One(`INSERT INTO media_files (content_hash, current_path, root_folder_id, size_bytes)
		            VALUES ($1, $2, $3, 1) RETURNING id`,
			fmt.Sprintf("%s-%d-%x", name, i, edition.Bytes[:4]),
			fmt.Sprintf("/books/%s (%d of n)/%s.epub", name, i+1, name), l.root)
		l.Exec(`INSERT INTO grouping_members (grouping_id, media_file_id, ordinal) VALUES ($1, $2, $3)`, g, f, n+i)
	}
}

// cards reads the open catalogue cards on a book, which is how a held book says
// so.
func (l *lib) cards(work pgtype.UUID) []string {
	l.t.Helper()
	rows, err := l.pool.Query(context.Background(),
		`SELECT metadata_alerts.detail->>'message' FROM metadata_alerts
		 JOIN edition_works ON edition_works.edition_id = metadata_alerts.entity_id
		 WHERE edition_works.work_id = $1 AND metadata_alerts.kind = 'catalogue_held'
		   AND metadata_alerts.resolved_at IS NULL`, work)
	if err != nil {
		l.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var msg string
		if err := rows.Scan(&msg); err != nil {
			l.t.Fatal(err)
		}
		out = append(out, msg)
	}
	return out
}

// stored is a book the bibliography pass stored for author: its record, and
// the bibliography row a shelf book is matched against. No work: a book is on
// the shelf only because its files are.
func (l *lib) stored(b providers.CatalogueBook, author pgtype.UUID) {
	l.t.Helper()
	b = record(b)
	ids := make([]string, 0, len(b.Identifiers))
	for _, id := range b.Identifiers {
		ids = append(ids, id.Value)
	}
	l.Exec(`INSERT INTO provider_records (provider_code, kind, external_id, payload) VALUES ('hardcover', 'book', $1, $2)
	        ON CONFLICT DO NOTHING`, b.ID, b.Record)
	l.Exec(`INSERT INTO bibliography_books (provider_code, external_id, person_id, title, readers, identifiers)
	        VALUES ('hardcover', $1, $2, $3, $4, $5)`, b.ID, author, b.Title, b.Readers, ids)
}

// bookless counts works with no edition: books without files, which nothing
// may make.
func (l *lib) bookless() int {
	l.t.Helper()
	return l.Count(`SELECT count(*) FROM works
	                WHERE NOT EXISTS (SELECT 1 FROM edition_works WHERE edition_works.work_id = works.id)`)
}

func (l *lib) text(sql string, args ...any) string {
	l.t.Helper()
	var s *string
	if err := l.pool.QueryRow(context.Background(), sql, args...).Scan(&s); err != nil {
		l.t.Fatalf("%s: %v", sql, err)
	}
	if s == nil {
		return ""
	}
	return *s
}

// The case the whole step is for: a scan catalogues a book after its author's
// bibliography was stored. The shelf book takes the record — by an ISBN only a
// duplicate record listed — and Hardcover's details replace the folder's. At no
// point is a book without files made.
func TestAShelfBookTakesItsRecordPostgres(t *testing.T) {
	l := newLib(t)
	linked := l.work("Five Weeks in a Balloon", "Jules Verne", "9780000000248")
	if rep := l.runCatalogue(wells()); rep.Error != "" || rep.Linked != 1 {
		t.Fatalf("bibliography: %+v", rep)
	}
	if n := l.bookless(); n != 0 {
		t.Fatalf("the bibliography pass made %d books without files", n)
	}

	// The scan: the folder's title, the audiobook's ISBN.
	shelf := l.work("Journey to the Center of the Earth (Voyages Extraordinaires 2)", "Verne, Jules", "9780000000286")
	works := l.Count(`SELECT count(*) FROM works`)

	rep := l.adopt()
	if rep.Considered != 1 || rep.Adopted != 1 || rep.Joined != 0 || rep.Held != 0 {
		t.Errorf("report %+v, want the one scanned book adopted", rep)
	}
	// Both the book the bibliography pass only linked and the one just adopted.
	if rep.Applied != 2 {
		t.Errorf("applied %d records, want 2", rep.Applied)
	}

	if n := l.Count(`SELECT count(*) FROM work_identifiers WHERE work_id = $1 AND scheme = 'hardcover' AND value = '2'`, shelf); n != 1 {
		t.Error("the shelf book does not hold the record")
	}
	if n := l.Count(`SELECT count(*) FROM works`); n != works {
		t.Errorf("%d works, want %d: adopting a record makes and removes nothing", n, works)
	}
	if n := l.bookless(); n != 0 {
		t.Errorf("adoption made %d books without files", n)
	}
	if got := l.text(`SELECT title FROM works WHERE id = $1`, shelf); got != "Journey to the Center of the Earth" {
		t.Errorf("title = %q, want Hardcover's", got)
	}
	if got := l.text(`SELECT description FROM works WHERE id = $1`, shelf); got != "A voyages extraordinaires." {
		t.Errorf("description = %q, want Hardcover's as plain text", got)
	}
	if n := l.Count(`SELECT count(*) FROM work_series JOIN series ON series.id = work_series.series_id
	                 WHERE work_series.work_id = $1 AND series.name = 'Voyages Extraordinaires' AND work_series.position = '2'`, shelf); n != 1 {
		t.Error("the shelf book is not in Hardcover's series")
	}
	if n := l.Count(`SELECT count(*) FROM work_contributors WHERE work_id = $1 AND role = 'author'`, shelf); n != 2 {
		t.Errorf("%d authors, want Hardcover's two", n)
	}
	// And the book the bibliography pass only linked is written now.
	if n := l.Count(`SELECT count(*) FROM work_series WHERE work_id = $1`, linked); n != 1 {
		t.Error("the linked shelf book was not given its record's series")
	}
	if n := l.Count(`SELECT count(*) FROM catalogue_facts WHERE applied_at IS NULL`); n != 0 {
		t.Errorf("%d records left unapplied", n)
	}

	// Idempotent: nothing to adopt and nothing to write the second time.
	if again := l.adopt(); again.Considered != 0 || again.Adopted != 0 || again.Applied != 0 {
		t.Errorf("second run: %+v", again)
	}
}

func TestAdoptionByTitleAndItsFalsifiersPostgres(t *testing.T) {
	l := newLib(t)
	burroughs := l.person("Edgar Rice Burroughs")
	credit := []providers.Credit{{ID: "204214", Name: "Edgar Rice Burroughs"}}
	book := func(id, title string, readers int, description string) providers.CatalogueBook {
		return providers.CatalogueBook{ID: id, Title: title, Readers: readers, Authors: credit, Description: description}
	}
	l.Exec(`INSERT INTO person_identifiers (person_id, scheme, value) VALUES ($1, 'hardcover', '204214')`, burroughs)

	l.stored(book("10", "The Monster Men", 50000, "A city of gods."), burroughs)
	l.stored(book("20", "A Princess of Mars", 90000, "Ash falls."), burroughs)
	l.stored(book("30", "Barsoom: A Princess of Mars", 400, ""), burroughs)
	l.stored(book("40", "The Outlaw of Torn", 40000, "Colour is magic."), burroughs)
	l.stored(book("50", "The Land That Time Forgot", 30000, "A girl and a starship."), burroughs)
	// The Land That Time Forgot is already on the shelf and already linked.
	theLandThatTimeForgot := l.shelfBook("The Land That Time Forgot", burroughs, 0)
	l.Exec(`INSERT INTO work_identifiers (work_id, scheme, value) VALUES ($1, 'hardcover', '50')`, theLandThatTimeForgot)

	standard := l.shelfBook("The Monster Men", burroughs, 0)
	graphic := l.shelfBook("The Monster Men", burroughs, 0)
	part2 := l.shelfBook("A Princess of Mars", burroughs, 2)
	part3 := l.shelfBook("A Princess of Mars", burroughs, 3)
	secret := l.shelfBook("Barsoom: Under the Moons of Mars", burroughs, 0)
	theOutlawOfTorn := l.shelfBook("The Outlaw of Torn", burroughs, 0)
	l.Exec(`UPDATE works SET description = 'My own blurb' WHERE id = $1`, theOutlawOfTorn)
	l.setBy(theOutlawOfTorn, "description", "human", "", true)
	lockedTheLandThatTimeForgot := l.shelfBook("The Land That Time Forgot", burroughs, 0)
	l.setBy(lockedTheLandThatTimeForgot, "title", "human", "", true)

	rep := l.adopt()
	// The Monster Men twice (one adopts, one joins), The Outlaw of Torn adopts, the locked
	// The Land That Time Forgot is held, BOTH Princess of Mars parts are held as fragments, and Secret
	// History matches nothing.
	if rep.Considered != 7 || rep.Adopted != 2 || rep.Joined != 1 || rep.Held != 3 || rep.Fragments != 2 {
		t.Errorf("report %+v", rep)
	}

	if n := l.bookless(); n != 0 {
		t.Errorf("adoption made %d books without files", n)
	}

	// The GraphicAudio recording and the standard reading are two editions of
	// ONE work — and still two editions.
	theMonsterMen := l.One(`SELECT work_id FROM work_identifiers WHERE scheme = 'hardcover' AND value = '10'`)
	if n := l.Count(`SELECT count(*) FROM edition_works WHERE work_id = $1`, theMonsterMen); n != 2 {
		t.Errorf("The Monster Men has %d editions, want both recordings", n)
	}
	if n := l.Count(`SELECT count(*) FROM works WHERE id IN ($1, $2)`, standard, graphic); n != 1 {
		t.Errorf("%d The Monster Men works remain, want one", n)
	}

	// FALSIFIER: NEITHER part of a split book takes the whole book's
	// record — one wearing the whole book's title and holding a third of it is
	// what this checks against — and nothing is merged.
	if n := l.Count(`SELECT count(*) FROM works WHERE id IN ($1, $2)`, part2, part3); n != 2 {
		t.Errorf("%d of the two Princess of Mars parts remain as works, want both", n)
	}
	if n := l.Count(`SELECT count(*) FROM edition_works WHERE work_id IN ($1, $2)`, part2, part3); n != 2 {
		t.Error("a part's edition moved")
	}
	if n := l.Count(`SELECT count(*) FROM work_identifiers WHERE work_id IN ($1, $2)`, part2, part3); n != 0 {
		t.Error("a fragment took the whole book's record")
	}
	if n := l.Count(`SELECT count(*) FROM work_identifiers WHERE scheme = 'hardcover' AND value = '20'`); n != 0 {
		t.Error("A Princess of Mars's record is held by a book")
	}
	// And neither asks a person anything: part 1 is not on the shelf,
	// and the set joins once it is here.
	for _, part := range []pgtype.UUID{part2, part3} {
		if msgs := l.cards(part); len(msgs) != 0 {
			t.Errorf("a part whose set is not whole carries cards: %v", msgs)
		}
	}

	// FALSIFIER: a book nothing matches keeps its place and its name.
	if got := l.text(`SELECT title FROM works WHERE id = $1`, secret); got != "Barsoom: Under the Moons of Mars" {
		t.Errorf("an unmatched book was renamed %q", got)
	}
	if n := l.Count(`SELECT count(*) FROM work_identifiers WHERE work_id = $1`, secret); n != 0 {
		t.Error("an unmatched book was given a record")
	}

	// FALSIFIER: a locked field survives the record being written, and the rest
	// of the record still arrives.
	if got := l.text(`SELECT description FROM works WHERE id = $1`, theOutlawOfTorn); got != "My own blurb" {
		t.Errorf("a locked description became %q", got)
	}
	if n := l.Count(`SELECT count(*) FROM work_identifiers WHERE work_id = $1 AND value = '40'`, theOutlawOfTorn); n != 1 {
		t.Error("the book with a locked field did not take its record")
	}

	// NAMED, not just "a field". The locked hold is the only one whose
	// whole resolution is a single press, and a card that will not say which
	// padlock to open sends a person hunting through five of them.
	if msgs := l.cards(lockedTheLandThatTimeForgot); len(msgs) != 1 || !strings.Contains(msgs[0], "Unlock it") {
		t.Errorf("the locked book carries %d cards: %v", len(msgs), msgs)
	} else if !strings.Contains(msgs[0], "the title is locked") {
		t.Errorf("the card does not name the locked field: %q", msgs[0])
	}

	// FALSIFIER: joining the locked The Land That Time Forgot to the shelf's The Land That Time Forgot would delete
	// the work its lock is on. It is held, lock and all.
	if got := l.text(`SELECT title FROM works WHERE id = $1`, lockedTheLandThatTimeForgot); got != "The Land That Time Forgot" {
		t.Errorf("the held book reads %q", got)
	}
	if n := l.Count(`SELECT count(*) FROM field_provenance WHERE entity_id = $1 AND locked`, lockedTheLandThatTimeForgot); n != 1 {
		t.Error("the held book lost its lock")
	}
}

// Two books equally read under one title is a guess, and adoption does not
// guess.
func TestAnAmbiguousTitleIsNotAdoptedPostgres(t *testing.T) {
	l := newLib(t)
	author := l.person("Some Author")
	l.stored(providers.CatalogueBook{ID: "60", Title: "The Eternal Savage", Readers: 10}, author)
	l.stored(providers.CatalogueBook{ID: "61", Title: "The Eternal Savage", Readers: 10}, author)
	shelf := l.shelfBook("The Eternal Savage", author, 0)

	if rep := l.adopt(); rep.Adopted+rep.Joined+rep.Held != 0 {
		t.Errorf("an ambiguous title was acted on: %+v", rep)
	}
	if n := l.Count(`SELECT count(*) FROM work_identifiers WHERE work_id = $1`, shelf); n != 0 {
		t.Error("an ambiguous title took a record")
	}
}

// A fragment is MEASURED, not assumed from the part marker: once its parts are
// joined, the edition holds the whole book and adoption proceeds — otherwise a
// joined book would be locked out of the catalogue for ever.
func TestJoinedPartsTakeTheRecordAndTheCardGoesPostgres(t *testing.T) {
	l := newLib(t)
	author := l.person("Edgar Rice Burroughs")
	l.Exec(`INSERT INTO person_identifiers (person_id, scheme, value) VALUES ($1, 'hardcover', '204214')`, author)
	l.stored(providers.CatalogueBook{ID: "70", Title: "Tarzan of the Apes", Readers: 80000,
		Authors: []providers.Credit{{ID: "204214", Name: "Edgar Rice Burroughs"}}}, author)
	part := l.shelfBook("Tarzan of the Apes", author, 1, 2)

	if rep := l.adopt(); rep.Adopted != 0 || rep.Held != 1 || rep.Fragments != 1 {
		t.Fatalf("a fragment was adopted: %+v", rep)
	}
	if msgs := l.cards(part); len(msgs) != 0 {
		t.Errorf("cards = %v on a part whose other part is not here; nothing is a person's to answer", msgs)
	}

	// The join: the edition now holds both parts' folders.
	edition := l.One(`SELECT edition_id FROM edition_works WHERE work_id = $1`, part)
	l.filesFrom(edition, "Tarzan of the Apes joined", 2)

	rep := l.adopt()
	if rep.Adopted != 1 || rep.Held != 0 || rep.Fragments != 0 {
		t.Fatalf("the joined book did not adopt: %+v", rep)
	}
	if n := l.Count(`SELECT count(*) FROM work_identifiers WHERE work_id = $1 AND scheme = 'hardcover' AND value = '70'`, part); n != 1 {
		t.Error("the joined book did not take its record")
	}
	if msgs := l.cards(part); len(msgs) != 0 {
		t.Errorf("the card stayed after the parts were joined: %v", msgs)
	}
}
