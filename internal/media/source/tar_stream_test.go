package source

import (
	"archive/tar"
	"bytes"
	"testing"
)

func TestTARPhysicalBudgetCountsHeaders(t *testing.T) {
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	if err := w.WriteHeader(&tar.Header{Name: "p.png", Mode: 0600}); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	visit := func(string, *tar.Header, *tar.Reader) error { return nil }
	for _, delta := range []int64{0, -1} {
		err := visitTARStream(t.Context(), bytes.NewReader(b.Bytes()), int64(b.Len())+delta, visit)
		if (err == nil) != (delta == 0) {
			t.Fatalf("delta=%d: %v", delta, err)
		}
	}
}
