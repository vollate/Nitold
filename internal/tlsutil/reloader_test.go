package tlsutil

import (
	"crypto/tls"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"nitold/internal/tlsutil/tlstest"
)

func TestCertificateLifecycle(t *testing.T) {
	dir := t.TempDir()
	cert, key := filepath.Join(dir, "chain.pem"), filepath.Join(dir, "key.pem")
	for _, paths := range [][2]string{{"", key}, {cert, ""}, {cert, key}} {
		if _, err := NewReloader(paths[0], paths[1]); err == nil {
			t.Fatal("accepted missing files")
		}
	}
	leaf := tlstest.WritePair(t, cert, key, "initial", 1)
	r, err := NewReloader(cert, key)
	if err != nil {
		t.Fatal(err)
	}
	cfg := r.TLSConfig()
	s := r.Status()
	if cfg.MinVersion != tls.VersionTLS12 || !s.Enabled || s.CertFile != cert || s.KeyFile != key ||
		s.Subject != "CN=initial" || s.Issuer != leaf.Issuer.String() ||
		!slices.Equal(s.DNSNames, []string{"localhost"}) || !slices.Equal(s.IPAddresses, []string{"127.0.0.1"}) ||
		!s.NotBefore.Equal(leaf.NotBefore) || !s.NotAfter.Equal(leaf.NotAfter) || s.LoadedAt.IsZero() {
		t.Fatal(s)
	}
	s.DNSNames[0] = "edited"
	if r.Status().DNSNames[0] != "localhost" {
		t.Fatal("mutable status")
	}
	tlstest.WritePair(t, cert+".new", key+".new", "renewed", 2)
	if _, err = NewReloader(cert, key+".new"); err == nil {
		t.Fatal("accepted mismatched key")
	}
	for _, p := range []string{cert, key} {
		if err = os.Rename(p+".new", p); err != nil {
			t.Fatal(err)
		}
	}
	// Even filesystems with coarse timestamp resolution must see a changed stamp.
	future := time.Now().Add(time.Minute)
	if err = os.Chtimes(cert, future, future); err != nil {
		t.Fatal(err)
	}
	// Expire the throttle without a wall-clock sleep.
	r.nextCheck = time.Time{}
	got, err := cfg.GetCertificate(nil)
	if err != nil || got.Leaf.Subject.CommonName != "renewed" {
		t.Fatal(r.Status(), err)
	}
	if err = os.WriteFile(cert, []byte("incomplete"), 0600); err != nil {
		t.Fatal(err)
	}
	failed, err := r.Reload()
	if err == nil || failed.LastError == "" || failed.Subject != "CN=renewed" {
		t.Fatal(failed, err)
	}
	r.nextCheck = time.Time{}
	still, err := cfg.GetCertificate(nil)
	if err != nil || still != got {
		t.Fatal("lost last valid certificate", err)
	}
	tlstest.WritePair(t, cert, key, "recovered", 3)
	s, err = r.Reload()
	if err != nil || s.LastError != "" || s.Subject != "CN=recovered" {
		t.Fatal(s, err)
	}
}
