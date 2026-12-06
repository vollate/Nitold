// Package tlsutil serves renewable certificate files without interrupting active connections.
package tlsutil

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"log/slog"
	"os"
	"slices"
	"sync"
	"time"
)

const checkInterval = 5 * time.Second

type Status struct {
	Enabled     bool      `json:"enabled"`
	CertFile    string    `json:"cert_file"`
	KeyFile     string    `json:"key_file"`
	Subject     string    `json:"subject"`
	Issuer      string    `json:"issuer"`
	DNSNames    []string  `json:"dns_names"`
	IPAddresses []string  `json:"ip_addresses"`
	NotBefore   time.Time `json:"not_before"`
	NotAfter    time.Time `json:"not_after"`
	LoadedAt    time.Time `json:"loaded_at"`
	LastError   string    `json:"last_error"`
}

type stamp struct {
	size  int64
	mtime time.Time
}

type Reloader struct {
	mu        sync.RWMutex
	cert      *tls.Certificate
	status    Status
	files     [2]stamp
	nextCheck time.Time
}

func NewReloader(certFile, keyFile string) (*Reloader, error) {
	if certFile == "" || keyFile == "" {
		return nil, errors.New("certificate and key paths required")
	}
	r := &Reloader{status: Status{CertFile: certFile, KeyFile: keyFile}}
	if _, err := r.Reload(); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *Reloader) TLSConfig() *tls.Config {
	return &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: r.GetCertificate}
}

func (r *Reloader) GetCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	r.mu.RLock()
	if time.Now().Before(r.nextCheck) {
		cert := r.cert
		r.mu.RUnlock()
		return cert, nil
	}
	r.mu.RUnlock()
	r.mu.Lock()
	defer r.mu.Unlock()
	if !time.Now().Before(r.nextCheck) {
		_ = r.refresh(false)
	}
	return r.cert, nil
}

// refresh holds the write lock. Publish the new stamps and certificate together,
// and only after both files have been successfully read and validated.
func (r *Reloader) refresh(force bool) (err error) {
	r.nextCheck = time.Now().Add(checkInterval)
	defer func() {
		if err != nil {
			r.status.LastError = err.Error()
			slog.Warn("TLS certificate load failed", "error", err)
		}
	}()
	var files [2]stamp
	for i, path := range []string{r.status.CertFile, r.status.KeyFile} {
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		files[i] = stamp{info.Size(), info.ModTime()}
	}
	if !force && files == r.files && r.status.LastError == "" {
		return nil
	}
	cert, err := tls.LoadX509KeyPair(r.status.CertFile, r.status.KeyFile)
	if err != nil {
		return err
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		return err
	}
	cert.Leaf = leaf
	ips := make([]string, 0, len(leaf.IPAddresses))
	for _, ip := range leaf.IPAddresses {
		ips = append(ips, ip.String())
	}
	r.status = Status{
		Enabled:  true,
		CertFile: r.status.CertFile, KeyFile: r.status.KeyFile,
		Subject: leaf.Subject.String(), Issuer: leaf.Issuer.String(),
		DNSNames: append([]string{}, leaf.DNSNames...), IPAddresses: ips,
		NotBefore: leaf.NotBefore, NotAfter: leaf.NotAfter,
		LoadedAt: time.Now().UTC(),
	}
	r.files, r.cert = files, &cert
	return nil
}

func (r *Reloader) Reload() (Status, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	err := r.refresh(true)
	return r.snapshot(), err
}

func (r *Reloader) Status() Status {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.snapshot()
}

func (r *Reloader) snapshot() Status {
	s := r.status
	s.DNSNames = slices.Clone(s.DNSNames)
	s.IPAddresses = slices.Clone(s.IPAddresses)
	return s
}
