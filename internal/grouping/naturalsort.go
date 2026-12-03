package grouping

import (
	"sort"
	"strings"
)

// NaturalLess compares two names with digit runs read as numbers.
//
// This is not polish. Book files are routinely numbered with an unpadded
// "(N)", so lexical order plays 1, 10, 100, 101 — wrong for every multi-file
// book named that way. Ordering is the one thing filenames
// contribute to grouping, and it only works if it is done this
// way.
func NaturalLess(a, b string) bool {
	ai, bi := 0, 0
	for ai < len(a) && bi < len(b) {
		ad, bd := isDigit(a[ai]), isDigit(b[bi])
		if ad && bd {
			// Compare the whole digit runs as numbers. Done on the strings
			// rather than by parsing, so a run longer than an int64 does not
			// overflow into a wrong answer — filenames are not required to be
			// reasonable.
			as, ae := ai, ai
			for ae < len(a) && isDigit(a[ae]) {
				ae++
			}
			bs, be := bi, bi
			for be < len(b) && isDigit(b[be]) {
				be++
			}
			an := strings.TrimLeft(a[as:ae], "0")
			bn := strings.TrimLeft(b[bs:be], "0")
			if len(an) != len(bn) {
				return len(an) < len(bn)
			}
			if an != bn {
				return an < bn
			}
			// Equal in value. Prefer the shorter literal so "01" sorts before
			// "1" deterministically rather than by map order.
			if ae-as != be-bs {
				return ae-as < be-bs
			}
			ai, bi = ae, be
			continue
		}
		ac, bc := lowerASCII(a[ai]), lowerASCII(b[bi])
		if ac != bc {
			return ac < bc
		}
		ai++
		bi++
	}
	return len(a)-ai < len(b)-bi
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func lowerASCII(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + ('a' - 'A')
	}
	return c
}

// SortFilesNaturally orders files by path, in place.
//
// The engine pairs files across two candidates by ORDINAL POSITION in this
// order, never by a number parsed out of the filename. For example, the two copies of The Monster Men hold the same 416 files numbered 1..416
// and 8..423. Index-matching pairs 409 of them and reports the other 7 as
// missing on both sides; position-matching pairs all 416.
func SortFilesNaturally(files []File) {
	sort.SliceStable(files, func(i, j int) bool {
		return NaturalLess(files[i].Path, files[j].Path)
	})
}
