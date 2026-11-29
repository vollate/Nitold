package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"golang.org/x/crypto/argon2"
	"quic-image/internal/config"
)

const defaultMemory = 64 * 1024
const maxPasswordBytes = 4096

var errPHC = errors.New("invalid or unsupported Argon2id PHC")

type PasswordHasher struct {
	p     config.Argon2Params
	slots chan struct{}
}

// NewPasswordHasher supplies defaults for zero fields. Reuse one per service;
// both hashing and verification share its resource budget.
func NewPasswordHasher(p config.Argon2Params) (*PasswordHasher, error) {
	if p.MemoryKiB == 0 {
		p.MemoryKiB = defaultMemory
	}
	if p.Iterations == 0 {
		p.Iterations = 3
	}
	if p.Parallelism == 0 {
		p.Parallelism = 1
	}
	if p.MaxConcurrentHashes == 0 {
		p.MaxConcurrentHashes = 4
	}
	if p.MemoryKiB < 8*uint32(p.Parallelism) || p.MaxConcurrentHashes < 1 {
		return nil, errors.New("invalid Argon2id settings")
	}
	return &PasswordHasher{p, make(chan struct{}, p.MaxConcurrentHashes)}, nil
}

func (h *PasswordHasher) acquire(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case h.slots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (h *PasswordHasher) release() { <-h.slots }
func validPassword(password string) bool {
	return len(password) > 0 && len(password) <= maxPasswordBytes
}

func (h *PasswordHasher) Hash(ctx context.Context, password string) (string, error) {
	if !validPassword(password) {
		return "", fmt.Errorf("%w: password must contain 1 to 4096 bytes", ErrInvalidInput)
	}
	if err := h.acquire(ctx); err != nil {
		return "", err
	}
	defer h.release()
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	p := h.p
	sum := argon2.IDKey([]byte(password), salt, p.Iterations, p.MemoryKiB, p.Parallelism, 32)
	return fmt.Sprintf("$argon2id$v=19$m=%d,t=%d,p=%d$%s$%s", p.MemoryKiB, p.Iterations, p.Parallelism, base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(sum)), nil
}

type phc struct {
	m, t      uint32
	p         uint8
	salt, sum []byte
}

func (h *PasswordHasher) parse(encoded string) (v phc, err error) {
	if len(encoded) > 256 {
		return v, errPHC
	}
	fields := strings.Split(encoded, "$")
	if len(fields) != 6 || fields[0] != "" || fields[1] != "argon2id" || fields[2] != "v=19" {
		return v, errPHC
	}
	params := strings.Split(fields[3], ",")
	if len(params) != 3 {
		return v, errPHC
	}
	var n [3]uint32
	for i, key := range []string{"m=", "t=", "p="} {
		s, ok := strings.CutPrefix(params[i], key)
		u, e := strconv.ParseUint(s, 10, 32)
		if !ok || e != nil || u == 0 || strconv.FormatUint(u, 10) != s {
			return v, errPHC
		}
		n[i] = uint32(u)
	}
	// Do not let a corrupt PHC allocate above the configured/default budget.
	if n[0] > max(h.p.MemoryKiB, defaultMemory) || n[1] > max(h.p.Iterations, 3) || n[2] > uint32(h.p.Parallelism) || n[0] < 8*n[2] {
		return v, errPHC
	}
	v.m, v.t, v.p = n[0], n[1], uint8(n[2])
	if v.salt, err = decodeFixed(base64.RawStdEncoding, fields[4], 16); err != nil {
		return v, errPHC
	}
	if v.sum, err = decodeFixed(base64.RawStdEncoding, fields[5], 32); err != nil {
		return v, errPHC
	}
	return v, nil
}

func (v phc) matches(password string) bool {
	return subtle.ConstantTimeCompare(v.sum, argon2.IDKey([]byte(password), v.salt, v.t, v.m, v.p, 32)) == 1
}

func (h *PasswordHasher) Verify(ctx context.Context, encoded, password string) (bool, error) {
	v, err := h.parse(encoded)
	if err != nil {
		return false, err
	}
	if !validPassword(password) {
		return false, nil
	}
	if err = h.acquire(ctx); err != nil {
		return false, err
	}
	defer h.release()
	return v.matches(password), nil
}
