// Package pathx answers whether one path lies inside another folder, the
// check every deletion guard, filing move and targeted scan depends on.
//
// Paths are compared by segment after cleaning, never by bytes:
// `/media/books2` is not inside `/media/books`, and `/media/books/` names the
// same folder as `/media/books`.
package pathx

import (
	"path/filepath"
	"strings"
)

// Under reports whether path lies strictly inside dir: below it, and not dir
// itself.
func Under(path, dir string) bool {
	rel, err := filepath.Rel(filepath.Clean(dir), filepath.Clean(path))
	if err != nil || filepath.IsAbs(rel) {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// Within reports whether path is dir or lies inside it.
func Within(path, dir string) bool {
	return filepath.Clean(path) == filepath.Clean(dir) || Under(path, dir)
}
