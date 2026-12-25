package search

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"

	"nitold/internal/authz"
)

func TestCompileRejectsInvalidOptions(t *testing.T) {
	for _, o := range []Options{{Sort: "library_id"}, {Order: "desc nulls first"}, {Limit: 101}, {Limit: -1}, {Offset: -1}} {
		if _, _, err := compile(authz.UserPolicy{}, o); !errors.Is(err, ErrInvalidOptions) {
			t.Fatalf("%+v: %v", o, err)
		}
	}
}
func TestRandomOrderSupportsStablePaging(t *testing.T) {
	key := "-1234567890123"
	for order, dir := range map[string]string{"asc": "ASC", "desc": "DESC"} {
		o := Options{Sort: "random", Order: order}
		after := &cursor{LastID: uuid.New(), LastSortVal: &key}
		sql, _, err := query(authz.UserPolicy{}, o, nil, after, nil)
		if err != nil || !strings.Contains(sql, "hashtextextended(a.id::text") || !strings.Contains(sql, "::text::bigint") || !strings.Contains(sql, "ORDER BY sort_key "+dir+" NULLS LAST,id "+dir) {
			t.Fatalf("random %s: %v, %s", order, err, sql)
		}
	}
}

func TestBindLiteralAndEmptyScope(t *testing.T) {
	q := `title:"hello%_"`
	sql, args, err := compile(authz.UserPolicy{}, Options{Q: q})
	if err != nil || strings.Contains(sql, "hello") || !strings.Contains(sql, "WHERE FALSE AND") || len(args) != 3 || args[0] != `%hello\%\_%` || args[1] != 24 || args[2] != 0 {
		t.Fatalf("%v %v %s", err, args, sql)
	}
}

func TestUntagUsesArchiveFlag(t *testing.T) {
	for q, want := range map[string]string{
		"untag":  "a.is_untagged",
		":untag": "a.is_untagged",
		"-untag": "(NOT (a.is_untagged))",
	} {
		ast, err := Parse(q)
		if err != nil {
			t.Fatal(err)
		}
		f, err := CompileExpr(ast.Root, 4)
		if err != nil || f.SQL != want || len(f.Args) != 0 {
			t.Errorf("compile %q = %+v, %v; want %s without parameters", q, f, err, want)
		}
	}
}

func TestParameterizedWildcardsAndCategoryCompiler(t *testing.T) {
	a, err := Parse(`NOT artist:Ali%_\\* OR (favorite:true category:"Picks")`)
	if err != nil {
		t.Fatal(err)
	}
	id := uuid.New()
	version := 1
	f, err := compileExpr(a.Root, 4, func(name string) ([]categoryDef, error) {
		if name != "Picks" {
			t.Fatal(name)
		}
		return []categoryDef{{ID: id, Kind: "static"}, {ID: id, Kind: "dynamic", Version: &version, AST: []byte(`{"op":"term","kind":"title","value":"夏"}`)}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, frag := range []string{"NOT", "l.normalized_key LIKE $4", "x.normalized_key LIKE $4", "qi.user_favorites", "qi.category_archives", "c.library_id=a.library_id", "a.title_sort LIKE"} {
		if !strings.Contains(f.SQL, frag) {
			t.Errorf("missing %q: %s", frag, f.SQL)
		}
	}
	if strings.Contains(f.SQL, "夏") || f.Args[0] != `artist:ali\%\_\\\\%` {
		t.Fatalf("%+v", f)
	}
	if _, err := CompileExpr(a.Root, 1); !errors.Is(err, ErrInvalidQuery) {
		t.Fatal(err)
	}
	_, err = compileExpr(a.Root, 1, func(string) ([]categoryDef, error) {
		return []categoryDef{{Kind: "dynamic", Version: &version, AST: []byte(`{"op":"term","kind":"category","value":"loop"}`)}}, nil
	})
	if !errors.Is(err, ErrInvalidQuery) {
		t.Fatal(err)
	}
}
func TestCursorIntegrityAndScope(t *testing.T) {
	key := []byte("unit test key")
	lib, user := uuid.New(), uuid.New()
	o := Options{Q: "hello", LibraryID: &lib, Sort: "title", Order: "asc"}
	s := cursorScope(user, o)
	v := "same title"
	c := cursor{s, &v, uuid.New()}
	text := encodeCursor(key, c)
	got, err := decodeCursor(key, text, s)
	if err != nil || !reflect.DeepEqual(*got, c) {
		t.Fatal(got, err)
	}
	for _, bad := range []string{text + "a", strings.Replace(text, ".", "a.", 1), text + "\n", "", "e30."} {
		if _, err := decodeCursor(key, bad, s); !errors.Is(err, ErrInvalidCursor) {
			t.Fatal(bad, err)
		}
	}
	if _, err := decodeCursor([]byte("another key"), text, s); err != ErrInvalidCursor {
		t.Fatal(err)
	}
	for _, change := range []func(*scope){func(s *scope) { s.User = uuid.New() }, func(s *scope) { s.Library = "" }, func(s *scope) { s.QueryHash = [32]byte{} }, func(s *scope) { s.Sort = "page_count" }, func(s *scope) { s.Order = "desc" }} {
		w := s
		change(&w)
		if _, err := decodeCursor(key, text, w); !errors.Is(err, ErrInvalidCursor) {
			t.Fatal(w, err)
		}
	}
}
