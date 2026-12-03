package ingest

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Fabled-Sword/librarian/internal/filing"
	"github.com/Fabled-Sword/librarian/internal/grouping"
	"github.com/Fabled-Sword/librarian/internal/scanner"
)

// ANOTHER BOOK IN THIS BOOK'S FOLDER.
//
// For example, `E. Nesbit/Five Children and It` holding
// `Five Children and It.epub` and `The Phoenix and the Carpet.epub` —
// book 1 and book 2 of the series. Because one folder is one book, the scan
// would make them one book, and nothing could answer the review card: "not one
// book" quarantines, and no rule knows where one book ends. Book 2 would be on
// the shelf nowhere.
//
// Each is catalogued where it sits: the second book's file stays in this
// folder, and is catalogued as a book of its own, named as its own folder
// would be named (E. Nesbit/The Phoenix and the Carpet). The folder's own book
// is catalogued from the rest. Nothing on disk moves.

// OtherBook is a file this folder holds that is another book.
type OtherBook struct {
	ContentHash string
	Path        string
	// To is where the file would sit in a folder named for its book. Only its
	// folder is used, to name and place the book in the catalogue; the file
	// stays at Path.
	To string
}

// others is what otherBooks found: the files that are other books, the ones
// that are copies of another book already filed in that book's own folder,
// and the library folder they are in.
type others struct {
	books []OtherBook
	// spare is the paths of files whose bytes another book's own folder
	// already holds: not this folder's book, and not a new one either.
	spare []string
	root  string
}

// otherBooks asks strangersHere of this folder, and settles each answer
// against what is already where it would go: a file whose bytes are already
// in its book's own folder is a copy of that book, not a book to found.
//
// Never from a folder a person confirmed as one book.
func (in *Ingester) otherBooks(ctx context.Context, d scanner.DirectoryScan, format string,
	files []scanner.MediaFile, pathsOf map[string][]string) (others, error) {
	o := others{root: libraryRoot(d)}
	if format != "ebook" || o.root == "" {
		return others{}, nil
	}
	found := strangersHere(o.root, d.AbsDir, files, firstAuthor(d))
	if len(found) == 0 {
		return others{}, nil
	}

	seen := map[[16]byte]bool{}
	for _, f := range files {
		if f.ContentHash == "" {
			continue
		}
		rows, err := in.Q.ListGroupingsForContentHash(ctx, f.ContentHash)
		if err != nil {
			return others{}, fmt.Errorf("look up grouping for %s: %w", f.RelPath, err)
		}
		for _, row := range rows {
			g := row.BookGrouping
			if seen[g.ID.Bytes] {
				continue
			}
			seen[g.ID.Bytes] = true
			if g.DecidedBy != "human" || g.Status != "confirmed" {
				continue
			}
			here, err := in.filedHere(ctx, d, &knownGrouping{BookGrouping: g})
			if err != nil {
				return others{}, err
			}
			if here {
				return others{}, nil
			}
		}
	}

	books := bookFolders{}
	shelved := authorFolders(o.root)
	for _, c := range found {
		c.To = books.into(o.root, intoShelvedAuthor(o.root, c.To, shelved))
		if filepath.Dir(c.To) == filepath.Clean(d.AbsDir) {
			continue
		}
		if keep := sameBytesIn(filepath.Dir(c.To), c.Path, pathsOf[c.ContentHash]); keep != "" {
			o.spare = append(o.spare, c.Path)
			continue
		}
		o.books = append(o.books, c)
	}
	return o, nil
}

// booksInPlace splits a folder holding other books into one scan per book,
// each over its own files where they are: the folder's own book first, from
// the files that are neither another book nor a copy of one, then each other
// book under the folder its name gives it. The files are never copied or
// moved; a scan's AbsDir names the book, and each file keeps its own Path.
func booksInPlace(d scanner.DirectoryScan, root string, books []OtherBook, spare []string) []scanner.DirectoryScan {
	into := map[string]string{}
	for _, b := range books {
		into[b.Path] = filepath.Dir(b.To)
	}
	skip := map[string]bool{}
	for _, p := range spare {
		skip[p] = true
	}
	own := d
	own.Ebooks = nil
	byDir := map[string][]scanner.MediaFile{}
	var order []string
	for _, f := range d.Ebooks {
		switch dir, other := into[f.Path]; {
		case other:
			if _, seen := byDir[dir]; !seen {
				order = append(order, dir)
			}
			byDir[dir] = append(byDir[dir], f)
		case !skip[f.Path]:
			own.Ebooks = append(own.Ebooks, f)
		}
	}
	out := []scanner.DirectoryScan{own}
	for _, dir := range order {
		rel, err := filepath.Rel(root, dir)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		out = append(out, scanner.DirectoryScan{Dir: rel, AbsDir: dir, Ebooks: byDir[dir]})
	}
	return out
}

