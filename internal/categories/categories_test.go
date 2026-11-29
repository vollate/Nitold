package categories

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"quic-image/internal/authz"
)

func TestCategoryValidation(t *testing.T) {
	for _, name := range []string{" ", "bad\x00name", strings.Repeat("中", 301)} {
		if _, err := nameKey(name); err != ErrInvalidInput {
			t.Fatal(name, err)
		}
	}
	if k, err := nameKey(" Ｓtraße "); err != nil || k != "strasse" {
		t.Fatal(k, err)
	}
	for _, tc := range [][2]string{{"dynamic", `NOT (new:true OR category:"loop")`}, {"foo", ""}, {"static", "untag"}, {"dynamic", "a OR"}} {
		if _, _, err := stored(tc[0], tc[1]); !errors.Is(err, ErrInvalidInput) {
			t.Fatal(tc, err)
		}
	}
	raw, v, err := stored("dynamic", "(untag OR favorite:true)")
	if err != nil || v == nil || *v != 1 || len(raw) == 0 {
		t.Fatal(string(raw), v, err)
	}
	id := uuid.New()
	if uniqueIDs(nil) || uniqueIDs([]uuid.UUID{id, id}) || uniqueIDs([]uuid.UUID{uuid.Nil}) {
		t.Fatal("invalid member IDs")
	}
}
func TestCategoryEditPolicy(t *testing.T) {
	lib, user, other := uuid.New(), uuid.New(), uuid.New()
	for _, role := range []authz.Role{authz.RoleUser, authz.RoleManager, authz.RoleAdmin} {
		for _, manage := range []bool{true, false} {
			p := authz.UserPolicy{Status: "active", UserID: user, Role: role, Libraries: map[uuid.UUID]authz.LibraryScope{lib: {CanManage: manage}}}
			for _, c := range []struct {
				v     string
				owner *uuid.UUID
				want  bool
			}{{"personal", &user, true}, {"personal", &other, false}, {"shared", &other, role == authz.RoleAdmin || role == authz.RoleManager && manage}, {"global", nil, role == authz.RoleAdmin}} {
				if got := canEdit(Category{LibraryID: lib, Visibility: c.v, OwnerUserID: c.owner}, &p); got != c.want {
					t.Errorf("%s/manage=%v: %s edit=%v", role, manage, c.v, got)
				}
			}
			p.Status = "disabled"
			if canEdit(Category{LibraryID: lib, Visibility: "global"}, &p) {
				t.Fatal("disabled edit")
			}
		}
	}
}
