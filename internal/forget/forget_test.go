package forget

import "testing"

// One file present, or one that cannot be read, keeps a copy: only
// every file confirmed absent lets it go.
func TestACopyGoesOnlyWhenEveryFileIsGone(t *testing.T) {
	disk := map[string]DiskState{"gone": Gone, "here": Present, "unmounted": Unknown}
	stat := func(p string) DiskState { return disk[p] }
	for _, c := range []struct {
		name  string
		paths []string
		want  GoneState
	}{
		{"every file gone", []string{"gone", "gone"}, AllGone},
		{"one still here", []string{"gone", "here"}, SomeOnDisk},
		{"one unreadable", []string{"gone", "unmounted"}, SomeUnchecked},
		{"here beats unreadable", []string{"unmounted", "here"}, SomeOnDisk},
		{"no files at all", nil, SomeUnchecked},
	} {
		if got := CopyFiles(c.paths, stat); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}
