// Package pointer reads and makes the pointers that nullable columns and
// optional JSON fields arrive as. hcsync, providers and api
// each wrote their own "value or zero" — deref, deref/derefInt, strVal/intOr.
package pointer

// Val is what p points at, or T's zero value when p is nil: a NULL column or
// an absent field read as "nothing".
func Val[T any](p *T) T {
	if p == nil {
		var zero T
		return zero
	}
	return *p
}

// To is a pointer to a copy of v, for a literal where an optional field wants
// one. Unlike ingest's strPtr it never answers nil: "" and 0 are values here.
func To[T any](v T) *T {
	return &v
}
