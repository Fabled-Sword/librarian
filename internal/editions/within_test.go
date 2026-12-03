package editions

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// twoCopies is a book of n positions held once in each of dirs, every
// position one recording. dirs[0] was seen first.
func twoCopies(n int, dirs ...string) []Member {
	seen := time.Date(2026, 9, 8, 21, 50, 0, 0, time.UTC)
	var out []Member
	for i, d := range dirs {
		for ord := range n {
			out = append(out, Member{
				Dir: d, Ordinal: int32(ord), FirstSeen: seen.Add(time.Duration(i) * time.Minute),
				AudioStream: "recording-" + string(rune('a'+ord)),
			})
		}
	}
	return out
}

// Two whole copies, one recording. The folder seen
// first stays and the other goes.
func TestTheFolderSeenFirstKeepsTheBookHeldTwice(t *testing.T) {
	keep, drop, why := JudgeHeldTwice(twoCopies(3, "/lib/O/3 - Ozma of Oz (2016)", "/lib/O/10 - Ozma of Oz (2016)"))
	if why != "" {
		t.Fatalf("both stay: %s", why)
	}
	if keep != "/lib/O/3 - Ozma of Oz (2016)" || !slices.Equal(drop, []string{"/lib/O/10 - Ozma of Oz (2016)"}) {
		t.Errorf("keep %q, drop %q", keep, drop)
	}
}

// A copy a merge marked 'duplicate' is numbered after the book's own:
// positions are compared in each folder's order, not by number.
func TestACopyNumberedAfterTheBooksOwnIsComparedPositionByPosition(t *testing.T) {
	m := twoCopies(3, "/lib/F/The Coming Race", "/lib/F/Coming Race [32k]")
	for i := range m {
		if m[i].Dir == "/lib/F/Coming Race [32k]" {
			m[i].Ordinal += 3
		}
	}
	keep, drop, why := JudgeHeldTwice(m)
	if why != "" || keep != "/lib/F/The Coming Race" || !slices.Equal(drop, []string{"/lib/F/Coming Race [32k]"}) {
		t.Errorf("keep %q, drop %q (why %q)", keep, drop, why)
	}
	// Falsifier: out of order, the positions disagree and both stay.
	m[3].AudioStream, m[4].AudioStream = m[4].AudioStream, m[3].AudioStream
	if _, _, why := JudgeHeldTwice(m); !strings.Contains(why, "different recording") {
		t.Errorf("why = %q, want the reordered copy kept", why)
	}
}

// Seen at the same moment, the name decides, so every pass gives one answer.
func TestATieIsSettledByTheFolderName(t *testing.T) {
	m := twoCopies(2, "/lib/E/1 - The Monster Men (2012)", "/lib/E/1 - The Monster Men (2007)")
	for i := range m {
		m[i].FirstSeen = m[0].FirstSeen
	}
	keep, _, why := JudgeHeldTwice(m)
	if why != "" || keep != "/lib/E/1 - The Monster Men (2007)" {
		t.Errorf("keep %q (why %q), want the first name", keep, why)
	}
}

// Falsifiers: each is a book whose copies must both stay.
func TestABookHeldTwiceIsLeftWhenTheEvidenceFallsShort(t *testing.T) {
	for _, c := range []struct {
		name  string
		spoil func([]Member) []Member
		says  string
	}{
		{"one position is a different recording", func(m []Member) []Member {
			m[4].AudioStream = "another recording"
			return m
		}, "different recording"},
		{"a position has no fingerprint", func(m []Member) []Member {
			m[1].AudioStream = ""
			return m
		}, "no audio fingerprint"},
		{"the second folder is missing a position", func(m []Member) []Member {
			return m[:len(m)-1]
		}, "not two whole copies"},
		{"one folder holds a position twice", func(m []Member) []Member {
			m[1].Ordinal = 0
			return m
		}, "not one whole copy"},
		{"every repeat is in one folder", func(m []Member) []Member {
			for i := range m {
				m[i].Dir = "/lib/O/Ozma"
			}
			return m
		}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			keep, drop, why := JudgeHeldTwice(c.spoil(twoCopies(3, "/lib/O/a", "/lib/O/b")))
			if why == "" {
				t.Fatalf("judged one recording held twice: keep %q, set aside %q", keep, drop)
			}
			if !strings.Contains(why, c.says) {
				t.Errorf("why = %q, want it to say %q", why, c.says)
			}
		})
	}
}
