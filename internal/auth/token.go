package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"

	trustedorigin "nitold/internal/origin"

	"github.com/google/uuid"
)

func decodeFixed(enc *base64.Encoding, s string, n int) ([]byte, error) {
	if len(s) == enc.EncodedLen(n) {
		v, err := enc.Strict().DecodeString(s)
		if err == nil && len(v) == n {
			return v, nil
		}
	}
	return nil, errors.New("malformed encoded value")
}

func validToken(raw string) bool {
	_, err := decodeFixed(base64.RawURLEncoding, raw, 32)
	return err == nil
}

// TokenHash hashes the exact wire representation, not decoded bytes.
func TokenHash(raw string) [32]byte { return sha256.Sum256([]byte(raw)) }
func GenerateToken() (string, [32]byte, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", [32]byte{}, err
	}
	s := base64.RawURLEncoding.EncodeToString(b[:])
	return s, TokenHash(s), nil
}

func csrfDigest(id uuid.UUID, raw string) [32]byte {
	return sha256.Sum256(append(id[:], raw...))
}

func GenerateCSRF(id uuid.UUID) (string, [32]byte, error) {
	if id == uuid.Nil {
		return "", [32]byte{}, ErrSessionInvalid
	}
	s, _, err := GenerateToken()
	if err != nil {
		return "", [32]byte{}, err
	}
	return s, csrfDigest(id, s), nil
}

func VerifyCSRF(session Session, raw string) error {
	if session.ID == uuid.Nil || !validToken(raw) {
		return ErrCSRFInvalid
	}
	d := csrfDigest(session.ID, raw)
	if subtle.ConstantTimeCompare(d[:], session.CSRFHash[:]) != 1 {
		return ErrCSRFInvalid
	}
	return nil
}

// CheckOrigin compares a single serialized Origin against the configured public
// URL, never Host or forwarded headers. The HTTP layer must reject duplicate
// Origin headers and check CSRF separately for authenticated mutations.
func CheckOrigin(origin, publicBaseURL string) error {
	if trustedorigin.Matches(origin, publicBaseURL) {
		return nil
	}
	return ErrCSRFInvalid
}

// CheckAllowedOrigins accepts the public URL and any explicitly trusted origin.
func CheckAllowedOrigins(origin, publicBaseURL string, allowedOrigins []string) error {
	if publicBaseURL != "" && CheckOrigin(origin, publicBaseURL) == nil {
		return nil
	}
	for _, allowed := range allowedOrigins {
		if CheckOrigin(origin, allowed) == nil {
			return nil
		}
	}
	return ErrCSRFInvalid
}
