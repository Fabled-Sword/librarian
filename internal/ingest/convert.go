// Package ingest is the seam between what the scanner read, what the grouping
// engine decided, and what the database stores.
//
// It is the only package that imports all three. `grouping` stays pure and
// `scanner` knows nothing about SQL, so every pgtype conversion and every
// decision about what a row means lives here where it can be read in one place.
//
// scanner.MediaFile and dbq.MediaFile share a name and are different things on
// purpose: one is a file as read off a disk, the other is a row. Converting
// between them is this package's job, and the name collision is a reminder that
// the two layers are not interchangeable.
package ingest

import (
	"encoding/json"
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/grouping"
)

// ---------------------------------------------------------------- pgtype

func ts(t time.Time) pgtype.Timestamptz {
	if t.IsZero() {
		return pgtype.Timestamptz{}
	}
	return pgtype.Timestamptz{Time: t.UTC(), Valid: true}
}

// numeric converts a float to pgtype.Numeric.
//
// Via a decimal string rather than by scaling to an integer: the schema stores
// confidence and durations as `numeric` precisely so they do not go through
// binary floating point, and reintroducing a float64 round-trip here would
// undo that at the boundary.
func numeric(f float64, places int) pgtype.Numeric {
	var n pgtype.Numeric
	if err := n.Scan(formatFloat(f, places)); err != nil {
		return pgtype.Numeric{}
	}
	return n
}

func formatFloat(f float64, places int) string {
	neg := f < 0
	if neg {
		f = -f
	}
	scale := int64(1)
	for i := 0; i < places; i++ {
		scale *= 10
	}
	whole := int64(f)
	frac := int64((f-float64(whole))*float64(scale) + 0.5)
	if frac >= scale {
		whole++
		frac -= scale
	}
	b := big.NewInt(whole).String()
	if places > 0 {
		fs := big.NewInt(frac).String()
		for len(fs) < places {
			fs = "0" + fs
		}
		b += "." + fs
	}
	if neg {
		b = "-" + b
	}
	return b
}

// strPtr returns nil for an empty string.
//
// The distinction is not cosmetic: the schema uses NULL to mean "not known",
// and the grouping engine treats not-known as SILENT rather than as
// disagreement. Writing "" where NULL belongs turns an absent tag into an
// present-but-blank one, which is a different claim.
func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func int32Ptr(n int) *int32 {
	if n == 0 {
		return nil
	}
	v := int32(n)
	return &v
}

// ---------------------------------------------------------------- evidence

// signalsJSON renders an Assembly's signals for book_groupings.signals.
//
// Shaped for RENDERING, not for querying — the review queue reads this and
// nothing joins into it. Each entry keeps its raw observation, because an
// operator asked to confirm a verdict with no evidence is being asked to
// rubber-stamp a guess.
func signalsJSON(a grouping.Assembly) ([]byte, error) {
	type sig struct {
		Name        string  `json:"name"`
		Verdict     string  `json:"verdict"`
		Weight      float64 `json:"weight"`
		Observation string  `json:"observation"`
	}
	payload := struct {
		Confidence     float64 `json:"confidence"`
		EvidenceWeight float64 `json:"evidence_weight"`
		FloorApplied   bool    `json:"floor_applied"`
		// omitempty, because the review queue renders every key it finds and
		// "Vetoed by: —" on every ordinary grouping would be noise. Its
		// presence IS the message.
		VetoedBy  string `json:"vetoed_by,omitempty"`
		FileCount int    `json:"file_count"`
		Signals   []sig  `json:"signals"`
	}{
		Confidence:     a.Confidence,
		EvidenceWeight: a.EvidenceWeight,
		FloorApplied:   a.FloorApplied,
		VetoedBy:       a.VetoedBy,
		FileCount:      len(a.Ordered),
	}
	for _, s := range a.Signals {
		payload.Signals = append(payload.Signals, sig{
			Name: s.Name, Verdict: s.Verdict.String(),
			Weight: s.Weight, Observation: s.Observation,
		})
	}
	return json.Marshal(payload)
}

// evidenceJSON renders a Proposal for grouping_reconciliations.evidence.
func evidenceJSON(p grouping.Proposal) ([]byte, error) {
	return json.Marshal(struct {
		Relation   string   `json:"relation"`
		Auto       bool     `json:"auto"`
		Confidence float64  `json:"confidence"`
		Paired     []string `json:"paired_because"`
		Reasons    []string `json:"reasons"`
	}{
		Relation: string(p.Relation), Auto: p.Auto, Confidence: p.Confidence,
		Paired: p.Paired, Reasons: p.Reasons,
	})
}

// groupingStatus maps a disposition onto book_groupings.status.
//
// Only two of the three CHECK values are reachable from a scan. 'quarantined'
// is an operator action — a book set aside deliberately — and the engine must
// never assign it, or a human decision becomes something a rescan can invent.
func groupingStatus(d grouping.Disposition) string {
	if d == grouping.DispositionConfirm {
		return "confirmed"
	}
	return "needs_review"
}

// jsonDetail wraps a scan message for metadata_alerts.detail, which is jsonb
// and will reject a bare string.
func jsonDetail(msg string) ([]byte, error) {
	return json.Marshal(struct {
		Message string `json:"message"`
		Source  string `json:"source"`
	}{Message: msg, Source: "scanner"})
}

// identifierScheme picks the scheme code for a value found in a sidecar field.
//
// The field's NAME is not trustworthy. `Sylvie and Bruno: Two BBC Radio Full-Cast
// Dramas` carries "0000000345" in its `asin` field, which is an ISBN-10 — ten
// digits, where a real ASIN is ten alphanumerics starting with B. Filing it
// under `asin` would put an ISBN into the ASIN namespace and let it collide
// with a genuine one later.
func identifierScheme(field, value string) string {
	v := strings.TrimSpace(value)
	switch field {
	case "asin":
		if len(v) == 10 && allDigitsOrX(v) {
			return "isbn10"
		}
		return "asin"
	case "isbn":
		if len(v) == 10 {
			return "isbn10"
		}
		return "isbn13"
	}
	return field
}

func allDigitsOrX(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= '0' && c <= '9' {
			continue
		}
		// The ISBN-10 check digit may be 'X'.
		if i == len(s)-1 && (c == 'X' || c == 'x') {
			continue
		}
		return false
	}
	return len(s) > 0
}

// publicationYear turns a sidecar's `publishedYear` into a date.
//
// JANUARY THE FIRST, and the imprecision is deliberate rather than hidden: a
// year is all Audiobookshelf ever wrote — most sidecars carry one and none
// carries a full date — so the column stores
// the only fact available and the API exposes it back as a YEAR. Rendering
// "1 January 2017" from this would be inventing a day nobody stated.
//
// The column stays a date because a provider will eventually supply a real one,
// and widening later would mean a migration for a field that already has
// the right type.
func publicationYear(year string) pgtype.Date {
	year = strings.TrimSpace(year)
	if len(year) != 4 {
		return pgtype.Date{}
	}
	n, err := strconv.Atoi(year)
	// A plausibility window, not a validation: "0000" and "20177" are both in
	// this kind of metadata, and a year outside it is a parse artifact rather
	// than a book.
	if err != nil || n < 1400 || n > time.Now().Year()+2 {
		return pgtype.Date{}
	}
	return pgtype.Date{
		Time:  time.Date(n, time.January, 1, 0, 0, 0, 0, time.UTC),
		Valid: true,
	}
}
