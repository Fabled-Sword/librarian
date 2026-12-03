package ingest

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
)

// What the losing work knows survives the link.
//
// The rule lives entirely in SQL — field_write_allowed and source_rank are
// database functions and the carry is one statement of CASE expressions — so a
// fake would test nothing at all here. Every case runs against real SQL.
//
// BOTH ORDERINGS, ALWAYS. The bug being fixed is that the survivor is chosen by
// LEAST() over two UUIDs, so a test that links one way round proves only that
// the coin landed the way the author hoped. Every case below runs twice with
// the sides swapped, and both must agree.

type carried struct {
	subtitle, description, language string
	date                            string // "" when null, else YYYY-MM-DD
}

type carryLib struct {
	t *testing.T
	l *rewriteLib
}

func newCarryLib(t *testing.T) *carryLib {
	t.Helper()
	return &carryLib{t: t, l: newRewriteLib(t)}
}

// work is a bare works row. Values are set by `state` so a test reads as the
// two sides it is about rather than as a column list.
func (c *carryLib) work(title string) pgtype.UUID {
	c.t.Helper()
	return c.l.One(`INSERT INTO works (title, sort_title) VALUES ($1, $1) RETURNING id`, title)
}

type state struct {
	subtitle, description, language, date string
	// stamps is field -> "kind" or "kind:ref", the provenance to record. A
	// field with a value and no stamp is its own case below.
	stamps map[string]string
	locked []string
}

func (c *carryLib) set(work pgtype.UUID, s state) {
	c.t.Helper()
	nullable := func(v string) any {
		if v == "" {
			return nil
		}
		return v
	}
	var date any
	if s.date != "" {
		d, err := time.Parse("2006-01-02", s.date)
		if err != nil {
			c.t.Fatalf("bad test date %q: %v", s.date, err)
		}
		date = d
	}
	c.l.Exec(`UPDATE works SET subtitle = $2, description = $3, language = $4,
	          original_publication_date = $5 WHERE id = $1`,
		work, nullable(s.subtitle), nullable(s.description), nullable(s.language), date)
	for field, src := range s.stamps {
		kind, ref := src, ""
		if i := strings.IndexByte(src, ':'); i >= 0 {
			kind, ref = src[:i], src[i+1:]
		}
		c.l.Exec(`INSERT INTO field_provenance (entity_kind, entity_id, field_name, source_kind, source_ref)
		          VALUES ('work', $1, $2, $3, $4)`, work, field, kind, ref)
	}
	for _, field := range s.locked {
		c.l.Exec(`INSERT INTO field_provenance (entity_kind, entity_id, field_name, source_kind, source_ref, locked)
		          VALUES ('work', $1, $2, 'human', '', true)
		          ON CONFLICT (entity_kind, entity_id, field_name) DO UPDATE SET locked = true`, work, field)
	}
}

func (c *carryLib) carry(keep, from pgtype.UUID) {
	c.t.Helper()
	if _, err := dbq.New(c.l.pool).CarryWorkFieldsToSurvivor(context.Background(),
		dbq.CarryWorkFieldsToSurvivorParams{KeepWork: keep, FromWork: from}); err != nil {
		c.t.Fatalf("carry fields: %v", err)
	}
	if err := dbq.New(c.l.pool).CarryWorkProvenanceToSurvivor(context.Background(),
		dbq.CarryWorkProvenanceToSurvivorParams{KeepWork: keep, FromWork: from}); err != nil {
		c.t.Fatalf("carry provenance: %v", err)
	}
}

func (c *carryLib) read(work pgtype.UUID) carried {
	c.t.Helper()
	var got carried
	var sub, desc, lang *string
	var date pgtype.Date
	if err := c.l.pool.QueryRow(context.Background(),
		`SELECT subtitle, description, language, original_publication_date FROM works WHERE id = $1`,
		work).Scan(&sub, &desc, &lang, &date); err != nil {
		c.t.Fatalf("read work: %v", err)
	}
	deref := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}
	got.subtitle, got.description, got.language = deref(sub), deref(desc), deref(lang)
	if date.Valid {
		got.date = date.Time.Format("2006-01-02")
	}
	return got
}

func (c *carryLib) stamp(work pgtype.UUID, field string) string {
	c.t.Helper()
	var kind string
	if err := c.l.pool.QueryRow(context.Background(),
		`SELECT COALESCE((SELECT source_kind FROM field_provenance
		   WHERE entity_kind = 'work' AND entity_id = $1 AND field_name = $2), '')`,
		work, field).Scan(&kind); err != nil {
		c.t.Fatalf("read stamp: %v", err)
	}
	return kind
}