// authorFolders is the library's author folders, by NormalizePerson.
func authorFolders(root string) map[string][]string {
	out := map[string][]string{}
	entries, err := os.ReadDir(root)
	if err != nil {
		return out
	}
	for _, e := range entries {
		if k := grouping.NormalizePerson(grouping.FoldAccents(e.Name())); e.IsDir() && k != "" {
			out[k] = append(out[k], e.Name())
		}
	}
	return out
}

// intoShelvedAuthor puts a carried file under the author folder the library
// already has for that person, when its own spelling differs only in what
// NormalizePerson folds: a pack names "Erckmann-Chatrian", the shelf files
// him as "Erckmann-Chatrian", and a second author folder would make each copy
// a book of its own — which the one-copy rule would then delete as a later
// copy instead of the copy joining the book it is. A shelf can hold
// both spellings already (The Blockade is under "Erckmann-Chatrian", the
// other Romans Nationaux books under "Erckmann-Chatrian"), so the spelling that already
// has this book's folder is the one it goes into; failing that, the first.
func intoShelvedAuthor(root, to string, shelved map[string][]string) string {
	rel, err := filepath.Rel(root, to)
	if err != nil {
		return to
	}
	parts := strings.Split(rel, string(filepath.Separator))
	if len(parts) < 3 {
		return to
	}
	key := grouping.NormalizePerson(grouping.FoldAccents(parts[0]))
	have := shelved[key]
	if len(have) == 0 {
		// The first spelling carried this pass is the folder for the rest:
		// one pack can name "Robert W Chambers" and "Robert W. Chambers" both.
		shelved[key] = []string{parts[0]}
		return to
	}
	into := have[0]
	for _, spelling := range have {
		if _, err := os.Lstat(filepath.Join(root, spelling, parts[1])); err == nil {
			into = spelling
			break
		}
	}
	parts[0] = into
	return filepath.Join(append([]string{root}, parts...)...)
}

// bookFolders is each author folder's book folders, by NormalizeTitle, read
// once per author per pass.
type bookFolders map[string]map[string]string

// into names another book by the folder its author's shelf already has for
// it, when the spelling differs only in what NormalizeTitle folds.
// A large pack's names would otherwise make `Edgar Allan Poe/The fall of the house of usher`
// beside `The Fall of the House of Usher`, `LIGEIA` beside `Ligeia`, `Unclesilas` beside `Uncle
// Silas`: each book split in two, each a review card asking whether
// they were one.
func (b bookFolders) into(root, to string) string {
	rel, err := filepath.Rel(root, to)
	if err != nil {
		return to
	}
	parts := strings.Split(rel, string(filepath.Separator))
	if len(parts) != 3 {
		return to
	}
	shelf, ok := b[parts[0]]
	if !ok {
		shelf = map[string]string{}
		if entries, err := os.ReadDir(filepath.Join(root, parts[0])); err == nil {
			for _, e := range entries {
				if k := folderTitle(e.Name()); e.IsDir() && k != "" {
					if _, taken := shelf[k]; !taken {
						shelf[k] = e.Name()
					}
				}
			}
		}
		b[parts[0]] = shelf
	}
	k := folderTitle(parts[1])
	if have, ok := shelf[k]; ok {
		parts[1] = have
	} else if k != "" {
		// The first spelling carried this pass is the folder for the rest.
		shelf[k] = parts[1]
	}
	return filepath.Join(append([]string{root}, parts...)...)
}

// sameBytesIn is a path in dir that holds these bytes, other than this one.
func sameBytesIn(dir, self string, paths []string) string {
	for _, p := range paths {
		if p != self && filepath.Dir(p) == filepath.Clean(dir) {
			return p
		}
	}
	return ""
}

// libraryRoot is the library folder a directory was found in, from the folder
// on disk and its path inside the library; "" when they do not fit.
func libraryRoot(d scanner.DirectoryScan) string {
	abs, rel := filepath.Clean(d.AbsDir), filepath.Clean(d.Dir)
	if !filepath.IsAbs(abs) || rel == "." || filepath.IsAbs(rel) {
		return ""
	}
	root, ok := strings.CutSuffix(abs, string(filepath.Separator)+rel)
	if !ok || !filepath.IsAbs(root) {
		return ""
	}
	return root
}

