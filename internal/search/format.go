package search

import "strings"

// FormatExpr renders a v1 predicate, not the original spelling of the query.
// Keep explicit grouping (including nested associative operations) so editing
// and saving doesn't change the stored tree. nil denotes the empty query.
func FormatExpr(expr Expr) string {
	n, err := checked(expr)
	if err != nil {
		return ""
	}
	return n.format(0)
}

var escapeQuote = strings.NewReplacer(`\`, `\\`, `"`, `\"`)

func quote(s string) string { return `"` + escapeQuote.Replace(s) + `"` }

func (n node) format(parent int) string {
	switch n.Op {
	case "not":
		child := n.Args[0]
		if child.Op == "not" {
			return "NOT " + child.format(3)
		}
		return "-" + child.format(3)
	case "or", "and":
		prec, sep := 1, " OR "
		if n.Op == "and" {
			prec, sep = 2, " "
		}
		s, _ := n.chain(prec, sep)
		if prec <= parent {
			return "(" + s + ")"
		}
		return s
	case "term":
		return n.formatTerm()
	}
	return ""
}

// The parser balances a flat chain at its midpoint. Omit parentheses only
// where that split reproduces the original grouping (including old v1 ASTs).
func (n node) chain(prec int, sep string) (string, int) {
	operand := func(child node) (string, int) {
		if child.Op == n.Op {
			return child.chain(prec, sep)
		}
		return child.format(prec), 1
	}
	l, ln := operand(n.Args[0])
	r, rn := operand(n.Args[1])
	if ln != (ln+rn)/2 {
		if ln > 1 {
			l = "(" + l + ")"
			ln = 1
		}
		if rn > 2 {
			r = "(" + r + ")"
			rn = 1
		}
	}
	return l + sep + r, ln + rn
}

// Try natural, unquoted spelling first. Older v1 trees may contain tokens
// that now have syntax (e.g. a text comma or a label in the pages namespace).
// Use explicit quoted literals only when the natural spelling is ambiguous.
func (n node) formatTerm() string {
	v := n.Value
	switch n.Kind {
	case Phrase:
		return quote(v)
	case Text, Label:
		if n.bareTerm(v) {
			return v
		}
		if n.Kind == Text {
			return "+" + quote(v)
		}
		if ns, val, ok := strings.Cut(v, ":"); ok {
			if s := ns + ":" + quote(val); n.bareTerm(s) {
				return s
			}
			if !strings.ContainsAny(v, "*?") {
				return quote(v) + "$"
			}
		}
		return "*" + quote(v)
	default:
		s := string(n.Kind) + ":" + v
		if n.bareTerm(s) {
			return s
		}
		return string(n.Kind) + ":" + quote(v)
	}
}
func (n node) bareTerm(s string) bool {
	t, rest, err := next(s)
	if err != nil || rest != "" || t.negative {
		return false
	}
	if !t.scoped && !t.quoted && !t.exact {
		switch strings.ToUpper(t.value) {
		case "AND", "OR", "NOT":
			return false
		}
	}
	term, err := makeTerm(t)
	return err == nil && term.Kind == n.Kind && term.Value == n.Value
}
