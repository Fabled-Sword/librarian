package enrich

import (
	"context"
	"errors"

	"github.com/Fabled-Sword/librarian/internal/providers"
)

// A book found by typing its name: the picker that links a book on the shelf
// to its Hardcover record by hand asks through here.

// BookSearcher is a provider that can search for books. *providers.Client
// satisfies it.
type BookSearcher interface {
	SearchBooks(ctx context.Context, q string, n int) ([]providers.BookHit, error)
}

// ErrNoBookSearch says no provider can search for books: none is configured,
// or the configured source cannot.
var ErrNoBookSearch = errors.New("enrich: no metadata provider can search for books")

// SearchBooks asks the metadata provider for books matching free text.
func (s *Service) SearchBooks(ctx context.Context, q string, n int) ([]providers.BookHit, error) {
	if s == nil || s.Catalogue == nil {
		return nil, ErrNoBookSearch
	}
	b, ok := s.Catalogue.(BookSearcher)
	if !ok {
		return nil, ErrNoBookSearch
	}
	return b.SearchBooks(ctx, q, n)
}