// strangersHere says which files in an EBOOK folder are a different book from
// the one the folder is named for, and the name each is catalogued under
// where it sits: <Author>/<Title> as filing.StandardPath names it, the same
// name for every format of one book. A pack of hundreds of books by hundreds
// of authors, unpacked whole into one author's book folder, would otherwise
// all be catalogued as that author's.
//
// A FILE IS READ AS ANOTHER BOOK ONLY ON WITNESSES THAT AGREE, and each is the file's
// own. Its NAME states a title and, when it reads `Author - … - Title`, an
// author; its METADATA states a title and its creators. The two titles must be
// one book (grouping.StatedTitles, the same reading the spare-copy rule
// uses), and that book must not be the folder's. An author the name states
// must be one the metadata credits — a file whose metadata credits nobody, as
// a PDF's does, cannot confirm it and stays. A name stating no author is the
// folder's author's book, and metadata crediting somebody else refuses that
// too. A file that fails any of these is left where it is: a question, not
// an answer.
//
// AND THE FOLDER MUST BE SOMEBODY'S. A release in it has to carry the folder's
// own name, or nothing is read apart. That is what keeps a SERIES folder safe,
// the shape a title check cannot tell from a wrong book: `The Voyages
// Extraordinaires Diaries` holding books 1 to 4 has no release named for the
// folder, and reading all four apart would leave the book catalogued there
// with no files.
//
// Ebooks only. One file is one ebook, so a second release in the folder is a
// second book; an audiobook's many files are one book's parts, which is hard
// to read from names.
func strangersHere(root, here string, files []scanner.MediaFile, author string) []OtherBook {
	// THE FOLDER ON DISK, never its path relative to the library. A
	// relative folder makes a relative destination, which the mover would
	// resolve against the process's working directory, moving books out of
	// the library altogether.
	if len(files) < 2 || !filepath.IsAbs(here) || !filepath.IsAbs(root) {
		return nil
	}
	own := folderTitle(here)
	if own == "" {
		return nil
	}
	somebodys := false
	for _, f := range files {
		if _, title := releaseName(f.Path); grouping.NormalizeTitle(title) == own {
			somebodys = true
			break
		}
	}
	if !somebodys {
		return nil
	}

	var out []OtherBook
	for _, f := range files {
		by, title, ok := provenBook(f, author)
		if !ok || grouping.NormalizeTitle(title) == own {
			continue
		}
		dir, err := filing.StandardPath(root, filing.Book{Author: by, Title: title})
		if err != nil || filepath.Clean(dir) == filepath.Clean(here) {
			continue
		}
		out = append(out, OtherBook{
			ContentHash: f.ContentHash,
			Path:        f.Path,
			To:          filepath.Join(dir, filepath.Base(f.Path)),
		})
	}
	return out
}

// provenBook is the author and title a file's name and metadata agree on.
//
// A name read the usual way round that the metadata does not bear out is read
// the other way, `Title - Author`: packs often name files like
// "Varney the Vampire - Mary Lamb.mobi". The metadata must still agree on
// both halves, so the swap can only find the book the file says it is.
func provenBook(f scanner.MediaFile, folderAuthor string) (author, title string, ok bool) {
	named, whole := releaseName(f.Path)
	stated := statedTitlesOf(f)
	if author, title, ok = provenReading(f, stated, named, whole, folderAuthor); ok {
		return author, title, ok
	}
	if named == "" {
		// "Jude the Obscure by Thomas Hardy.epub": one segment, its author after
		// the last " by ". Held to the metadata like any other reading.
		if i := strings.LastIndex(whole, " by "); i > 0 {
			return provenReading(f, stated, whole[i+len(" by "):], whole[:i], folderAuthor)
		}
		return "", "", false
	}
	return provenReading(f, stated, whole, named, folderAuthor)
}

// statedTitlesOf is every title a file's metadata states, as comparison keys.
func statedTitlesOf(f scanner.MediaFile) map[string]bool {
	stated := map[string]bool{}
	for _, t := range statedForms(f) {
		for _, raw := range []string{
			t,
			// A series note in brackets after the title — "Drive (Romans Nationaux
			// 0.0)" — is not the title, and the title read without it is still
			// the file's own claim. Nor is a subtitle after "--":
			// "Journey to the Center of the Earth--Voyages Extraordinaires".
			trailingNote.ReplaceAllString(t, ""),
			strings.SplitN(t, "--", 2)[0],
			// Nor is a series position in front: some MOBIs call
			// themselves "Romans Nationaux 03 - Friend Fritz".
			seriesLead.ReplaceAllString(t, ""),
		} {
			for k := range grouping.StatedTitles(raw) {
				stated[k] = true
			}
		}
	}
	return stated
}

