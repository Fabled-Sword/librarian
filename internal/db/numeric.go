package db

import (
	"math"
	"strconv"

	"github.com/jackc/pgx/v5/pgtype"
)

// Numeric is f rounded to places decimal places, for a `numeric` column:
// confidences, durations, chapter offsets, progress and ratings.
//
// It goes through the decimal text rather than scaling to an integer. The
// schema keeps these values as `numeric` so they never pass through binary
// floating point, and a float64 round-trip at the boundary would undo that.
// NaN and ±Inf are NULL: Postgres would store them, but no confidence,
// duration or rating is one, and reading one back breaks a JSON answer.
func Numeric(f float64, places int) pgtype.Numeric {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return pgtype.Numeric{}
	}
	var n pgtype.Numeric
	if err := n.Scan(strconv.FormatFloat(f, 'f', places, 64)); err != nil {
		return pgtype.Numeric{}
	}
	return n
}

// Float is a `numeric` column's value as a float64 for a JSON answer, and 0
// for NULL or a stored NaN or infinity, which encoding/json refuses to write.
// The names say the direction: Numeric goes in, Float comes out.
func Float(n pgtype.Numeric) float64 {
	if !n.Valid {
		return 0
	}
	f, err := n.Float64Value()
	if err != nil || !f.Valid || math.IsNaN(f.Float64) || math.IsInf(f.Float64, 0) {
		return 0
	}
	return f.Float64
}
