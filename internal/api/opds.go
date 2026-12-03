package api

import (
	"context"
	"encoding/xml"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/pointer"
)

// The OPDS 1.2 catalogue: the shelf's ebooks as Atom feeds, for e-reader apps
// such as KOReader, Moon+ Reader and Thorium. An app is pointed at /api/opds and
// signs in with the reader's username and a read-only token (see
// auth.RequireReadingApp). Everything here is a read; downloads and covers are
// served under /api/opds too, so the app's sign-in reaches them.
//
// Navigation feeds list places to go (authors, series); acquisition feeds list
// books, each with a download link per file. Both kinds page with next and
// previous links. Ebooks only: an OPDS app reads, and an audiobook in its list
// would be a download it cannot open.

const (
	opdsRoot = "/api/opds"

	// The media types OPDS apps tell the two kinds of feed apart by.
	opdsNavigation  = "application/atom+xml;profile=opds-catalog;kind=navigation"
	opdsAcquisition = "application/atom+xml;profile=opds-catalog;kind=acquisition"
	openSearchType  = "application/opensearchdescription+xml"

	relAcquisition = "http://opds-spec.org/acquisition"
	relImage       = "http://opds-spec.org/image"
	relThumbnail   = "http://opds-spec.org/image/thumbnail"
	relSortNew     = "http://opds-spec.org/sort/new"

	// opdsPageSize is how many entries one page of a feed holds. Smaller than
	// the shelf's: an e-reader draws a list, often on a slow screen, and a
	// page of fifty is already several screens.
	opdsPageSize = 50
)

type opdsFeed struct {
	XMLName  xml.Name    `xml:"feed"`
	Xmlns    string      `xml:"xmlns,attr"`
	XmlnsDC  string      `xml:"xmlns:dc,attr"`
	ID       string      `xml:"id"`
	Title    string      `xml:"title"`
	Updated  string      `xml:"updated"`
	Author   *opdsPerson `xml:"author,omitempty"`
	Links    []opdsLink  `xml:"link"`
	Entries  []opdsEntry `xml:"entry"`
	feedKind string
}

type opdsPerson struct {
	Name string `xml:"name"`
}

type opdsLink struct {
	Rel   string `xml:"rel,attr,omitempty"`
	Href  string `xml:"href,attr"`
	Type  string `xml:"type,attr,omitempty"`
	Title string `xml:"title,attr,omitempty"`
}

type opdsText struct {
	Type string `xml:"type,attr"`
	Body string `xml:",chardata"`
}

type opdsEntry struct {
	Title    string       `xml:"title"`
	ID       string       `xml:"id"`
	Updated  string       `xml:"updated"`
	Authors  []opdsPerson `xml:"author"`
	Language string       `xml:"dc:language,omitempty"`
	Issued   string       `xml:"dc:issued,omitempty"`
	Content  *opdsText    `xml:"content,omitempty"`
	Links    []opdsLink   `xml:"link"`
}

// newFeed starts a feed of one kind: its own address, the way back to the
// start, and the search every feed offers.
func newFeed(kind, id, title, self string) *opdsFeed {
	return &opdsFeed{
		Xmlns:   "http://www.w3.org/2005/Atom",
		XmlnsDC: "http://purl.org/dc/terms/",
		ID:      "urn:fabledlibrarian:opds:" + id,
		Title:   title,
		Updated: time.Now().UTC().Format(time.RFC3339),
		Author:  &opdsPerson{Name: "Fabled Librarian"},
		Links: []opdsLink{
			{Rel: "self", Href: self, Type: kind},
			{Rel: "start", Href: opdsRoot, Type: opdsNavigation},
			{Rel: "search", Href: opdsRoot + "/opensearch.xml", Type: openSearchType},
		},
		feedKind: kind,
	}
}

// page adds the previous and next links of a paged feed: next only when this
// page was full, as there may be more.
func (f *opdsFeed) page(base string, page, got int) {
	at := func(n int) string {
		u, _ := url.Parse(base)
		q := u.Query()
		q.Set("page", strconv.Itoa(n))
		u.RawQuery = q.Encode()
		return u.String()
	}
	if page > 0 {
		f.Links = append(f.Links, opdsLink{Rel: "previous", Href: at(page - 1), Type: f.feedKind})
	}
	if got > opdsPageSize {
		f.Links = append(f.Links, opdsLink{Rel: "next", Href: at(page + 1), Type: f.feedKind})
	}
}

