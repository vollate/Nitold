package personal

import (
	"errors"
	"github.com/google/uuid"
	"testing"
)

func TestBatchPersonalInput(t *testing.T) {
	s := new(Service)
	user := uuid.New()
	ctx := t.Context()
	for _, bad := range [][]uuid.UUID{nil, {uuid.Nil}, {user, user}, make([]uuid.UUID, 201)} {
		if _, err := s.BatchSetFavorite(ctx, user, bad, false); !errors.Is(err, ErrInvalidInput) {
			t.Fatal(err)
		}
		if _, err := s.BatchSetReadStatus(ctx, user, bad, "read"); !errors.Is(err, ErrInvalidInput) {
			t.Fatal(err)
		}
	}
	for _, bad := range []string{"", "READ", "other"} {
		if _, err := s.BatchSetReadStatus(ctx, user, []uuid.UUID{uuid.New()}, bad); !errors.Is(err, ErrInvalidInput) {
			t.Fatal(err)
		}
	}
}
