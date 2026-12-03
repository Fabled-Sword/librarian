package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"strings"
	"time"

	"github.com/Fabled-Sword/librarian/internal/courtesy"
)

// ---------- talking to Hardcover as a reader ----------
//
// Everything else in this package asks Hardcover questions with the
// instance's metadata key, cached and paced for the whole server. A reader's
// own account is none of that:
//
//   - the token is theirs, passed in per call, and the instance key is never
//     sent on their behalf (nor theirs on the instance's);
//   - nothing is cached — the answer is about their library, which changes;
//   - a refusal is not recorded in the provider status: one reader's expired
//     token is not Hardcover being down, and must not read as it on the
//     providers page.
//
// Hardcover says a bad token with 401 `invalid_token` and a missing scope with
// 403 `insufficient_scope`; both are ErrHardcoverRefused, which
// the caller turns into "re-link needed".

// ErrHardcoverRefused is Hardcover declining a reader's token: expired,
// revoked, reset, or short of a scope. The reader's to fix, not an outage.
var ErrHardcoverRefused = errors.New("hardcover refused the token")

// ErrHardcoverScope is the one refusal that is about a scope the token lacks
// (403 insufficient_scope), not the token. It is ALSO ErrHardcoverRefused, so
// every caller that treats a refusal as "link again" still does; a caller
// asking for something optional — a review — checks for it first.
var ErrHardcoverScope = errors.New("hardcover: the sign-in does not allow this")

// HardcoverUser is who a token belongs to.
type HardcoverUser struct {
	ID       int
	Username string
}

// hardcoverMe asks who the token is. `me` is a LIST of users.
const hardcoverMe = `query { me { id username } }`

// HardcoverMe is the Hardcover user a reader's token belongs to — the check
// made when they link, and again whenever they ask.
func (c *Client) HardcoverMe(ctx context.Context, token string) (HardcoverUser, error) {
	var r struct {
		Me []struct {
			ID       int    `json:"id"`
			Username string `json:"username"`
		} `json:"me"`
	}
	if err := c.HardcoverAs(ctx, token, hardcoverMe, nil, &r); err != nil {
		return HardcoverUser{}, err
	}
	if len(r.Me) == 0 || r.Me[0].ID == 0 {
		// Accepted, yet belonging to nobody: not a token we can act as.
		return HardcoverUser{}, fmt.Errorf("%w: it names no Hardcover user", ErrHardcoverRefused)
	}
	return HardcoverUser{ID: r.Me[0].ID, Username: r.Me[0].Username}, nil
}

