package catalog

import (
	"errors"
	"github.com/google/uuid"
	"testing"
)

func TestBatchLabelsInput(t *testing.T) {
	id := uuid.New()
	for _, tc := range []struct {
		ids         []uuid.UUID
		add, remove []string
	}{
		{nil, []string{"a"}, nil}, {[]uuid.UUID{id, id}, nil, []string{"b"}}, {[]uuid.UUID{id}, nil, nil}, {[]uuid.UUID{id}, make([]string, 51), nil}, {[]uuid.UUID{id}, nil, make([]string, 51)},
	} {
		n, err := new(Service).BatchUpdateLabels(t.Context(), uuid.New(), tc.ids, tc.add, tc.remove)
		if n != 0 || !errors.Is(err, ErrInvalidInput) {
			t.Fatal(n, err)
		}
	}
}
