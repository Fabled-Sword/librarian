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
// one. It never answers nil: "" and 0 are values here. NonZero is the other rule.
func To[T any](v T) *T {
	return &v
}

// NonZero is a pointer to a copy of v, or nil when v is its type's zero value,
// for a nullable column where NULL means "not known".
//
// The difference matters. The grouping engine reads not-known as silent rather
// than as disagreement, so an empty tag written as "" becomes a present-but-blank
// claim. An omitted device id stored as "" becomes one device that every client
// without an id appears to share.
func NonZero[T comparable](v T) *T {
	var zero T
	if v == zero {
		return nil
	}
	return &v
}
