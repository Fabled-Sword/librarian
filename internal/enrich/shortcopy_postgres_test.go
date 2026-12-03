package enrich

import (
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

// recordedAudiobook is an audiobook on the shelf running `runtime` seconds,
// whose catalogue record says the book's audiobook runs `stated` (0 for a
// record stating none).
func (l *lib) recordedAudiobook(title string, runtime, stated int) (work, edition pgtype.UUID) {
	l.t.Helper()
	work = l.One(`INSERT INTO works (title, sort_title) VALUES ($1, lower($1)) RETURNING id`, title)
	edition = l.One(`INSERT INTO editions (library_id, format, runtime_seconds) VALUES ($1, 'audiobook', $2) RETURNING id`,
		l.id, runtime)
	l.Exec(`INSERT INTO edition_works (edition_id, work_id) VALUES ($1, $2)`, edition, work)
	l.filesFrom(edition, title, 1)
	l.Exec(`INSERT INTO catalogue_facts (work_id, provider_code, audio_seconds, applied_at)
	        VALUES ($1, 'hardcover', NULLIF($2, 0), now())`, work, stated)
	return work, edition
}

// shortCards reads the open short-copy cards on an edition.
func (l *lib) shortCards(edition pgtype.UUID) []string {
	l.t.Helper()
	var out []string
	for _, msg := range strings.Split(l.text(`SELECT string_agg(detail->>'message', '|') FROM metadata_alerts
	        WHERE entity_id = $1 AND kind = $2 AND field_name = $3 AND resolved_at IS NULL`,
		edition, ShortCopyKind, ShortCopyField), "|") {
		if msg != "" {
			out = append(out, msg)
		}
	}
	return out
}

// A copy running a third of what its record says the book runs is asked
// whether it is one part. Each falsifier changes one thing about it.
func TestAnAudiobookFarShorterThanItsBookIsAskedWhetherItIsAPartPostgres(t *testing.T) {
	l := newLib(t)
	_, short := l.recordedAudiobook("The Gods of Mars", 25000, 75000)
	_, long := l.recordedAudiobook("A Princess of Mars", 60000, 75000)
	_, unstated := l.recordedAudiobook("The Warlord of Mars", 25000, 0)
	_, part := l.recordedAudiobook("Thuvia, Maid of Mars", 25000, 75000)
	l.Exec(`UPDATE editions SET part_index = 2, part_count = 3 WHERE id = $1`, part)
	_, ebook := l.recordedAudiobook("The Chessmen of Mars", 25000, 75000)
	l.Exec(`UPDATE editions SET format = 'ebook' WHERE id = $1`, ebook)
	omnibusWork, omnibus := l.recordedAudiobook("The Master Mind of Mars", 25000, 75000)
	l.Exec(`UPDATE catalogue_facts SET compilation = true WHERE work_id = $1`, omnibusWork)

	if rep := l.adopt(); rep.ShortCopies != 1 {
		t.Errorf("report counts %d short copies, want 1", rep.ShortCopies)
	}
	msgs := l.shortCards(short)
	if len(msgs) != 1 || !strings.Contains(msgs[0], "6h 57m") || !strings.Contains(msgs[0], "20h 50m") {
		t.Fatalf("cards = %v, want one naming both running times", msgs)
	}
	for name, edition := range map[string]pgtype.UUID{
		"long enough": long, "no stated runtime": unstated, "a known part": part,
		"an ebook": ebook, "an omnibus record": omnibus,
	} {
		if msgs := l.shortCards(edition); len(msgs) != 0 {
			t.Errorf("%s: carded %v", name, msgs)
		}
	}

	// Asked once: a second run refreshes nothing into a second card.
	l.adopt()
	if n := l.Count(`SELECT count(*) FROM metadata_alerts WHERE entity_id = $1`, short); n != 1 {
		t.Errorf("%d cards after two runs, want 1", n)
	}
}

// Dismissing the card says the copy is the whole book, and that answer stands.
// Setting its part takes the question away, and the card goes with it.
func TestAShortCopysAnswerStandsPostgres(t *testing.T) {
	l := newLib(t)
	_, whole := l.recordedAudiobook("The Gods of Mars", 25000, 75000)
	_, part := l.recordedAudiobook("A Princess of Mars", 25000, 75000)
	l.adopt()
	if len(l.shortCards(whole)) != 1 || len(l.shortCards(part)) != 1 {
		t.Fatal("the two short copies were not carded")
	}

	l.Exec(`UPDATE metadata_alerts SET resolved_at = now(), resolution = 'dismissed' WHERE entity_id = $1`, whole)
	l.Exec(`UPDATE editions SET part_index = 1, part_count = 3 WHERE id = $1`, part)
	l.adopt()

	if n := l.Count(`SELECT count(*) FROM metadata_alerts WHERE entity_id = $1`, whole); n != 1 {
		t.Errorf("a dismissed card was asked again: %d cards", n)
	}
	if got := l.text(`SELECT resolution FROM metadata_alerts WHERE entity_id = $1`, part); got != "withdrawn" {
		t.Errorf("the card on a copy now known to be a part reads %q, want withdrawn", got)
	}
}