// statedForms is the title a file's metadata states, and the same title with
// its creator's name taken off the front when it leads with one. Calibre
// exports often call themselves "Green, Anna Katharine - The Leavenworth Case".
// Only a name the metadata itself credits comes off.
func statedForms(f scanner.MediaFile) []string {
	out := []string{f.Tags.Title}
	lead, rest, found := strings.Cut(f.Tags.Title, " - ")
	if rest = strings.TrimSpace(rest); found && rest != "" && len(f.Tags.Creators) > 0 &&
		agreesWithFolderAuthor(strings.TrimSpace(lead), f.Tags.Creators) {
		out = append(out, rest)
	}
	return out
}

// provenReading is one reading of a name, `named` as its author and `whole`
// as its title, held to what the file's metadata states.
func provenReading(f scanner.MediaFile, stated map[string]bool, named, whole, folderAuthor string) (author, title string, ok bool) {
	for _, t := range nameTitles(whole) {
		if k := grouping.NormalizeTitle(t); k != "" && stated[k] {
			title = t
			break
		}
	}
	if title == "" {
		title = cutShort(whole, statedForms(f))
	}
	if title == "" {
		return "", "", false
	}
	creators := f.Tags.Creators
	if named == "" {
		if folderAuthor == "" || (len(creators) > 0 && !agreesWithFolderAuthor(folderAuthor, creators)) {
			return "", "", false
		}
		return folderAuthor, title, true
	}
	if len(creators) == 0 {
		return "", "", false
	}
	folded := make([]string, len(creators))
	for i, c := range creators {
		folded[i] = grouping.FoldAccents(c)
	}
	// "Robert Louis Stevenson & Lloyd Osbourne": the folder is the first one the
	// metadata also credits. SplitPeople leaves "&" alone on purpose ("Full
	// Cast & Narrator"), but a file's name joins its authors with it. An
	// editor's "(ed)" is not part of the name.
	for _, n := range grouping.SplitPeople(strings.Split(named, " & ")) {
		n = strings.TrimSpace(editorMark.ReplaceAllString(n, ""))
		if agreesWithFolderAuthor(grouping.FoldAccents(n), folded) {
			return n, title, true
		}
	}
	// `Philippine Tales - Last Shot # Jose Rizal`, `Gothic Theatre -
	// Mercy # play by Frank Norris`: a name that leads with its
	// franchise says who wrote it in the packer's note, and the metadata's
	// spelling of that person is the folder.
	if note := packNote(f.Path); note != "" {
		for i, c := range folded {
			if agreesWithFolderAuthor(note, []string{c}) {
				return grouping.PersonDisplay(creators[i]), title, true
			}
		}
	}
	return "", "", false
}

// nameTitles is the title a name states, and its halves when a hyphen with no
// space before it joins a subtitle on: "A Columbus of Space-A Novel", "Barsoom
// 01-A Princess of Mars". Each is matched exactly against the metadata's
// titles, so a half can only ever name the book the metadata names.
//
// And with the article a shelf sorts past put back in front: "Great God Pan,
// The - Arthur Machen.mobi" is The Great God Pan.
func nameTitles(t string) []string {
	out := []string{t}
	if m := joinedSubtitle.FindStringSubmatch(t); m != nil {
		out = append(out, strings.TrimSpace(m[1]), strings.TrimSpace(m[2]))
	}
	if m := sortedArticle.FindStringSubmatch(t); m != nil {
		out = append(out, m[2]+" "+strings.TrimSpace(m[1]))
	}
	return out
}

// cutShort is the metadata's title when a name states only its beginning:
// some packs cut a MOBI's name at forty letters, "A Connecticut Yankee in
// King Arthur's Co - Mark Twain.mobi". grouping.BeginsTitle keeps
// "Dracula" from being read as "Dracula's Guest"; the title returned is the
// metadata's own, which the name only began.
func cutShort(named string, stated []string) string {
	for _, s := range stated {
		for _, t := range []string{strings.TrimSpace(trailingNote.ReplaceAllString(s, "")), s} {
			if grouping.BeginsTitle(named, t) {
				return t
			}
		}
	}
	return ""
}

