package search

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"

	"github.com/google/uuid"
)

var ErrInvalidCursor = errors.New("invalid search cursor")

type scope struct {
	User        uuid.UUID
	QueryHash   [32]byte
	Library     string
	Sort, Order string
}
type cursor struct {
	Scope       scope
	LastSortVal *string
	LastID      uuid.UUID
}

func cursorScope(id uuid.UUID, o Options) scope {
	s := scope{User: id, QueryHash: sha256.Sum256([]byte(o.Q)), Sort: o.Sort, Order: o.Order}
	if o.LibraryID != nil {
		s.Library = o.LibraryID.String()
	}
	if s.Sort == "" {
		s.Sort = "updated_at"
	}
	if s.Order == "" {
		s.Order = "desc"
	}
	return s
}

var b64 = base64.RawURLEncoding.Strict()

func sign(key []byte, b []byte) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write(b)
	return mac.Sum(nil)
}
func encodeCursor(key []byte, c cursor) string {
	b, _ := json.Marshal(c)
	return b64.EncodeToString(b) + "." + b64.EncodeToString(sign(key, b))
}
func decodeCursor(key []byte, text string, want scope) (*cursor, error) {
	if len(key) == 0 || len(text) > 131072 || strings.ContainsAny(text, "\r\n") {
		return nil, ErrInvalidCursor
	}
	a, b, ok := strings.Cut(text, ".")
	if !ok {
		return nil, ErrInvalidCursor
	}
	raw, err := b64.DecodeString(a)
	sig, e := b64.DecodeString(b)
	if err != nil || e != nil || !hmac.Equal(sig, sign(key, raw)) {
		return nil, ErrInvalidCursor
	}
	var c cursor
	if json.Unmarshal(raw, &c) != nil || c.LastID == uuid.Nil || c.Scope != want {
		return nil, ErrInvalidCursor
	}
	return &c, nil
}