func writeFeed(w http.ResponseWriter, f *opdsFeed) {
	w.Header().Set("Content-Type", f.feedKind+";charset=utf-8")
	// A reader's own list: never cached by anything between the app and here.
	w.Header().Set("Cache-Control", "private, no-store")
	_, _ = w.Write([]byte(xml.Header))
	enc := xml.NewEncoder(w)
	enc.Indent("", "  ")
	_ = enc.Encode(f)
}

// navigation is one entry of a navigation feed: a place to go.
func navigation(id, title, href, kind, summary string) opdsEntry {
	e := opdsEntry{
		Title:   title,
		ID:      "urn:fabledlibrarian:opds:" + id,
		Updated: time.Now().UTC().Format(time.RFC3339),
		Links:   []opdsLink{{Rel: "subsection", Href: href, Type: kind}},
	}
	if summary != "" {
		e.Content = &opdsText{Type: "text", Body: summary}
	}
	return e
}

// handleOPDSRoot is where an app starts: the ways into the shelf.
func (s *service) handleOPDSRoot(w http.ResponseWriter, r *http.Request) {
	if _, ok := signedIn(w, r); !ok {
		return
	}
	f := newFeed(opdsNavigation, "root", "Fabled Librarian", opdsRoot)
	f.Entries = []opdsEntry{
		navigation("new", "New arrivals", opdsRoot+"/new", opdsAcquisition, "The ebooks added most recently."),
		navigation("books", "All books", opdsRoot+"/books", opdsAcquisition, "Every ebook you can read, by title."),
		navigation("authors", "Authors", opdsRoot+"/authors", opdsNavigation, "Ebooks by author."),
		navigation("series", "Series", opdsRoot+"/series", opdsNavigation, "Ebooks by series, in series order."),
	}
	f.Links = append(f.Links, opdsLink{Rel: relSortNew, Href: opdsRoot + "/new", Type: opdsAcquisition, Title: "New arrivals"})
	writeFeed(w, f)
}

// handleOPDSNew is the newest ebooks first.
func (s *service) handleOPDSNew(w http.ResponseWriter, r *http.Request) {
	s.opdsBooks(w, r, "new", "New arrivals", opdsRoot+"/new", dbq.ListOPDSBooksParams{Sort: "added"})
}

// handleOPDSBooks is every ebook, by title.
func (s *service) handleOPDSBooks(w http.ResponseWriter, r *http.Request) {
	s.opdsBooks(w, r, "books", "All books", opdsRoot+"/books", dbq.ListOPDSBooksParams{})
}

// handleOPDSSearch is the books whose title or author contains ?q.
func (s *service) handleOPDSSearch(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	self := opdsRoot + "/search?q=" + url.QueryEscape(q)
	s.opdsBooks(w, r, "search:"+q, "Search: "+q, self, dbq.ListOPDSBooksParams{Query: q})
}

// handleOPDSAuthorBooks is one author's ebooks, by title.
func (s *service) handleOPDSAuthorBooks(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	id, ok := pathUUID(w, r, "personID", "No such author.")
	if !ok {
		return
	}
	name, err := s.q.GetOPDSAuthorName(r.Context(), dbq.GetOPDSAuthorNameParams{PersonID: id, UserID: user.ID})
	if s.queryFailed(w, r, err, "No such author.", "api: opds author") {
		return
	}
	key := db.UUIDString(id)
	s.opdsBooks(w, r, "author:"+key, name, opdsRoot+"/authors/"+key, dbq.ListOPDSBooksParams{PersonID: id})
}

// opdsBooks answers one page of an acquisition feed from ListOPDSBooks, with
// the reader and page filled into params.
func (s *service) opdsBooks(w http.ResponseWriter, r *http.Request, id, title, self string, params dbq.ListOPDSBooksParams) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	page, ok := pageNumber(w, r)
	if !ok {
		return
	}
	params.UserID = user.ID
	params.PageOffset = int32(page * opdsPageSize)
	params.PageLimit = opdsPageSize + 1
	rows, err := s.q.ListOPDSBooks(r.Context(), params)
	if err != nil {
		s.queryFailed(w, r, err, "", "api: opds books")
		return
	}
	books := make([]opdsBook, 0, len(rows))
	for _, row := range rows {
		books = append(books, opdsBook{row.Edition, row.DisplayTitle, row.WorkDescription, row.WorkPublished})
	}
	f := newFeed(opdsAcquisition, id, title, self)
	f.Entries = s.opdsEntries(r, user.ID, books)
	f.page(self, page, len(rows))
	writeFeed(w, f)
}

