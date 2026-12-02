package categories

import (
	"errors"
	"github.com/google/uuid"
	"quic-image/internal/catalog/readmodel"
	"testing"
)

func TestBatchSelectionBounds(t *testing.T) {
	ids := make([]uuid.UUID, 201)
	for i := range ids {
		ids[i] = uuid.New()
	}
	if !readmodel.ValidBatchIDs(ids[:200]) {
		t.Fatal("rejected full batch")
	}
	s := new(Service)
	for _, bad := range [][]uuid.UUID{nil, ids, {ids[0], ids[0]}, {uuid.Nil}} {
		if _, err := s.Memberships(t.Context(), uuid.New(), bad); !errors.Is(err, ErrInvalidInput) {
			t.Fatal(err)
		}
		if _, err := s.RemoveMembers(t.Context(), uuid.New(), uuid.New(), bad); !errors.Is(err, ErrInvalidInput) {
			t.Fatal(err)
		}
	}
}
