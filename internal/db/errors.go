package db

import "errors"

// IsUniqueViolation reports whether err is a Postgres duplicate-key failure, so
// a caller can turn "that username is taken" or "that identifier already names
// another edition" into a useful answer instead of a 500.
//
// Matched on SQLSTATE, never on the message text: the message is localised and
// changes between Postgres versions, and a predicate that reads it fails
// silently on a server configured in another language.
//
// The anonymous interface avoids importing pgconn to name *pgconn.PgError. That
// is not just tidiness — it means this predicate keeps working against any
// driver whose error type exposes SQLState(), and it keeps a low-level driver
// dependency out of packages that only care about the question.
func IsUniqueViolation(err error) bool {
	return sqlState(err) == "23505"
}

// IsCheckViolation reports whether err is a Postgres CHECK constraint failure.
//
// Worth distinguishing from a unique violation because the two mean opposite
// things to a person: a unique violation is "that already exists", a check
// violation is "that combination is not allowed". A root folder with no
// library is refused by a CHECK, and this is what turns that refusal into a
// field error instead of a 500.
func IsCheckViolation(err error) bool {
	return sqlState(err) == "23514"
}

// sqlState is the SQLSTATE a Postgres error carries, or "" when err is not one.
func sqlState(err error) string {
	var pgErr interface{ SQLState() string }
	if errors.As(err, &pgErr) {
		return pgErr.SQLState()
	}
	return ""
}

// ConstraintName returns the name of the constraint a Postgres error names, or
// "" when the error is not one or carries no name.
//
// The name is what lets a handler say WHICH rule was broken: each rule is its
// own named constraint, so the message can name the mistake rather than the
// table.
func ConstraintName(err error) string {
	var pgErr interface {
		SQLState() string
		ConstraintName() string
	}
	if errors.As(err, &pgErr) {
		return pgErr.ConstraintName()
	}
	return ""
}
