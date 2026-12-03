package db

import (
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
)

// UUIDString renders a pgtype.UUID for a JSON response. An invalid (NULL) uuid
// becomes the empty string, which callers omit rather than serialising as
// "00000000-0000-0000-0000-000000000000" — a zero uuid reads as a real id and
// has been mistaken for one.
func UUIDString(u pgtype.UUID) string {
	if !u.Valid {
		return ""
	}
	b := u.Bytes
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// ParseUUID reads a uuid out of a URL segment or request body.
//
// Hand-parsed rather than delegated, so the accepted shape is visible here and
// cannot change under us: 32 hex digits, with or without dashes, nothing else.
// A permissive parser at an API boundary is how a path segment that is not an
// id reaches a query as one.
func ParseUUID(s string) (pgtype.UUID, bool) {
	var u pgtype.UUID
	clean := strings.ReplaceAll(s, "-", "")
	if len(clean) != 32 {
		return u, false
	}
	b, err := hex.DecodeString(clean)
	if err != nil {
		return u, false
	}
	copy(u.Bytes[:], b)
	u.Valid = true
	return u, true
}