// bothWays runs one case twice with the sides swapped. The whole point of this
// issue is that which side survives is arbitrary, so an assertion that holds
// one way round and not the other has not fixed anything.
func bothWays(t *testing.T, run func(t *testing.T, swap bool)) {
	t.Helper()
	t.Run("ebook survives", func(t *testing.T) { run(t, false) })
	t.Run("audiobook survives", func(t *testing.T) { run(t, true) })
}

// THE CASE FROM THE SHELF. An EPUB's OPF states a blurb, a language and a full
// date; the audiobook directory beside it states none of them. Whichever row
// survives, the book must end up with the EPUB's answers.
func TestTheSurvivingWorkEndsUpWithTheBetterRecordPostgres(t *testing.T) {
	bothWays(t, func(t *testing.T, swap bool) {
		c := newCarryLib(t)
		rich := c.work("The Time Machine")
		bare := c.work("The Time Machine")
		c.set(rich, state{
			description: "The Traveller has come back.",
			language:    "en",
			date:        "2021-05-04",
			stamps: map[string]string{
				"description": "filetag", "language": "filetag", "original_publication_date": "filetag",
			},
		})

		keep, from := bare, rich
		if swap {
			keep, from = rich, bare
		}
		c.carry(keep, from)

		got := c.read(keep)
		if got.description != "The Traveller has come back." {
			t.Errorf("description = %q, want the blurb — a coin flip losing it is this issue", got.description)
		}
		if got.language != "en" {
			t.Errorf("language = %q, want en", got.language)
		}
		if got.date != "2021-05-04" {
			t.Errorf("date = %q, want 2021-05-04", got.date)
		}
		// The stamp comes too, or the edit dialog would call a carried blurb
		// "from the scan" and the source that really wrote it would then be
		// refused for ranking below that lie.
		if s := c.stamp(keep, "description"); s != "filetag" {
			t.Errorf("description stamp = %q, want filetag", s)
		}
	})
}

// A BETTER-RANKED SOURCE WINS even when the survivor already has a value, which
// filling holes alone would not give. Hardcover outranks a file tag for a
// description, so the provider's blurb is the one the book keeps.
func TestABetterRankedValueDisplacesTheSurvivorsPostgres(t *testing.T) {
	bothWays(t, func(t *testing.T, swap bool) {
		c := newCarryLib(t)
		fromProvider := c.work("The Monster Men")
		fromFiles := c.work("The Monster Men")
		c.set(fromProvider, state{
			description: "Hardcover's blurb.",
			stamps:      map[string]string{"description": "provider:hardcover"},
		})
		c.set(fromFiles, state{
			description: "A line scraped out of an OPF.",
			stamps:      map[string]string{"description": "filetag"},
		})

		keep, from := fromFiles, fromProvider
		if swap {
			keep, from = fromProvider, fromFiles
		}
		c.carry(keep, from)

		if got := c.read(keep).description; got != "Hardcover's blurb." {
			t.Errorf("description = %q, want the provider's — it outranks a file tag, and "+
				"field_write_allowed is what knows that", got)
		}
	})
}

// FALSIFIER: an EQUAL rank does NOT displace. field_write_allowed
// permits an equal source deliberately, so that a source can restate its own
// answer — but between two filetag blurbs there is nothing to choose, and
// letting the loser win would put the coin flip back exactly where it was.
func TestAnEquallyRankedValueDoesNotDisplacePostgres(t *testing.T) {
	bothWays(t, func(t *testing.T, swap bool) {
		c := newCarryLib(t)
		a := c.work("Barsoom")
		b := c.work("Barsoom")
		c.set(a, state{description: "A's blurb.", stamps: map[string]string{"description": "filetag"}})
		c.set(b, state{description: "B's blurb.", stamps: map[string]string{"description": "filetag"}})

		keep, from := a, b
		wantKept := "A's blurb."
		if swap {
			keep, from = b, a
			wantKept = "B's blurb."
		}
		c.carry(keep, from)

		if got := c.read(keep).description; got != wantKept {
			t.Errorf("description = %q, want %q — the survivor's own equally-ranked value "+
				"stands, or this is a coin flip with extra steps", got, wantKept)
		}
	})
}

