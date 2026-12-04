package db

import (
	"math"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

// A value is stored at exactly the places asked for, rounded and carried into
// the whole part, and reads back as the number it was. NaN and infinity are
// written as NULL, and one already stored reads as 0, so it never reaches JSON.
func TestANumericKeepsItsPlacesAndReadsBack(t *testing.T) {
	cases := []struct {
		in     float64
		places int
		want   string
	}{
		{1, 4, "1.0000"},
		{0.8, 4, "0.8000"},
		{0.6666666, 4, "0.6667"},
		{3600.5, 3, "3600.500"},
		{0, 4, "0.0000"},
		{0.99999, 4, "1.0000"}, // carries into the whole part
		{-12.3456, 2, "-12.35"},
	}
	for _, c := range cases {
		n := Numeric(c.in, c.places)
		got, err := n.Value()
		if err != nil || got != c.want {
			t.Errorf("Numeric(%v, %d) = %v (%v), want %q", c.in, c.places, got, err, c.want)
		}
		if back := Float(n); math.Abs(back-c.in) > math.Pow(10, -float64(c.places)) {
			t.Errorf("Float(Numeric(%v, %d)) = %v", c.in, c.places, back)
		}
	}
	for _, bad := range []float64{math.NaN(), math.Inf(1)} {
		if n := Numeric(bad, 2); n.Valid {
			t.Errorf("Numeric(%v) = %+v, want NULL", bad, n)
		}
	}
	if Float(pgtype.Numeric{NaN: true, Valid: true}) != 0 {
		t.Error("Float of a stored NaN is not 0")
	}
}
