package personal

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"nitold/internal/authz"
)

func TestProgressValidation(t *testing.T) {
	for _, c := range []struct {
		p, count int
		offset   float64
		version  int64
		valid    bool
	}{{1, 1, 0, 1, true}, {2, 2, 1, 5, true}, {0, 1, 0, 1, false}, {3, 2, 0, 1, false}, {1, 2, .5, 0, false}, {1, 1, -.01, 1, false}, {1, 1, 1.01, 1, false}, {1, 1, math.NaN(), 1, false}, {1, 1, math.Inf(1), 1, false}} {
		err := validateProgress(c.p, c.count, c.offset, c.version)
		if (err == nil) != c.valid || err != nil && !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%+v -> %v", c, err)
		}
	}
}
func TestReadStatus(t *testing.T) {
	for _, s := range []string{"unread", "in_progress", "read"} {
		if !validStatus(s) {
			t.Fatal(s)
		}
	}
	for _, s := range []string{"", "READ", "finished", " read"} {
		if validStatus(s) {
			t.Fatal(s)
		}
	}
	for _, c := range []struct {
		p, count int
		want     string
	}{{1, 1, "read"}, {1, 3, "in_progress"}, {2, 3, "in_progress"}, {3, 3, "read"}} {
		if got := pageStatus(c.p, c.count); got != c.want {
			t.Errorf("%+v -> %s", c, got)
		}
	}
}

func TestPersonalValidation(t *testing.T) {
	s := new(Service)
	ctx := context.Background()
	id := uuid.New()
	for _, raw := range []string{"[]", "null", "{", "false", "42", `{"k":"` + strings.Repeat("x", 32768) + `"}`} {
		_, err := s.UpdatePreferences(ctx, id, json.RawMessage(raw), json.RawMessage(`{}`), 0)
		if !errors.Is(err, ErrInvalidInput) {
			t.Fatal(raw, err)
		}
	}
	for _, raw := range []string{`{"pages":[1,2]}`, `{"browser":{"perPage":24}}`, `{"browser":{"sort":"random","order":"asc"}}`} {
		if !validObject(json.RawMessage(raw)) {
			t.Fatalf("object rejected: %s", raw)
		}
	}
	_, err := s.UpdateArchiveReaderSettings(ctx, id, nil, id, json.RawMessage(`{}`), -1)
	if err != ErrInvalidInput {
		t.Fatal(err)
	}
	_, err = s.UpsertNote(ctx, id, nil, id, strings.Repeat("中", 21846), 0)
	if err != ErrInvalidInput {
		t.Fatal(err)
	}
	_, err = s.AddBookmark(ctx, id, nil, id, id, 0, "")
	if err != ErrInvalidInput {
		t.Fatal(err)
	}
	_, err = s.AddBookmark(ctx, id, nil, id, id, 1, "\x00")
	if err != ErrInvalidInput {
		t.Fatal(err)
	}
	if !errors.Is(casError(pgx.ErrNoRows), ErrVersionConflict) {
		t.Fatal("missing CAS mismatch")
	}
	p := &authz.UserPolicy{UserID: id, Status: "active"}
	_, err = s.ListAllBookmarks(ctx, id, p, 101, 0)
	if err != ErrInvalidInput {
		t.Fatal(err)
	}
	_, err = s.ListFavorites(ctx, id, p, 1, -1)
	if err != ErrInvalidInput {
		t.Fatal(err)
	}
	_, err = s.GetNote(ctx, uuid.New(), p, id)
	if !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}
}
