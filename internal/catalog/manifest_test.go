package catalog

import (
	"crypto/sha256"
	"strconv"
	"strings"
	"testing"

	"nitold/internal/media"
)

func TestManifestBudgets(t *testing.T) {
	ps := make([]media.PageInfo, media.MaxArchivePages+1)
	for i := range ps {
		ps[i] = media.PageInfo{PageNo: i + 1, MemberKey: strconv.Itoa(i), SourceBytes: 1}
	}
	ps[0].SourceBytes = media.MaxSourcePageBytes
	for _, n := range []int{1, media.MaxArchivePages} {
		sum, err := manifestHash(ps[:n])
		if err != nil || len(sum) != sha256.Size {
			t.Fatalf("%d: %x, %v", n, sum, err)
		}
	}
	for n, want := range map[int]string{0: "no indexable image pages", len(ps): "too many pages"} {
		if _, err := manifestHash(ps[:n]); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%d: %v", n, err)
		}
	}
	for _, key := range []string{"a\xff.png", "bad\x00.png", "", "../p.jpg", ps[0].MemberKey} {
		bad := ps[1]
		bad.MemberKey = key
		if _, err := manifestHash([]media.PageInfo{ps[0], bad}); err == nil {
			t.Fatalf("accepted invalid or duplicate key %q", key)
		}
	}
	ps[0].SourceBytes++
	if _, err := manifestHash(ps[:1]); err == nil {
		t.Fatal("oversized source page accepted")
	}
	n := media.MaxArchiveExpandedBytes / media.MaxSourcePageBytes
	for i := range ps[:n+1] {
		ps[i].SourceBytes = media.MaxSourcePageBytes
	}
	if _, err := manifestHash(ps[:n]); err != nil {
		t.Fatal(err)
	}
	if _, err := manifestHash(ps[:n+1]); err == nil {
		t.Fatal("aggregate expansion limit ignored")
	}
}