// handleOPDSSeriesBooks is one series' ebooks, in series order.
func (s *service) handleOPDSSeriesBooks(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	id, ok := pathUUID(w, r, "seriesID", "No such series.")
	if !ok {
		return
	}
	page, ok := pageNumber(w, r)
	if !ok {
		return
	}
	name, err := s.q.GetOPDSSeriesName(r.Context(), dbq.GetOPDSSeriesNameParams{SeriesID: id, UserID: user.ID})
	if s.queryFailed(w, r, err, "No such series.", "api: opds series") {
		return
	}
	rows, err := s.q.ListOPDSSeriesBooks(r.Context(), dbq.ListOPDSSeriesBooksParams{
		UserID: user.ID, SeriesID: id,
		PageOffset: int32(page * opdsPageSize), PageLimit: opdsPageSize + 1,
	})
	if err != nil {
		s.queryFailed(w, r, err, "", "api: opds series books")
		return
	}
	books := make([]opdsBook, 0, len(rows))
	for _, row := range rows {
		books = append(books, opdsBook{row.Edition, row.DisplayTitle, row.WorkDescription, row.WorkPublished})
	}
	key := db.UUIDString(id)
	self := opdsRoot + "/series/" + key
	f := newFeed(opdsAcquisition, "series:"+key, name, self)
	f.Entries = s.opdsEntries(r, user.ID, books)
	// A series' place in its name: "3. The Sign of the Four" reads as the
	// order on a list that has no other way to show it.
	for i, row := range rows {
		if i < len(f.Entries) && row.Position != "" {
			f.Entries[i].Title = row.Position + ". " + f.Entries[i].Title
		}
	}
	f.page(self, page, len(rows))
	writeFeed(w, f)
}

// handleOPDSAuthors lists the authors of the reader's ebooks.
func (s *service) handleOPDSAuthors(w http.ResponseWriter, r *http.Request) {
	opdsNames(s, w, r, "authors", "author", "Authors", s.q.ListOPDSAuthors,
		func(user pgtype.UUID, offset, limit int32) dbq.ListOPDSAuthorsParams {
			return dbq.ListOPDSAuthorsParams{UserID: user, PageOffset: offset, PageLimit: limit}
		})
}

// handleOPDSSeries lists the series the reader's ebooks are in.
func (s *service) handleOPDSSeries(w http.ResponseWriter, r *http.Request) {
	opdsNames(s, w, r, "series", "series", "Series", s.q.ListOPDSSeries,
		func(user pgtype.UUID, offset, limit int32) dbq.ListOPDSSeriesParams {
			return dbq.ListOPDSSeriesParams{UserID: user, PageOffset: offset, PageLimit: limit}
		})
}

// opdsName is one row of a list of names: an author or a series.
type opdsName struct {
	ID   pgtype.UUID
	Name string
}

// opdsNames answers one page of a navigation feed of names, each opening the
// acquisition feed at /opds/<list>/<id>: the reader's authors, or their
// series.
func opdsNames[P any, R ~struct {
	ID   pgtype.UUID
	Name string
}](s *service, w http.ResponseWriter, r *http.Request, list, entry, title string,
	read func(context.Context, P) ([]R, error), params func(user pgtype.UUID, offset, limit int32) P) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	page, ok := pageNumber(w, r)
	if !ok {
		return
	}
	rows, err := read(r.Context(), params(user.ID, int32(page*opdsPageSize), opdsPageSize+1))
	if err != nil {
		s.queryFailed(w, r, err, "", "api: opds "+list)
		return
	}
	self := opdsRoot + "/" + list
	f := newFeed(opdsNavigation, list, title, self)
	for _, row := range rows[:min(len(rows), opdsPageSize)] {
		n := opdsName(row)
		key := db.UUIDString(n.ID)
		f.Entries = append(f.Entries, navigation(entry+":"+key, n.Name, self+"/"+key, opdsAcquisition, ""))
	}
	f.page(self, page, len(rows))
	writeFeed(w, f)
}

