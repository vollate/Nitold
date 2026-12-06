package auth

import (
	"context"
	"crypto/sha256"
	"errors"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"nitold/internal/config"
)

// Independent OpenSSL ARGON2ID vector: password, salt 0123456789abcdef,
// memcost 64, iter 2, lanes 1, keylen 32.
const vector = "$argon2id$v=19$m=64,t=2,p=1$MDEyMzQ1Njc4OWFiY2RlZg$+4O1cR/ZHfYwtjZ33uYszRPubwxIl9hWtJVCubHpl1s"

func testHasher(t *testing.T) *PasswordHasher {
	t.Helper()
	h, err := NewPasswordHasher(config.Argon2Params{MemoryKiB: 64, Iterations: 2, Parallelism: 1, MaxConcurrentHashes: 2})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestPasswordPHC(t *testing.T) {
	h := testHasher(t)
	ctx := context.Background()
	raw, err := h.Hash(ctx, "password")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(raw, "$argon2id$v=19$m=64,t=2,p=1$") {
		t.Fatal("wrong PHC prefix")
	}
	again, err := h.Hash(ctx, "password")
	if err != nil || raw == again {
		t.Fatal("expected independent salts", err)
	}
	for _, hash := range []string{raw, vector} {
		for _, pair := range []struct {
			s  string
			ok bool
		}{{"password", true}, {"Password", false}, {"", false}} {
			if ok, err := h.Verify(ctx, hash, pair.s); err != nil || ok != pair.ok {
				t.Fatalf("verify(%q)=%v,%v", pair.s, ok, err)
			}
		}
	}
	def, err := NewPasswordHasher(config.Argon2Params{})
	if err != nil || def.p.MemoryKiB != 65536 || def.p.Iterations != 3 || def.p.Parallelism != 1 || cap(def.slots) != 4 {
		t.Fatal("wrong defaults", err)
	}
}

func TestMalformedPHC(t *testing.T) {
	h := testHasher(t)
	for _, hash := range []string{"", strings.Repeat("x", 257), vector + "$", vector + "=", strings.Replace(vector, "v=19", "v=16", 1), strings.Replace(vector, "argon2id", "argon2i", 1), strings.Replace(vector, "64", "4294967295", 1), strings.Replace(vector, "64", "7", 1), strings.Replace(vector, "t=2", "t=0", 1), strings.Replace(vector, "t=2", "t=65535", 1), strings.Replace(vector, "p=1", "p=256", 1), strings.Replace(vector, "p=1", "q=1", 1), strings.Replace(vector, "64", "064", 1), strings.Replace(vector, "RlZg", "RlZh", 1), strings.Replace(vector, "MDEy", "M\nEy", 1)} {
		if ok, err := h.Verify(context.Background(), hash, "password"); err == nil || ok {
			t.Fatal("accepted malformed PHC", hash)
		}
	}
}

func TestHashConcurrency(t *testing.T) {
	h := testHasher(t)
	ctx := context.Background()
	for range cap(h.slots) {
		if err := h.acquire(ctx); err != nil {
			t.Fatal(err)
		}
	}
	// Pin every slot: neither entry point may start work or ignore cancellation.
	wait, cancel := context.WithTimeout(ctx, 25*time.Millisecond)
	defer cancel()
	var wg sync.WaitGroup
	for _, verify := range []bool{false, true} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var err error
			if verify {
				_, err = h.Verify(wait, vector, "password")
			} else {
				_, err = h.Hash(wait, "password")
			}
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("verify=%v: %v", verify, err)
			}
		}()
	}
	wg.Wait()
	for range cap(h.slots) {
		h.release()
	}
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			hash, err := h.Hash(ctx, "test")
			if err != nil {
				t.Error(err)
				return
			}
			if ok, err := h.Verify(ctx, hash, "test"); err != nil || !ok {
				t.Errorf("verify: %v %v", ok, err)
			}
		}()
	}
	wg.Wait()
	if len(h.slots) != 0 {
		t.Fatal("slot leak")
	}
}

func TestTokensAndCSRF(t *testing.T) {
	seen := map[string]bool{}
	for range 128 {
		raw, digest, err := GenerateToken()
		if err != nil || len(raw) != 43 || !validToken(raw) || digest != sha256.Sum256([]byte(raw)) || seen[raw] {
			t.Fatal("bad opaque token", err)
		}
		seen[raw] = true
	}
	id := uuid.New()
	raw, hash, err := GenerateCSRF(id)
	if err != nil {
		t.Fatal(err)
	}
	s := Session{ID: id, CSRFHash: hash}
	if err := VerifyCSRF(s, raw); err != nil {
		t.Fatal(err)
	}
	other, _, err := GenerateCSRF(id)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"", raw + "=", raw[:42], other, strings.Repeat("!", 43)} {
		if !errors.Is(VerifyCSRF(s, v), ErrCSRFInvalid) {
			t.Fatal("accepted invalid CSRF token")
		}
	}
	s.ID = uuid.New()
	if !errors.Is(VerifyCSRF(s, raw), ErrCSRFInvalid) {
		t.Fatal("CSRF digest must bind session ID")
	}
}

func TestOrigin(t *testing.T) {
	const base = "https://site.test/app"
	for _, origin := range []string{"https://site.test", "https://SITE.TEST:443"} {
		if err := CheckOrigin(origin, base); err != nil {
			t.Fatal(origin, err)
		}
	}
	for _, origin := range []string{"", "null", "https://[site.test]", "https://ſite.test", "http://site.test", "https://site.test:8443", "https://site.test.evil", "https://u@site.test", "https://site.test/", "https://site.test?", "https://site.test#", "https://site.test https://evil.test", "https://site.test,https://evil.test", "https://site.test:"} {
		if !errors.Is(CheckOrigin(origin, base), ErrCSRFInvalid) {
			t.Fatalf("accepted %q", origin)
		}
	}
	if CheckOrigin("http://[::1]:80", "http://[::1]") != nil {
		t.Fatal("IPv6 origin rejected")
	}
	if CheckOrigin("https://site.test", "") == nil {
		t.Fatal("empty trusted URL")
	}
}

func TestCheckAllowedOrigins(t *testing.T) {
	const base = "https://public.test/app"
	allowed := []string{"https://a.test", "http://localhost:8080"}
	for _, origin := range []string{"https://PUBLIC.test:443", "https://a.test", "http://localhost:8080"} {
		if err := CheckAllowedOrigins(origin, base, allowed); err != nil {
			t.Fatal(origin, err)
		}
	}
	if err := CheckAllowedOrigins("https://a.test", "", allowed); err != nil {
		t.Fatal(err)
	}
	for _, origin := range []string{"", "null", "https://evil.test", "http://a.test", "https://a.test/", "https://a.test,https://evil.test"} {
		if !errors.Is(CheckAllowedOrigins(origin, base, allowed), ErrCSRFInvalid) {
			t.Fatalf("accepted %q", origin)
		}
	}
}

func TestBackoff(t *testing.T) {
	for failures, seconds := range map[int]int{-1: 0, 0: 0, 1: 1, 2: 2, 3: 4, 4: 8, 5: 16, 6: 32, 7: 64, 8: 128, 9: 256, 10: 512, 11: 900, 12: 900, math.MaxInt: 900} {
		if got := backoff(failures); got != time.Duration(seconds)*time.Second {
			t.Errorf("backoff(%d)=%s", failures, got)
		}
	}
}
