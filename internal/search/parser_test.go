package search

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	for _, tc := range []struct {
		q    string
		want []Term
	}{
		{"\t \n", nil}, {`茶会 "exact title"`, []Term{{Text, "茶会", false}, {Phrase, "exact title", false}}},
		{`aRt:Straße -rating:R18 `, []Term{{Label, "art:strasse", false}, {Label, "rating:r18", true}}},
		{`untag -ＵＮＴＡＧ :untag "untag"`, []Term{{Label, ":untag", false}, {Label, ":untag", true}, {Label, ":untag", false}, {Phrase, "untag", false}}},
		{`new:true NEW:false unread:true`, []Term{{New, "true", false}, {New, "false", false}, {Unread, "true", false}}},
		{`title:foo　title:"夏日 祭"`, []Term{{Title, "foo", false}, {Title, "夏日 祭", false}}},
		{`语言:"简体 中文" -artist:"a\"b\\c" "new:true"`, []Term{{Label, "语言:简体 中文", false}, {Label, `artist:a"b\c`, true}, {Phrase, "new:true", false}}},
	} {
		got, err := Parse(tc.q)
		if err != nil || !reflect.DeepEqual(got.Terms, tc.want) {
			t.Errorf("Parse(%q) = %+v,%v", tc.q, got, err)
		}
	}
}
func TestRejectMalformed(t *testing.T) {
	for _, q := range []string{`"dangling`, `""`, `"  "`, `"x"foo`, `a"b"`, `title:`, `ns:""`, `-`, `new:yes`, `unread:1`, `a:"\z"`, "\xff", "a\x00b", strings.Repeat("中", 1366), strings.Repeat("x ", 65)} {
		if _, err := Parse(q); !errors.Is(err, ErrInvalidQuery) {
			t.Errorf("accepted %q", q)
		}
	}
}
func TestLimitsInclusive(t *testing.T) {
	for _, q := range []string{strings.Repeat("x", 4096), strings.Repeat("x ", 64)} {
		if _, err := Parse(q); err != nil {
			t.Fatal(err)
		}
	}
}

func TestBooleanTreeAndStorage(t *testing.T) {
	cases := []struct {
		q   string
		e   Expr
		ref bool
	}{
		{`a OR b AND NOT c`, OrExpr{TermExpr{Text, "a"}, AndExpr{TermExpr{Text, "b"}, NotExpr{TermExpr{Text, "c"}}}}, false},
		{`(untag OR -artist:Ali*) favorite:false`, AndExpr{OrExpr{TermExpr{Label, ":untag"}, NotExpr{TermExpr{Label, "artist:ali*"}}}, TermExpr{Favorite, "false"}}, false},
		{`NOT(category:"Big (Books)" or "AND")`, NotExpr{OrExpr{TermExpr{Category, "Big (Books)"}, TermExpr{Phrase, "AND"}}}, true},
		{`*FoO*`, TermExpr{Label, "*foo*"}, false}, {``, nil, false},
	}
	for _, tc := range cases {
		a, err := Parse(tc.q)
		if err != nil || !reflect.DeepEqual(a.Root, tc.e) || HasCategoryRef(a.Root) != tc.ref {
			t.Fatalf("%s: %#v, %v", tc.q, a.Root, err)
		}
		raw, err := MarshalAST(a.Root)
		if err != nil {
			t.Fatal(err)
		}
		got, err := UnmarshalAST(raw)
		if err != nil || !reflect.DeepEqual(got, tc.e) {
			t.Fatalf("%s => %#v %v", raw, got, err)
		}
	}
}
func TestInvalidBooleanAndAST(t *testing.T) {
	for _, q := range []string{"()", "a AND", "OR x", "a OR AND b", "NOT", "(a OR b", "x)", "favorite:yes", strings.Repeat("(", 17) + "a" + strings.Repeat(")", 17), strings.Repeat("NOT ", 17) + "a", strings.Repeat("*", 11)} {
		if _, err := Parse(q); !errors.Is(err, ErrInvalidQuery) {
			t.Errorf("accepted %q", q)
		}
	}
	for _, q := range []string{strings.Repeat("(", 16) + "a" + strings.Repeat(")", 16), strings.Repeat("*", 10)} {
		if _, err := Parse(q); err != nil {
			t.Fatal(err)
		}
	}
	for _, raw := range []string{`null`, `{}`, `{"op":"all","children":[]}`, `{"op":"term","kind":"sql","value":"true"}`, `{"op":"and","args":[{"op":"all"}]}`, `{"op":"all"} {}`, `{"op":"term","kind":"favorite","value":"yes"}`, `{"op":"not","args":[{"op":"all"}]}`} {
		if _, err := UnmarshalAST([]byte(raw)); !errors.Is(err, ErrInvalidQuery) {
			t.Errorf("accepted %s", raw)
		}
	}
}

func TestProgrammaticAST(t *testing.T) {
	ref := &TermExpr{Category, "secret"}
	e := &AndExpr{Left: &TermExpr{Favorite, "false"}, Right: &NotExpr{Child: ref}}
	if !HasCategoryRef(e) {
		t.Fatal("pointer reference undetected")
	}
	if _, err := MarshalAST(e); err != nil {
		t.Fatal(err)
	}
	n := new(NotExpr)
	n.Child = n
	if _, err := CompileExpr(n, 1); !errors.Is(err, ErrInvalidQuery) {
		t.Fatal("cycle accepted:", err)
	}
}