// HardcoverAs runs one GraphQL request as the reader whose token this is, and
// decodes its `data` into out.
//
// Only the provider row's address and timeout are used. It is asked for even
// when the instance has no metadata key: a reader's account does not need one.
// It is refused when the operator has switched Hardcover off.
func (c *Client) HardcoverAs(ctx context.Context, token, query string, vars map[string]any, out any) error {
	token = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(token), "Bearer "))
	if token == "" {
		return fmt.Errorf("%w: no token", ErrHardcoverRefused)
	}
	p, err := c.Q.GetProvider(ctx, "hardcover")
	if err != nil || !p.Enabled || p.BaseUrl == "" {
		return ErrUnconfigured
	}

	callCtx, cancel := context.WithTimeout(ctx, time.Duration(max(p.TimeoutMs, 1000))*time.Millisecond)
	defer cancel()
	payload, _ := json.Marshal(map[string]any{"query": query, "variables": vars})
	req, err := http.NewRequestWithContext(callCtx, http.MethodPost, p.BaseUrl, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("build hardcover request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("User-Agent", UserAgent)

	resp, err := c.sendAsReader(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	c.countReader(ctx, resp.StatusCode)
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return fmt.Errorf("%w: hardcover: read body: %v", ErrUnreachable, err)
	}

	switch {
	case resp.StatusCode == http.StatusTooManyRequests:
		return c.readerRest(resp.Header)
	case resp.StatusCode == http.StatusForbidden && strings.Contains(string(body), "insufficient_scope"):
		return fmt.Errorf("%w: %w: %s", ErrHardcoverRefused, ErrHardcoverScope, hardcoverAuthReason(body, resp.StatusCode))
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return fmt.Errorf("%w: %s", ErrHardcoverRefused, hardcoverAuthReason(body, resp.StatusCode))
	case resp.StatusCode < 200 || resp.StatusCode >= 300:
		return c.restingAfter(req.URL.Host, fmt.Errorf("%w: hardcover: HTTP %d", ErrUnreachable, resp.StatusCode))
	}

	var r struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Message    string `json:"message"`
			Extensions struct {
				Code string `json:"code"`
			} `json:"extensions"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return fmt.Errorf("%w: hardcover: decode: %v", ErrUnreachable, err)
	}
	if len(r.Errors) > 0 {
		e := r.Errors[0]
		// GraphQL can answer 200 and still refuse the caller.
		if strings.Contains(e.Extensions.Code, "access-denied") || strings.Contains(e.Extensions.Code, "invalid-jwt") ||
			strings.Contains(strings.ToLower(e.Message), "token") {
			return fmt.Errorf("%w: %s", ErrHardcoverRefused, e.Message)
		}
		return fmt.Errorf("hardcover: graphql: %s", e.Message)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(r.Data, out); err != nil {
		return fmt.Errorf("hardcover: decode data: %w", err)
	}
	return nil
}

// hardcoverAuthReason is Hardcover's own word for a refusal, or the status.
func hardcoverAuthReason(body []byte, status int) string {
	var e struct {
		Error       string `json:"error"`
		Description string `json:"error_description"`
	}
	if json.Unmarshal(body, &e) == nil {
		switch {
		case e.Description != "":
			return e.Description
		case e.Error != "":
			return e.Error
		}
	}
	return fmt.Sprintf("HTTP %d", status)
}

// ---------- a reader's status on a book ----------
//
// Hardcover keeps a reader's status on the BOOK as a user_book, with the
// edition they read optional beside it. Statuses: 1 want to read,
// 2 currently reading, 3 read, 4 paused, 5 did not finish.
//
// Whether inserting a book the reader already holds errors or upserts is not
// documented, so the row is always looked up first and updated if it exists.
// The lookup is also what makes a resend change nothing: a status Hardcover
// already holds is not sent again.

// Hardcover statuses Librarian sends.
const (
	HardcoverStatusReading = 2
	HardcoverStatusRead    = 3
	HardcoverStatusDNF     = 5
)

// HardcoverUserBook is a reader's row for one book on Hardcover.
type HardcoverUserBook struct {
	ID        int
	StatusID  int
	EditionID int
	// Rating is theirs on Hardcover, in half stars; 0 is none.
	Rating float64
}

const hardcoverUserBookQuery = `query ($u: Int!, $b: Int!) {
  user_books(where: {user_id: {_eq: $u}, book_id: {_eq: $b}}, limit: 1) { id status_id edition_id rating }
}`

// HardcoverUserBookFor is the reader's row for a book, if they have one.
func (c *Client) HardcoverUserBookFor(ctx context.Context, token string, hcUserID, bookID int) (HardcoverUserBook, bool, error) {
	var r struct {
		UserBooks []struct {
			ID        int      `json:"id"`
			StatusID  *int     `json:"status_id"`
			EditionID *int     `json:"edition_id"`
			Rating    *float64 `json:"rating"`
		} `json:"user_books"`
	}
	if err := c.HardcoverAs(ctx, token, hardcoverUserBookQuery, map[string]any{"u": hcUserID, "b": bookID}, &r); err != nil {
		return HardcoverUserBook{}, false, err
	}
	if len(r.UserBooks) == 0 {
		return HardcoverUserBook{}, false, nil
	}
	ub := HardcoverUserBook{ID: r.UserBooks[0].ID}
	if r.UserBooks[0].StatusID != nil {
		ub.StatusID = *r.UserBooks[0].StatusID
	}
	if r.UserBooks[0].EditionID != nil {
		ub.EditionID = *r.UserBooks[0].EditionID
	}
	if r.UserBooks[0].Rating != nil {
		ub.Rating = *r.UserBooks[0].Rating
	}
	return ub, true, nil
}

const (
	hardcoverInsertUserBook = `mutation ($o: UserBookCreateInput!) { insert_user_book(object: $o) { id error } }`
	hardcoverUpdateUserBook = `mutation ($id: Int!, $o: UserBookUpdateInput!) { update_user_book(id: $id, object: $o) { id error } }`
)

// HardcoverSetStatus writes a reader's status for a book: an update of their
// existing row when userBookID is set, otherwise a new one. The edition goes
// with it when known, so their Hardcover shows the copy they actually read.
// It answers the row's id.
func (c *Client) HardcoverSetStatus(ctx context.Context, token string, userBookID, bookID, editionID, statusID int) (int, error) {
	object := map[string]any{"status_id": statusID}
	if editionID > 0 {
		object["edition_id"] = editionID
	}
	return c.HardcoverWriteUserBook(ctx, token, userBookID, bookID, object)
}

// hardcoverMutationID runs an insert or update and answers the id of the row
// it wrote. Hardcover reports a refused write as an error string inside a
// 200, not as a GraphQL error, so each of the three shapes is said apart.
func (c *Client) hardcoverMutationID(ctx context.Context, token, query string, vars map[string]any, field string) (int, error) {
	var r map[string]*struct {
		ID    *int   `json:"id"`
		Error string `json:"error"`
	}
	if err := c.HardcoverAs(ctx, token, query, vars, &r); err != nil {
		return 0, err
	}
	res := r[field]
	switch {
	case res == nil:
		return 0, fmt.Errorf("hardcover: %s answered nothing", field)
	case res.Error != "":
		return 0, fmt.Errorf("hardcover: %s", res.Error)
	case res.ID == nil || *res.ID == 0:
		return 0, fmt.Errorf("hardcover: %s answered no id", field)
	}
	return *res.ID, nil
}

// HardcoverWriteUserBook writes fields of the reader's row for a book — an
// update when userBookID is set, else a new row for bookID — and answers the
// row's id. The rating and review sender names its own fields: a nil
// value is sent as null, which takes it back; a field left out is left alone.
func (c *Client) HardcoverWriteUserBook(ctx context.Context, token string, userBookID, bookID int, object map[string]any) (int, error) {
	var (
		query string
		vars  map[string]any
		field string
	)
	if userBookID > 0 {
		query, vars, field = hardcoverUpdateUserBook, map[string]any{"id": userBookID, "o": object}, "update_user_book"
	} else {
		object = maps.Clone(object)
		object["book_id"] = bookID
		query, vars, field = hardcoverInsertUserBook, map[string]any{"o": object}, "insert_user_book"
	}
	return c.hardcoverMutationID(ctx, token, query, vars, field)
}

const hardcoverUserReviewQuery = `query ($id: Int!) {
  user_books(where: {id: {_eq: $id}}, limit: 1) { review_markdown }
}`

// HardcoverUserReview is the review on the reader's row, ” when none. Asked
// apart from HardcoverUserBookFor so that a grant which may not read reviews
// costs the review, never the status sends.
func (c *Client) HardcoverUserReview(ctx context.Context, token string, userBookID int) (string, error) {
	var r struct {
		UserBooks []struct {
			Review *string `json:"review_markdown"`
		} `json:"user_books"`
	}
	if err := c.HardcoverAs(ctx, token, hardcoverUserReviewQuery, map[string]any{"id": userBookID}, &r); err != nil {
		return "", err
	}
	if len(r.UserBooks) == 0 || r.UserBooks[0].Review == nil {
		return "", nil
	}
	return *r.UserBooks[0].Review, nil
}

// ---------- a reader's progress on a book ----------
//
// Progress lives on a user_book_read — one read-through of the book — as
// progress_seconds for audio and progress_pages for text. The
// read in progress is the newest one with no finished_at; with none, a new
// one is started. Shapes from the live schema's introspection:
// insert_user_book_read(user_book_id, user_book_read: DatesReadInput) and
// update_user_book_read(id, object: DatesReadInput), both answering {id error}.

// HardcoverRead is the read-through a reader has in progress.
type HardcoverRead struct {
	ID              int
	ProgressSeconds int
	ProgressPages   int
}

const hardcoverOpenReadQuery = `query ($ub: Int!) {
  user_book_reads(where: {user_book_id: {_eq: $ub}, finished_at: {_is_null: true}}, order_by: {id: desc}, limit: 1) {
    id progress_seconds progress_pages
  }
}`

// HardcoverOpenRead is the reader's unfinished read of a book, if any.
func (c *Client) HardcoverOpenRead(ctx context.Context, token string, userBookID int) (HardcoverRead, bool, error) {
	var r struct {
		Reads []struct {
			ID              int  `json:"id"`
			ProgressSeconds *int `json:"progress_seconds"`
			ProgressPages   *int `json:"progress_pages"`
		} `json:"user_book_reads"`
	}
	if err := c.HardcoverAs(ctx, token, hardcoverOpenReadQuery, map[string]any{"ub": userBookID}, &r); err != nil {
		return HardcoverRead{}, false, err
	}
	if len(r.Reads) == 0 {
		return HardcoverRead{}, false, nil
	}
	read := HardcoverRead{ID: r.Reads[0].ID}
	if r.Reads[0].ProgressSeconds != nil {
		read.ProgressSeconds = *r.Reads[0].ProgressSeconds
	}
	if r.Reads[0].ProgressPages != nil {
		read.ProgressPages = *r.Reads[0].ProgressPages
	}
	return read, true, nil
}

const hardcoverEditionPagesQuery = `query ($id: Int!) { editions(where: {id: {_eq: $id}}, limit: 1) { pages } }`

// HardcoverEditionPages is how many pages Hardcover gives an edition, 0 when
// it does not say. Text progress is sent in pages, so it is the scale a
// percentage is turned into.
func (c *Client) HardcoverEditionPages(ctx context.Context, token string, editionID int) (int, error) {
	var r struct {
		Editions []struct {
			Pages *int `json:"pages"`
		} `json:"editions"`
	}
	if err := c.HardcoverAs(ctx, token, hardcoverEditionPagesQuery, map[string]any{"id": editionID}, &r); err != nil {
		return 0, err
	}
	if len(r.Editions) == 0 || r.Editions[0].Pages == nil {
		return 0, nil
	}
	return *r.Editions[0].Pages, nil
}

// ---------- a reader's shelves, read back ----------

// HardcoverShelfBook is one book on a reader's Hardcover.
type HardcoverShelfBook struct {
	UserBookID int
	BookID     int
	EditionID  int
	StatusID   int
	Title      string
	// Rating is theirs, in half stars; 0 is none.
	Rating float64
}

// hardcoverShelfQuery reads one page of a reader's books with a status Librarian
// shows: 1 Want to Read through 5 Did Not Finish. 6 Ignored is theirs alone.
// One top-level field, so one request against their per-user budget.
const hardcoverShelfQuery = `query ($u: Int!, $l: Int!, $after: Int!) {
  user_books(where: {user_id: {_eq: $u}, status_id: {_in: [1, 2, 3, 4, 5]}, id: {_gt: $after}},
             order_by: {id: asc}, limit: $l) {
    id book_id edition_id status_id rating book { title }
  }
}`

// HardcoverShelf is one page of a reader's Hardcover books: those whose row id
// is above after, in id order. A KEYSET, not an offset — a book the reader
// removes while the pull pages would shift every later row back by one under
// an offset, and the one it slid past would be dropped as gone.
func (c *Client) HardcoverShelf(ctx context.Context, token string, hcUserID, after, limit int) ([]HardcoverShelfBook, error) {
	var r struct {
		UserBooks []struct {
			ID        int      `json:"id"`
			BookID    int      `json:"book_id"`
			EditionID *int     `json:"edition_id"`
			StatusID  *int     `json:"status_id"`
			Rating    *float64 `json:"rating"`
			Book      *struct {
				Title string `json:"title"`
			} `json:"book"`
		} `json:"user_books"`
	}
	if err := c.HardcoverAs(ctx, token, hardcoverShelfQuery,
		map[string]any{"u": hcUserID, "l": limit, "after": after}, &r); err != nil {
		return nil, err
	}
	out := make([]HardcoverShelfBook, 0, len(r.UserBooks))
	for _, ub := range r.UserBooks {
		// Every row is kept, even one that names nothing, so the caller's
		// keyset moves past it and a short page means the end.
		b := HardcoverShelfBook{UserBookID: ub.ID, BookID: ub.BookID}
		if ub.StatusID != nil {
			b.StatusID = *ub.StatusID
		}
		if ub.EditionID != nil {
			b.EditionID = *ub.EditionID
		}
		if ub.Rating != nil {
			b.Rating = *ub.Rating
		}
		if ub.Book != nil {
			b.Title = ub.Book.Title
		}
		out = append(out, b)
	}
	return out, nil
}

const (
	hardcoverInsertRead = `mutation ($ub: Int!, $r: DatesReadInput!) { insert_user_book_read(user_book_id: $ub, user_book_read: $r) { id error } }`
	hardcoverUpdateRead = `mutation ($id: Int!, $r: DatesReadInput!) { update_user_book_read(id: $id, object: $r) { id error } }`
)

// HardcoverReadProgress is one progress to write: seconds for audio, pages for
// text — exactly one of them set.
type HardcoverReadProgress struct {
	Seconds *int
	Pages   *int
}

// HardcoverSetProgress writes progress to the read in progress, or starts a
// read (today) when readID is 0. It answers the read's id.
func (c *Client) HardcoverSetProgress(ctx context.Context, token string, userBookID, readID, editionID int, p HardcoverReadProgress, today string) (int, error) {
	read := map[string]any{}
	if p.Seconds != nil {
		read["progress_seconds"] = *p.Seconds
	}
	if p.Pages != nil {
		read["progress_pages"] = *p.Pages
	}
	if editionID > 0 {
		read["edition_id"] = editionID
	}
	var (
		query string
		vars  map[string]any
		field string
	)
	if readID > 0 {
		query, vars, field = hardcoverUpdateRead, map[string]any{"id": readID, "r": read}, "update_user_book_read"
	} else {
		read["started_at"] = today
		query, vars, field = hardcoverInsertRead, map[string]any{"ub": userBookID, "r": read}, "insert_user_book_read"
	}
	id, err := c.hardcoverMutationID(ctx, token, query, vars, field)
	if err != nil {
		return 0, err
	}
	if readID == 0 && (p.Seconds != nil || p.Pages != nil) {
		// A NEW READ TAKES ITS DATES AND DROPS ITS PROGRESS: a read started by
		// an insert holds no progress_seconds although Librarian sent some,
		// while one moved on by updates holds it. So the progress is set again
		// on the read just made. A failure here leaves a read without progress,
		// which the next send finds as the open read and updates.
		return c.HardcoverSetProgress(ctx, token, userBookID, id, editionID, p, today)
	}
	return id, nil
}

// ---------- a reader's reading goal ----------

// HardcoverGoal is one of a reader's reading goals: so many books (or pages,
// or hours — metric) between two dates, and how far along Hardcover counts
// them. Books finished here count toward it through the status sync.
type HardcoverGoal struct {
	ID          int     `json:"id"`
	Goal        int     `json:"goal"`
	Metric      string  `json:"metric"`
	Progress    float64 `json:"progress"`
	StartDate   string  `json:"start_date"`
	EndDate     string  `json:"end_date"`
	Description string  `json:"description"`
	State       string  `json:"state"`
}

// hardcoverGoalsQuery is the reader's goals that are not archived, the latest
// first. Shape as read live: {goal 2, metric "book", progress 13.0,
// start_date "2026-01-01", end_date "2026-12-31", state "active"}.
const hardcoverGoalsQuery = `query ($u: Int!) {
  goals(where: {user_id: {_eq: $u}, archived: {_eq: false}}, order_by: {end_date: desc}, limit: 5) {
    id goal metric progress start_date end_date description state
  }
}`

// HardcoverGoals is the reader's reading goals. Needs read:goals: without it
// the error is ErrHardcoverScope, which the caller says rather than treating
// the sign-in as refused.
func (c *Client) HardcoverGoals(ctx context.Context, token string, hcUserID int) ([]HardcoverGoal, error) {
	var r struct {
		Goals []HardcoverGoal `json:"goals"`
	}
	if err := c.HardcoverAs(ctx, token, hardcoverGoalsQuery, map[string]any{"u": hcUserID}, &r); err != nil {
		return nil, err
	}
	return r.Goals, nil
}

// sendAsReader sends a request made with a reader's own token. It
// takes its turn in Hardcover's lane with the instance key's calls, because
// the host carries them all: at most a call a second, so no reader's token
// comes near Hardcover's 60 a minute per user.
//
// A 429 here is the READER's quota, which is theirs alone, so it does not
// rest the host for everybody else: readerRest says how long this reader
// waits instead. No answer, or a 5xx, is the host straining and rests it.
func (c *Client) sendAsReader(req *http.Request) (*http.Response, error) {
	done, err := c.Lanes.Take(req.Context(), req.URL.Host)
	if err != nil {
		return nil, fmt.Errorf("%w: hardcover: %w", ErrUnreachable, err)
	}
	httpc := c.HTTP
	if httpc == nil {
		httpc = http.DefaultClient
	}
	resp, err := httpc.Do(req)
	a := courtesy.Judge(resp, err)
	if resp != nil && resp.StatusCode == http.StatusTooManyRequests {
		a = courtesy.Answer{}
	}
	done(a)
	if err != nil {
		return nil, c.restingAfter(req.URL.Host, fmt.Errorf("%w: hardcover: %v", ErrUnreachable, err))
	}
	return resp, nil
}

// readerRest is a reader's 429 as an error that says until when, so a send
// waits that long without counting it as a failed try. A minute when
// Hardcover did not say: its limit is per minute.
func (c *Client) readerRest(h http.Header) error {
	d := courtesy.RetryAfter(h, c.now())
	if d <= 0 {
		d = time.Minute
	}
	return fmt.Errorf("%w: hardcover: %w", ErrUnreachable, &courtesy.Resting{
		Host: "this reader's Hardcover account", Until: c.now().Add(d),
		Why: "asked to be left alone (HTTP 429)",
	})
}

// restingAfter adds the host's rest to the error from an answer that
// strained it, so a caller can put the work back for when the rest ends.
func (c *Client) restingAfter(host string, err error) error {
	if r, ok := c.Lanes.Resting()[strings.ToLower(host)]; ok {
		return fmt.Errorf("%w: %w", err, &r)
	}
	return err
}