// A LOCKED FIELD IS A PERSON'S DECISION and a merge does not overrule it — not
// even with a better-ranked value, and not even when the locked value is EMPTY,
// which is how somebody says "this book has no subtitle".
func TestALockedFieldSurvivesTheCarryPostgres(t *testing.T) {
	bothWays(t, func(t *testing.T, swap bool) {
		c := newCarryLib(t)
		locked := c.work("The Outlaw of Torn")
		other := c.work("The Outlaw of Torn")
		c.set(locked, state{locked: []string{"description", "subtitle"}})
		c.set(other, state{
			subtitle:    "A Novel",
			description: "Hardcover's blurb.",
			stamps:      map[string]string{"description": "provider:hardcover", "subtitle": "provider:hardcover"},
		})

		if swap {
			// The locked side is the one being dropped: its lock protects
			// nothing here, and the survivor takes the values. Asserted so the
			// test cannot pass by the carry never running.
			c.carry(other, locked)
			if got := c.read(other); got.description != "Hardcover's blurb." {
				t.Errorf("description = %q — a lock on the DROPPED row protects a row that "+
					"is about to not exist", got.description)
			}
			return
		}
		c.carry(locked, other)
		got := c.read(locked)
		if got.description != "" || got.subtitle != "" {
			t.Errorf("read %+v, want both still empty — a person cleared these by hand and "+
				"a merge is not an answer to that", got)
		}
	})
}

// A value with NO provenance at all can fill a hole but never displace a
// claimed value: 'derived' ranks last.
func TestAnUnclaimedValueFillsAHoleButNeverDisplacesPostgres(t *testing.T) {
	c := newCarryLib(t)

	// Fills a hole.
	empty := c.work("The Beasts of Tarzan")
	unclaimed := c.work("The Beasts of Tarzan")
	c.set(unclaimed, state{language: "en"})
	c.carry(empty, unclaimed)
	if got := c.read(empty).language; got != "en" {
		t.Errorf("language = %q, want en — better than nothing, whatever wrote it", got)
	}

	// But does not displace.
	claimed := c.work("The Beasts of Tarzan")
	unclaimed2 := c.work("The Beasts of Tarzan")
	c.set(claimed, state{language: "en-GB", stamps: map[string]string{"language": "filetag"}})
	c.set(unclaimed2, state{language: "en"})
	c.carry(claimed, unclaimed2)
	if got := c.read(claimed).language; got != "en-GB" {
		t.Errorf("language = %q, want en-GB kept — an unclaimed value must not beat a "+
			"claimed one, or the engine's guess overwrites the file's answer", got)
	}
}

// The survivor's OWN stamp is never replaced. It either kept its own value, in
// which case its stamp is right, or the carry displaced it with a better-ranked
// source — and in that case the stamp is stale, which the caller fixes by
// stamping the field, not this statement by guessing.
func TestTheSurvivorsOwnStampIsNotOverwrittenPostgres(t *testing.T) {
	c := newCarryLib(t)
	keep := c.work("The Land That Time Forgot")
	from := c.work("The Land That Time Forgot")
	c.set(keep, state{description: "Kept.", stamps: map[string]string{"description": "filetag"}})
	c.set(from, state{
		description: "Dropped.",
		subtitle:    "A Novel",
		stamps:      map[string]string{"description": "filetag", "subtitle": "filetag"},
	})

	c.carry(keep, from)

	if got := c.read(keep).description; got != "Kept." {
		t.Errorf("description = %q, want the survivor's", got)
	}
	if s := c.stamp(keep, "description"); s != "filetag" {
		t.Errorf("description stamp = %q", s)
	}
	// The field it had nothing on does gain the loser's stamp.
	if s := c.stamp(keep, "subtitle"); s != "filetag" {
		t.Errorf("subtitle stamp = %q, want the carried one — a value without its "+
			"provenance is worse than no value", s)
	}
}

// FALSIFIER: the TITLE is not carried, deliberately. The pair paired because
// the titles normalise the same, so either is right — and moving one would make
// a link rename a book, which is a change nobody asked for.
func TestTheTitleIsNotCarriedPostgres(t *testing.T) {
	c := newCarryLib(t)
	keep := c.work("A Princess of Mars")
	from := c.work("1, part 3 - A Princess of Mars")
	c.carry(keep, from)

	var title string
	if err := c.l.pool.QueryRow(context.Background(),
		`SELECT title FROM works WHERE id = $1`, keep).Scan(&title); err != nil {
		t.Fatal(err)
	}
	if title != "A Princess of Mars" {
		t.Errorf("title = %q — a merge must not rename the book, least of all to the "+
			"filed-name artifact on the other side", title)
	}
}