// packNote is the person the packer's note after " #" names, with its
// decorations and its "play by" taken off; "" when there is none.
func packNote(p string) string {
	base := strings.TrimSuffix(filepath.Base(p), filepath.Ext(p))
	_, note, found := strings.Cut(base, " #")
	if !found {
		return ""
	}
	note = strings.TrimSpace(noteDecoration.ReplaceAllString(note, ""))
	note = strings.TrimSpace(notePrefix.ReplaceAllString(note, ""))
	return grouping.FoldAccents(note)
}

// releaseName is the author and title a file's own name states.
//
//	The Phoenix and the Carpet                                   — the title
//	E. Nesbit - The Phoenix and the Carpet                   — author, title
//	Jules Verne - Voyages Extraordinaires 02 - Journey to the Center of the Earth # (v5.0)
//	Arthur Quiller-Couch - [Cornish Tales 03] - Dead Man's Rock (retail) (epub)
//	Erckmann-Chatrian - [Romans Nationaux 1.1] The Bells - 2019
//
// What follows " # " is the packer's note, a trailing bracket or year is a
// decoration, and a leading [bracket] on a segment is its series. Of the
// segments left, the first is the author and the last the title; anything
// between is the series and its number.
func releaseName(p string) (author, title string) {
	base := strings.TrimSuffix(filepath.Base(p), filepath.Ext(p))
	base = grouping.StripSpareQualifier(base)
	if i := strings.Index(base, " #"); i >= 0 {
		base = base[:i]
	}
	base = strings.TrimSpace(base)
	for {
		next := strings.TrimSpace(trailingDecoration.ReplaceAllString(base, ""))
		if next == base || next == "" {
			break
		}
		// `An Author - 1899`: a year that is the only thing after the
		// author is the title.
		if strings.Contains(base, " - ") && !strings.Contains(next, " - ") && !strings.HasSuffix(base, ")") && !strings.HasSuffix(base, "]") {
			break
		}
		base = next
	}
	var segs []string
	for _, s := range strings.Split(base, " - ") {
		if s = strings.TrimSpace(leadingTag.ReplaceAllString(s, "")); s != "" {
			segs = append(segs, s)
		}
	}
	// "3 - Uncle Silas - Sheridan Le Fanu": a number in front is the book's place
	// in its series, not its author.
	if len(segs) >= 3 && seriesPlace.MatchString(segs[0]) {
		segs = segs[1:]
	}
	// Calibre's export names a book "Montgomery, L. M. - Anne of Green Gables 05 - Victory of
	// Eagles - Montgomery, L. M.": the author again at the end is not the
	// title.
	if len(segs) >= 3 && grouping.SamePerson(segs[0], segs[len(segs)-1]) {
		segs = segs[:len(segs)-1]
	}
	switch len(segs) {
	case 0:
		return "", ""
	case 1:
		return "", segs[0]
	}
	return segs[0], segs[len(segs)-1]
}

var (
	// "(retail)", "(epub)", "[Dramatized]", " - 2019" at the end of a name.
	trailingDecoration = regexp.MustCompile(`\s*(?:\([^()]*\)|\[[^\[\]]*\]|-\s*(?:1[89]|20)\d{2})\s*$`)
	// "[Romans Nationaux 1.1] " at the front of a segment.
	leadingTag = regexp.MustCompile(`^\[[^\]]*\]\s*`)
	// "(Romans Nationaux 0.0)" at the end of a stated title.
	trailingNote = regexp.MustCompile(`\s*\([^()]*\)\s*$`)
	// "Romans Nationaux 03 - " in front of a stated title: words, a number, a spaced dash.
	seriesLead = regexp.MustCompile(`^\S.*?\s\d+(?:\.\d+)?\s+-\s+`)
	// "Fear- Tales of Terror", "A Columbus of Space-A Novel".
	joinedSubtitle = regexp.MustCompile(`^(.*\S)-\s*(\S.*)$`)
	// "Ann Hale (ed)", "Sam Reed & Kit Lane (eds.)".
	editorMark = regexp.MustCompile(`(?i)\s*\(eds?\.?\)`)
	// "Great God Pan, The": an article moved to the end for sorting.
	sortedArticle = regexp.MustCompile(`(?i)^(.*\S),\s+(the|an?)$`)
	// "3", "1.5": a segment that is only a place in a series.
	seriesPlace = regexp.MustCompile(`^\d+(?:\.\d+)?$`)
	// "(v5.0)", "(retail)" anywhere in a note.
	noteDecoration = regexp.MustCompile(`\([^()]*\)`)
	// "play by Frank Norris", "as by Jack Martin".
	notePrefix = regexp.MustCompile(`(?i)^(?:play by|as by|by)\s+`)
)
