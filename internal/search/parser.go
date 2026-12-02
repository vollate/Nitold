// Package search implements the bounded Boolean archive search DSL.
package search

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"quic-image/internal/catalog"
)

var ErrInvalidQuery = errors.New("invalid search query")

type Kind string

const (
	Text     Kind = "text"
	Phrase   Kind = "phrase"
	Title    Kind = "title"
	Label    Kind = "label"
	New      Kind = "new"
	Unread   Kind = "unread"
	Favorite Kind = "favorite"
	Category Kind = "category"
	Pages    Kind = "pages"
	Read     Kind = "read"
)

type Term struct {
	Kind    Kind
	Value   string
	Negated bool
}

// AST retains the M1 token projection. Root, not Terms, defines Boolean semantics.
type AST struct {
	Root  Expr
	Terms []Term
}

type token struct {
	field, value                    string
	scoped, quoted, negative, exact bool
	literal                         Kind // explicit quoted text/pattern for otherwise ambiguous v1 terms
}

// next consumes one entire term. Quotes may surround a literal or a field's
// value, but may not straddle a term boundary or define a field name.
func next(input string) (t token, rest string, err error) {
	input, t.negative = strings.CutPrefix(input, "-")
	if strings.HasPrefix(input, `+"`) || strings.HasPrefix(input, `*"`) {
		t.literal = Text
		if input[0] == '*' {
			t.literal = Label
		}
		input = input[1:]
	}
	pos := strings.IndexFunc(input, func(r rune) bool { return r == ':' || r == '"' || delimiter(r) })
	if pos >= 0 && input[pos] == ':' {
		t.scoped = true
		t.field = input[:pos]
		input = input[pos+1:]
	}
	if strings.HasPrefix(input, `"`) {
		t.quoted = true
		var b strings.Builder
		escaped := false
		closed := false
		for i, r := range input[1:] {
			if escaped {
				if r != '"' && r != '\\' {
					return t, "", fmt.Errorf("%w: unknown escape", ErrInvalidQuery)
				}
				b.WriteRune(r)
				escaped = false
				continue
			}
			switch r {
			case '\\':
				escaped = true
			case '"':
				rest = input[2+i:]
				closed = true
			default:
				b.WriteRune(r)
			}
			if closed {
				break
			}
		}
		if !closed {
			return t, "", fmt.Errorf("%w: unclosed quote", ErrInvalidQuery)
		}
		t.value = b.String()
		rest, t.exact = strings.CutPrefix(rest, "$")
	} else {
		n := strings.IndexFunc(input, delimiter)
		if n < 0 {
			n = len(input)
		}
		t.value, rest = input[:n], input[n:]
		t.value, t.exact = strings.CutSuffix(t.value, "$")
		if strings.ContainsRune(t.value, '"') {
			return t, "", ErrInvalidQuery
		}
	}
	if strings.TrimSpace(t.value) == "" {
		return t, "", fmt.Errorf("%w: missing value", ErrInvalidQuery)
	}
	if rest != "" {
		r, _ := utf8.DecodeRuneInString(rest)
		if !delimiter(r) {
			return t, "", fmt.Errorf("%w: expected whitespace", ErrInvalidQuery)
		}
	}
	return t, rest, nil
}
func delimiter(r rune) bool { return r == '(' || r == ')' || r == ',' || unicode.IsSpace(r) }
func makeTerm(t token) (Term, error) {
	var err error
	term := Term{Kind: Text, Value: t.value, Negated: t.negative}
	switch {
	case t.exact:
		ns, name := t.field, t.value
		if !t.scoped && t.quoted {
			if field, val, ok := strings.Cut(name, ":"); ok {
				ns, name = field, val
			}
		}
		term.Kind = Label
		term.Value, err = catalog.CanonicalKey(ns, name)
		if err != nil || t.literal != "" || strings.ContainsAny(term.Value, "*?") {
			return Term{}, ErrInvalidQuery
		}
	case t.literal != "":
		term.Kind = t.literal
	case t.scoped:
		switch catalog.NormalizeKey(t.field) {
		case "title":
			term.Kind = Title
		case "category":
			term.Kind = Category
		case "pages", "read":
			term.Kind = Kind(catalog.NormalizeKey(t.field))
		case "new", "unread", "favorite":
			term.Kind = Kind(catalog.NormalizeKey(t.field))
			term.Value = strings.ToLower(t.value)
			if term.Value != "true" && term.Value != "false" {
				return Term{}, fmt.Errorf("%w: expected boolean", ErrInvalidQuery)
			}
		default:
			term.Kind = Label
			term.Value, err = catalog.CanonicalKey(t.field, t.value)
			if err != nil {
				return Term{}, fmt.Errorf("%w: %v", ErrInvalidQuery, err)
			}
		}
	case !t.quoted && strings.ContainsAny(t.value, "*?"):
		term.Kind = Label
		term.Value = catalog.NormalizeKey(t.value)
	case t.quoted:
		term.Kind = Phrase
	case catalog.NormalizeKey(t.value) == "untag":
		term.Kind = Label
		term.Value = ":untag"
	}
	return term, nil
}

