package search

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestLRRTerms(t *testing.T) {
	for q, want := range map[string]Expr{
		`artist:a, language:chinese`:            AndExpr{TermExpr{Label, "artist:a"}, TermExpr{Label, "language:chinese"}},
		`"parody:touhou project"$, -rating:r18`: AndExpr{TermExpr{Label, "parody:touhou project"}, NotExpr{TermExpr{Label, "rating:r18"}}},
		`artist:foo$`:                           TermExpr{Label, "artist:foo"}, `parody:"touhou project"$`: TermExpr{Label, "parody:touhou project"},
		`-"artist:foo bar"$`: NotExpr{TermExpr{Label, "artist:foo bar"}}, `"artist:foo bar"`: TermExpr{Phrase, "artist:foo bar"},
		`-(pages:>20 OR read:=0), tag:a?`: AndExpr{NotExpr{OrExpr{TermExpr{Pages, ">20"}, TermExpr{Read, "=0"}}}, TermExpr{Label, "tag:a?"}},
		`x OR a?,b`:                       OrExpr{TermExpr{Text, "x"}, AndExpr{TermExpr{Label, "a?"}, TermExpr{Text, "b"}}},
		`"a,b"`:                           TermExpr{Phrase, "a,b"},
	} {
		a, err := Parse(q)
		if err != nil || !reflect.DeepEqual(a.Root, want) {
			t.Errorf("%s: %#v %v", q, a.Root, err)
		}
		assertRoundTrip(t, want)
	}
}
func TestLRRInvalid(t *testing.T) {
	for _, q := range []string{",", ",a", "artist:a,", "a, ,b", "(a,)", "a AND,b", "a,OR b", "a:-*?$", `a:"?"$`, `"a*:foo"$`, `"a:b"$$`, `-()`, strings.Repeat("?*", 6), "pages:-1", "pages:+3", "read:!=2", "pages:1.5", "read:> 1", "pages:>1;DROP", "read:9223372036854775808"} {
		if _, err := Parse(q); !errors.Is(err, ErrInvalidQuery) {
			t.Errorf("accepted %q", q)
		}
	}
	for _, kind := range []Kind{Pages, Read} {
		if _, err := CompileExpr(TermExpr{kind, ">=1 OR true"}, 1); !errors.Is(err, ErrInvalidQuery) {
			t.Fatal(err)
		}
	}
}
func TestLRRCompiler(t *testing.T) {
	for _, tc := range []struct {
		q, sql string
		arg    any
	}{
		{"pages:20", "r.page_count=$3::bigint", int64(20)}, {"pages:<=50", "r.page_count<=$3::bigint", int64(50)}, {"read:>0", "coalesce(p.current_page, 0)>$3::bigint", int64(0)}, {"read:<4", "coalesce(p.current_page, 0)<$3::bigint", int64(4)}, {"pages:>=01", "r.page_count>=$3::bigint", int64(1)},
		{`a_b?%*`, "normalized_key LIKE $3", `a\_b_\%%`}, {`artist:"a$b"$`, "normalized_key=$3", "artist:a$b"},
	} {
		a, err := Parse(tc.q)
		if err != nil {
			t.Fatal(err)
		}
		f, err := CompileExpr(a.Root, 3)
		if err != nil || !strings.Contains(f.SQL, tc.sql) || !reflect.DeepEqual(f.Args, []any{tc.arg}) {
			t.Errorf("%q: %+v %v", tc.q, f, err)
		}
	}
}

func assertRoundTrip(t *testing.T, e Expr) {
	t.Helper()
	q := FormatExpr(e)
	a, err := Parse(q)
	if err != nil || !reflect.DeepEqual(a.Root, e) || q != FormatExpr(a.Root) {
		t.Errorf("%#v => %q => %#v (%v)", e, q, a.Root, err)
	}
}
func TestFormatGroupingAndLimits(t *testing.T) {
	for _, q := range []string{
		`a b c d e f`, `(((a b) c) d) OR (e OR (f OR (g OR h)))`,
		`NOT NOT (a OR NOT (b c))`, `(-x OR (y z)) AND -AND`,
		"-" + strings.Repeat("x", 4095), strings.Repeat("a ", 3) + strings.Repeat("x", 4090),
	} {
		a, err := Parse(q)
		if err != nil {
			t.Fatal(err)
		}
		assertRoundTrip(t, a.Root)
	}
}

func TestFormatV1(t *testing.T) {
	for _, e := range []Expr{nil, TermExpr{Text, "word,word"}, TermExpr{Text, "?"}, TermExpr{Text, "AND"}, TermExpr{Label, "pages:20"}, TermExpr{Label, "read:foo*"}, TermExpr{Label, "-a:b"}, TermExpr{Label, "tag:a$"}, TermExpr{Title, `with (quotes), "and\\escapes"`}, TermExpr{Category, "x($)"}, TermExpr{Phrase, `one\"two`}, TermExpr{Label, "*one, two?"}} {
		assertRoundTrip(t, e)
	}
}
