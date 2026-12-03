package db

import (
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

// An id reads back as it was written, dashed or not, and anything that is not
// one is refused: a permissive parser at an API boundary is how a path segment
// that is not an id reaches a query as one. A NULL id writes as nothing, never
// as the zero id, which reads as a real one.
func TestAnIDReadsBackAsWrittenAndNothingElseIsOne(t *testing.T) {
	const id = "3f2504e0-4f89-11d3-9a0c-0305e82c3301"
	for _, in := range []string{id, "3f2504e04f8911d39a0c0305e82c3301"} {
		u, ok := ParseUUID(in)
		if !ok || UUIDString(u) != id {
			t.Errorf("ParseUUID(%q) = %q, %v; want %q", in, UUIDString(u), ok, id)
		}
	}
	for _, junk := range []string{"", "not-a-uuid", "3f2504e0", "zzzzzzzz-4f89-11d3-9a0c-0305e82c3301", id + "-extra"} {
		if _, ok := ParseUUID(junk); ok {
			t.Errorf("ParseUUID accepted %q", junk)
		}
	}
	if got := UUIDString(pgtype.UUID{}); got != "" {
		t.Errorf("a NULL id = %q, want an empty string", got)
	}
}