// Expr is a closed algebra; nil is the empty (match-all) query.
type Expr interface{ expression() }
type AndExpr struct{ Left, Right Expr }
type OrExpr struct{ Left, Right Expr }
type NotExpr struct{ Child Expr }
type TermExpr struct {
	Kind  Kind
	Value string
}

func (AndExpr) expression()  {}
func (OrExpr) expression()   {}
func (NotExpr) expression()  {}
func (TermExpr) expression() {}

type lexeme struct {
	op   string
	term Term
}
type parser struct {
	tokens []lexeme
	pos    int
}

func (p *parser) peek() string {
	if p.pos == len(p.tokens) {
		return "eof"
	}
	return p.tokens[p.pos].op
}
func Parse(q string) (AST, error) {
	if len(q) > 4096 || !utf8.ValidString(q) || strings.ContainsRune(q, 0) {
		return AST{}, ErrInvalidQuery
	}
	var ast AST
	var p parser
	for q = strings.TrimSpace(q); q != ""; q = strings.TrimLeftFunc(q, unicode.IsSpace) {
		if strings.HasPrefix(q, "-(") {
			p.tokens = append(p.tokens, lexeme{op: "NOT"})
			q = q[1:]
			continue
		}
		if q[0] == ',' { // An explicit separator requires terms on both sides.
			p.tokens = append(p.tokens, lexeme{op: "AND"})
			q = q[1:]
			continue
		}
		if q[0] == '(' || q[0] == ')' {
			p.tokens = append(p.tokens, lexeme{op: q[:1]})
			q = q[1:]
			continue
		}
		t, rest, err := next(q)
		if err != nil {
			return AST{}, err
		}
		q = rest
		if !t.scoped && !t.quoted && !t.negative && !t.exact {
			switch op := strings.ToUpper(t.value); op {
			case "AND", "OR", "NOT":
				p.tokens = append(p.tokens, lexeme{op: op})
				continue
			}
		}
		term, err := makeTerm(t)
		if err != nil {
			return AST{}, err
		}
		ast.Terms = append(ast.Terms, term)
		p.tokens = append(p.tokens, lexeme{"term", term})
	}
	if len(p.tokens) == 0 {
		return ast, nil
	}
	root, err := p.sequence(0, true)
	if err != nil || p.peek() != "eof" {
		return AST{}, ErrInvalidQuery
	}
	if _, err = checked(root); err != nil {
		return AST{}, err
	}
	ast.Root = root
	return ast, nil
}

// Balance associative chains so flat queries do not consume the nesting budget.
func combine(es []Expr, or bool) Expr {
	if len(es) == 1 {
		return es[0]
	}
	n := len(es) / 2
	l, r := combine(es[:n], or), combine(es[n:], or)
	if or {
		return OrExpr{l, r}
	}
	return AndExpr{l, r}
}
func (p *parser) sequence(depth int, or bool) (Expr, error) {
	var es []Expr
	for {
		var e Expr
		var err error
		if or {
			e, err = p.sequence(depth, false)
		} else {
			e, err = p.primary(depth)
		}
		if err != nil {
			return nil, err
		}
		es = append(es, e)
		if or {
			if p.peek() != "OR" {
				break
			}
			p.pos++
		} else {
			switch p.peek() {
			case "AND":
				p.pos++
			case "term", "NOT", "(":
			default:
				return combine(es, false), nil
			}
		}
	}
	return combine(es, or), nil
}
func (p *parser) primary(depth int) (Expr, error) {
	if depth > 16 {
		return nil, ErrInvalidQuery
	}
	op := p.peek()
	if op == "eof" {
		return nil, ErrInvalidQuery
	}
	t := p.tokens[p.pos].term
	p.pos++
	switch op {
	case "term":
		var e Expr = TermExpr{t.Kind, t.Value}
		if t.Negated {
			e = NotExpr{e}
		}
		return e, nil
	case "NOT":
		e, err := p.primary(depth + 1)
		return NotExpr{e}, err
	case "(":
		e, err := p.sequence(depth+1, true)
		if err != nil || p.peek() != ")" {
			return nil, ErrInvalidQuery
		}
		p.pos++
		return e, nil
	}
	return nil, ErrInvalidQuery
}
