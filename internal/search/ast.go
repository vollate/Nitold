package search

import (
	"bytes"
	"encoding/json"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"

	"quic-image/internal/catalog"
)

// Version 1 wire format: {"op":"and","args":[...]}, {"op":"term","kind":...,"value":...}.
type node struct {
	Op    string `json:"op"`
	Args  []node `json:"args,omitempty"`
	Kind  Kind   `json:"kind,omitempty"`
	Value string `json:"value,omitempty"`
}
type budget struct{ nodes, wildcards, bytes int }

// comparison only returns operators from this whitelist. The integer is bound,
// never interpolated, including when the input came from stored AST JSON.
func comparison(value string) (string, int64, error) {
	op := "="
	for _, prefix := range []string{">=", "<=", ">", "<", "="} {
		if strings.HasPrefix(value, prefix) {
			op, value = prefix, value[len(prefix):]
			break
		}
	}
	n, err := strconv.ParseUint(value, 10, 63)
	if err != nil {
		return "", 0, ErrInvalidQuery
	}
	return op, int64(n), nil
}

func checked(e Expr) (node, error) { var b budget; return b.encode(e, 0) }
func (b *budget) encode(e Expr, d int) (node, error) {
	b.nodes++
	if b.nodes > 128 || d > 16 {
		return node{}, ErrInvalidQuery
	}
	// Accept Go value and pointer forms; check the budget before descending so
	// a programmatically constructed cyclic graph cannot recurse indefinitely.
	switch p := e.(type) {
	case *TermExpr:
		if p == nil {
			return node{}, ErrInvalidQuery
		}
		e = *p
	case *OrExpr:
		if p == nil {
			return node{}, ErrInvalidQuery
		}
		e = *p
	case *AndExpr:
		if p == nil {
			return node{}, ErrInvalidQuery
		}
		e = *p
	case *NotExpr:
		if p == nil {
			return node{}, ErrInvalidQuery
		}
		e = *p
	}
	var n node
	var children []Expr
	switch x := e.(type) {
	case nil:
		if d != 0 {
			return n, ErrInvalidQuery
		}
		n.Op = "all"
	case TermExpr:
		n = node{Op: "term", Kind: x.Kind, Value: x.Value}
		b.bytes += len(x.Value)
		b.wildcards += strings.Count(x.Value, "*")
		if x.Kind == Label {
			b.wildcards += strings.Count(x.Value, "?")
		}
		if strings.TrimSpace(x.Value) == "" || !utf8.ValidString(x.Value) || strings.ContainsRune(x.Value, 0) || b.bytes > 4096 || b.wildcards > 10 {
			return n, ErrInvalidQuery
		}
		switch x.Kind {
		case Text, Phrase, Title, Category:
		case Label:
			ns, name, scoped := strings.Cut(x.Value, ":")
			if scoped {
				k, err := catalog.CanonicalKey(ns, name)
				if err != nil || k != x.Value {
					return n, ErrInvalidQuery
				}
			} else if !strings.ContainsAny(x.Value, "*?") || catalog.NormalizeKey(x.Value) != x.Value {
				return n, ErrInvalidQuery
			}
		case Pages, Read:
			if _, _, err := comparison(x.Value); err != nil {
				return n, err
			}
		case New, Unread, Favorite:
			if x.Value != "true" && x.Value != "false" {
				return n, ErrInvalidQuery
			}
		default:
			return n, ErrInvalidQuery
		}
	case AndExpr:
		n.Op = "and"
		children = []Expr{x.Left, x.Right}
	case OrExpr:
		n.Op = "or"
		children = []Expr{x.Left, x.Right}
	case NotExpr:
		n.Op = "not"
		children = []Expr{x.Child}
	default:
		return n, ErrInvalidQuery
	}
	for _, child := range children {
		v, err := b.encode(child, d+1)
		if err != nil {
			return n, err
		}
		n.Args = append(n.Args, v)
	}
	return n, nil
}
func MarshalAST(expr Expr) ([]byte, error) {
	n, err := checked(expr)
	if err != nil {
		return nil, err
	}
	return json.Marshal(n)
}
func UnmarshalAST(raw []byte) (Expr, error) {
	if len(raw) > 65536 || !utf8.Valid(raw) {
		return nil, ErrInvalidQuery
	}
	var n node
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&n) != nil || dec.Decode(new(any)) != io.EOF {
		return nil, ErrInvalidQuery
	}
	e, err := n.expr(0)
	if err != nil {
		return nil, err
	}
	_, err = checked(e)
	return e, err
}
func (n node) expr(d int) (Expr, error) {
	if d > 16 {
		return nil, ErrInvalidQuery
	}
	if n.Op != "term" && (n.Kind != "" || n.Value != "") {
		return nil, ErrInvalidQuery
	}
	switch n.Op {
	case "all":
		if d == 0 && len(n.Args) == 0 {
			return nil, nil
		}
	case "term":
		if len(n.Args) == 0 {
			return TermExpr{n.Kind, n.Value}, nil
		}
	case "not":
		if len(n.Args) == 1 {
			x, err := n.Args[0].expr(d + 1)
			return NotExpr{x}, err
		}
	case "and", "or":
		if len(n.Args) == 2 {
			l, err := n.Args[0].expr(d + 1)
			if err != nil {
				return nil, err
			}
			r, err := n.Args[1].expr(d + 1)
			if n.Op == "and" {
				return AndExpr{l, r}, err
			}
			return OrExpr{l, r}, err
		}
	}
	return nil, ErrInvalidQuery
}

// HasCategoryRef fails closed for malformed expressions. Dynamic category
// callers should first Parse or UnmarshalAST, then reject any category reference.
func HasCategoryRef(expr Expr) bool { n, err := checked(expr); return err != nil || n.hasCategory() }
func (n node) hasCategory() bool {
	if n.Kind == Category {
		return true
	}
	for _, child := range n.Args {
		if child.hasCategory() {
			return true
		}
	}
	return false
}