// handleOPDSOpenSearch describes the search, so an app can offer a search box.
func (s *service) handleOPDSOpenSearch(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", openSearchType+";charset=utf-8")
	_, _ = w.Write([]byte(xml.Header + `<OpenSearchDescription xmlns="http://a9.com/-/spec/opensearch/1.1/">
  <ShortName>Fabled Librarian</ShortName>
  <Description>Search your ebooks by title or author.</Description>
  <InputEncoding>UTF-8</InputEncoding>
  <OutputEncoding>UTF-8</OutputEncoding>
  <Url type="` + opdsAcquisition + `" template="` + opdsRoot + `/search?q={searchTerms}"/>
</OpenSearchDescription>
`))
}

// opdsBook is one ebook as the feed queries return it.
type opdsBook struct {
	edition     dbq.Edition
	title       string
	description *string
	published   pgtype.Date
}

// opdsEntries turns one page of ebooks into feed entries: the shelf's own
// card for each (bylines and covers, each one statement for the page), and
// every content file as a download. A page holds at most opdsPageSize; the
// one extra row a query fetched only says there is a next page.
func (s *service) opdsEntries(r *http.Request, userID pgtype.UUID, rows []opdsBook) []opdsEntry {
	rows = rows[:min(len(rows), opdsPageSize)]
	if len(rows) == 0 {
		return nil
	}
	cards := make([]book, len(rows))
	ids := make([]pgtype.UUID, len(rows))
	for i, row := range rows {
		cards[i] = bookFrom(row.edition, row.title)
		ids[i] = row.edition.ID
	}
	s.fillCards(r.Context(), userID, cards)

	files, err := s.q.ListOPDSFiles(r.Context(), dbq.ListOPDSFilesParams{UserID: userID, EditionIds: ids})
	if err != nil {
		// Best-effort, as the bylines are: the list without download links
		// still says what is on the shelf.
		s.logger.Warn("api: opds files for page", "books", len(rows), "err", err)
	}
	downloads := make(map[string][]opdsLink, len(rows))
	for _, f := range files {
		k := db.UUIDString(f.EditionID)
		downloads[k] = append(downloads[k], opdsLink{
			Rel:   relAcquisition,
			Href:  opdsRoot + "/media/" + db.UUIDString(f.ID) + "/download",
			Type:  ebookType(f.Container, f.CurrentPath),
			Title: containerLabel(f.CurrentPath),
		})
	}

	out := make([]opdsEntry, 0, len(rows))
	for i, row := range rows {
		c := cards[i]
		e := opdsEntry{
			Title:    c.Title,
			ID:       "urn:uuid:" + c.ID,
			Updated:  stamp(row.edition.UpdatedAt),
			Language: pointer.Val(row.edition.Language),
		}
		for _, a := range c.Authors {
			e.Authors = append(e.Authors, opdsPerson{Name: a})
		}
		if d := row.edition.ReleaseDate; d.Valid {
			e.Issued = dateOnly(d)
		} else if row.published.Valid {
			e.Issued = dateOnly(row.published)
		}
		if desc := strings.TrimSpace(pointer.Val(row.description)); desc != "" {
			e.Content = &opdsText{Type: "text", Body: desc}
		}
		// No type on a cover: a picture may be JPEG, PNG or WebP, and the
		// asset answers with its own Content-Type.
		if cover := opdsAsset(c.CoverURL); cover != "" {
			e.Links = append(e.Links,
				opdsLink{Rel: relImage, Href: cover},
				opdsLink{Rel: relThumbnail, Href: cover})
		}
		e.Links = append(e.Links, downloads[c.ID]...)
		out = append(out, e)
	}
	return out
}

// opdsAsset moves a cover's address under /api/opds, where the app's
// sign-in reaches it.
func opdsAsset(u string) string {
	if rest, ok := strings.CutPrefix(u, "/api/assets/"); ok {
		return opdsRoot + "/assets/" + rest
	}
	return ""
}

// ebookType is the media type an app chooses a download by. Unknown is
// application/octet-stream rather than nothing: an acquisition link without a
// type is one some apps will not offer.
func ebookType(container *string, path string) string {
	if t := mediaType(container, path); t != "" && !strings.HasPrefix(t, "audio/") {
		return t
	}
	return "application/octet-stream"
}
