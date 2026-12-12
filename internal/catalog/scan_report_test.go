package catalog

import (
	"encoding/json"
	"errors"
	"io/fs"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestScanReportLimits(t *testing.T) {
	for _, path := range []string{"bad.zip", strings.Repeat("界<&>", 1024) + ".zip"} {
		r := ScanReport{}
		budget := scanErrorBudget
		for range 140 {
			r.addFailure(path, &fs.PathError{Op: "open", Path: "/private/scratch", Err: errors.New("denied\x00")}, &budget)
		}
		if r.Failed != 140 || len(r.Errors) == 0 || len(r.Errors) > 100 || r.ErrorsOmitted != 140-len(r.Errors) {
			t.Fatal(r)
		}
		for _, s := range r.Errors {
			if len(s) > 1282 || !utf8.ValidString(s) || strings.ContainsAny(s, "\x00/") || !strings.Contains(s, ".zip: open: denied") {
				t.Fatal(s)
			}
		}
		b, err := json.Marshal(map[string]any{"report": r})
		if err != nil || len(b) > 15<<10 {
			t.Fatal(len(b), err)
		}
		if path == "bad.zip" && len(r.Errors) != 100 || path != "bad.zip" && len(r.Errors) == 100 {
			t.Fatal("wrong limiting budget", len(r.Errors))
		}
	}
}
