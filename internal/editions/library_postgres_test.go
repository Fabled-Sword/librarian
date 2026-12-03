package editions

import (
	"context"
	"io"
	"log/slog"
	"testing"
)

// A book whose files have all moved under another library's folder follows
// them there in the catalogue, and its misfiled card goes — but only into a
// library of its own format, and only when every file has moved.
func TestABookFollowsItsFilesIntoAnotherLibraryOfItsFormatPostgres(t *testing.T) {
	for _, c := range []struct {
		name    string
		into    string // the format of the library the files moved into
		all     bool   // whether every file moved, or one of two
		follows bool
	}{
		{"every file moved into a library of its format", "ebook", true, true},
		{"every file moved into a library of the other format", "audiobook", true, false},
		{"one of its two files moved", "ebook", false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newShelf(t)
			b := s.put("Mary Shelley/The Last Man/The Last Man.epub", "The Last Man", "Mary Shelley", "1 day")
			// A second file of the book, which stays where it was.
			kept := s.One(`INSERT INTO media_files (content_hash, current_path, size_bytes, root_folder_id)
			               SELECT 'kept', '/elsewhere.pdf', 1, id FROM root_folders WHERE library_id = $1 RETURNING id`, s.lib)
			s.Exec(`INSERT INTO grouping_members (grouping_id, media_file_id, ordinal)
			        SELECT id, $2, 1 FROM book_groupings WHERE edition_id = $1`, b.edition, kept)
			s.Exec(`INSERT INTO metadata_alerts (library_id, entity_kind, entity_id, field_name, kind, severity, detail)
			        VALUES ($1, 'edition', $2, 'format', 'misfiled_format', 'warning', '{}')`, s.lib, b.edition)

			other := s.One(`INSERT INTO libraries (name, format) VALUES ('Other', $1) RETURNING id`, c.into)
			root := s.One(`INSERT INTO root_folders (library_id, path) VALUES ($1, '/media/other') RETURNING id`, other)
			moved := `UPDATE media_files SET root_folder_id = $1 WHERE current_path = $2`
			s.Exec(moved, root, b.file)
			if c.all {
				s.Exec(moved, root, "/elsewhere.pdf")
			}

			n, err := FollowIntoTheirLibrary(context.Background(), s.pool, slog.New(slog.NewTextHandler(io.Discard, nil)))
			if err != nil {
				t.Fatal(err)
			}
			want, wantN, wantOpen := s.lib, 0, 1
			if c.follows {
				want, wantN, wantOpen = other, 1, 0
			}
			if n != wantN {
				t.Errorf("followed %d books, want %d", n, wantN)
			}
			if got := s.One(`SELECT library_id FROM editions WHERE id = $1`, b.edition); got != want {
				t.Errorf("the book is in library %v, want %v", got, want)
			}
			if open := s.Count(`SELECT count(*) FROM metadata_alerts WHERE entity_id = $1 AND resolved_at IS NULL`,
				b.edition); open != wantOpen {
				t.Errorf("%d misfiled cards open, want %d", open, wantOpen)
			}
			// A second pass finds nothing more to do.
			if again, _ := FollowIntoTheirLibrary(context.Background(), s.pool, slog.New(slog.NewTextHandler(io.Discard, nil))); again != 0 {
				t.Errorf("a second pass followed %d books", again)
			}
		})
	}
}
