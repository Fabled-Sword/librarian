package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
)

// PEN NAMES, AS THE PROVIDER STATES THEM.
//
// Hardcover keeps an author's other names on the author: Mark Twain
// (260331) lists "Samuel Langhorne Clemens" among fifteen. The name search
// already reads that list to recognise a hit, and threw it away; the record
// stored for an author found through one of our ISBNs never had it. So the
// enrichment run asks for it by id, for every author it has matched.

// AuthorNames is what one provider record says an author is called.
type AuthorNames struct {
	ID         string
	Name       string
	Alternates []string
	// Books is the record's book count, which the join's guard compares: a
	// pen name is claimed by the author who wrote more under every name.
	Books int
}

// authorNamesBatch bounds one request. The ids are a GraphQL list variable;
// a shelf of a few hundred authors is a handful of calls.
const authorNamesBatch = 100

const hardcoverAuthorNames = `query($ids:[Int!]!){ authors(where:{id:{_in:$ids}}){ id name alternate_names books_count } }`

// authorNamesEndpoint caches ONE AUTHOR per entry, keyed by their id.
//
// It was one entry per batch of a hundred, keyed by the batch: sorted ids cut
// into hundreds, so one newly matched author moved every batch after it and
// each of them missed. A shelf that brings in catalogue authors all day would
// re-ask a few hundred batches on every hourly run, and Hardcover's 5,000
// calls a day — shared with everything else the account does — would be gone
// by the afternoon. Keyed by
// author, a run asks only about the authors it has not asked about before.
const authorNamesEndpoint = "author/names"

// hardcoverAuthor is one author as Hardcover answers, and as it is cached.
type hardcoverAuthor struct {
	ID             int      `json:"id"`
	Name           string   `json:"name"`
	AlternateNames []string `json:"alternate_names"`
	BooksCount     int      `json:"books_count"`
}

func (a hardcoverAuthor) names() AuthorNames {
	return AuthorNames{
		ID: strconv.Itoa(a.ID), Name: strings.TrimSpace(a.Name),
		Alternates: a.AlternateNames, Books: a.BooksCount,
	}
}

// AuthorNames reads the names of each Hardcover author in ids. An id Hardcover
// does not answer for is left out; the caller treats a missing record as
// saying nothing.
func (c *Client) AuthorNames(ctx context.Context, ids []string) ([]AuthorNames, error) {
	var nums []int
	seen := map[int]bool{}
	for _, id := range ids {
		n, err := strconv.Atoi(strings.TrimSpace(id))
		if err != nil || n <= 0 || seen[n] {
			continue
		}
		seen[n] = true
		nums = append(nums, n)
	}
	sort.Ints(nums)

	// What the cache already knows, answer or remembered miss, is not asked.
	var out []AuthorNames
	var ask []int
	for _, n := range nums {
		cached, err := c.Q.GetProviderCache(ctx, dbq.GetProviderCacheParams{
			ProviderCode: "hardcover", Endpoint: authorNamesEndpoint, CacheKey: strconv.Itoa(n),
		})
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			ask = append(ask, n)
		case err != nil:
			return out, fmt.Errorf("read hardcover cache: %w", err)
		case cached.Payload != nil:
			var a hardcoverAuthor
			if err := json.Unmarshal(cached.Payload, &a); err != nil {
				ask = append(ask, n) // a row this code cannot read is asked again
				continue
			}
			out = append(out, a.names())
		}
	}

	for start := 0; start < len(ask); start += authorNamesBatch {
		batch := ask[start:min(start+authorNamesBatch, len(ask))]
		got, err := c.hardcoverAuthorNames(ctx, batch)
		if err != nil {
			return out, err
		}
		answered := map[int]bool{}
		for _, a := range got {
			answered[a.ID] = true
			out = append(out, a.names())
			payload, _ := json.Marshal(a)
			c.remember(ctx, authorNamesEndpoint, strconv.Itoa(a.ID), payload)
		}
		// Asked and not answered: a miss, on the short negative TTL.
		for _, n := range batch {
			if !answered[n] {
				c.remember(ctx, authorNamesEndpoint, strconv.Itoa(n), nil)
			}
		}
	}
	return out, nil
}

// remember stores one Hardcover answer under its own key. A write that fails
// costs one repeat question next run, as do's own write does.
func (c *Client) remember(ctx context.Context, endpoint, key string, payload []byte) {
	_, _ = c.Q.UpsertProviderCache(ctx, dbq.UpsertProviderCacheParams{
		ProviderCode: "hardcover", Endpoint: endpoint, CacheKey: key, Payload: payload,
	})
}

// hardcoverAuthorNames asks for one batch, past the request cache: the
// answers are cached per author above, and an entry for the batch would be
// a second copy nothing reads.
func (c *Client) hardcoverAuthorNames(ctx context.Context, ids []int) ([]hardcoverAuthor, error) {
	var r struct {
		Data struct {
			Authors []hardcoverAuthor `json:"authors"`
		} `json:"data"`
	}
	req := hardcoverRequest(authorNamesEndpoint, "", hardcoverAuthorNames, map[string]any{"ids": ids},
		func(body []byte) (bool, error) {
			if err := json.Unmarshal(body, &r); err != nil {
				return false, fmt.Errorf("decode: %w", err)
			}
			return len(r.Data.Authors) > 0, nil
		})
	req.nocache = true
	body, err := c.do(ctx, req)
	if err != nil || body == nil {
		return nil, err
	}
	return r.Data.Authors, nil
}
