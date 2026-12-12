package catalog

import (
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgconn"

	"nitold/internal/media"
)

// Leave room for counters, JSONB whitespace and the completion event envelope.
const scanErrorBudget = 14 << 10

// Decoder subprocesses (and historical jobs) can return unstructured errors,
// including host paths. Retain the library item ID, not those server details.
var hostPath = regexp.MustCompile(`(?:^|[[:space:]"'=:(\[])(?:/|[a-zA-Z]:[\\/]|\\\\)`)

func ScanDisplayPath(path string) string {
	drive := len(path) >= 2 && path[1] == ':' && (path[0] >= 'a' && path[0] <= 'z' || path[0] >= 'A' && path[0] <= 'Z')
	if path != "" && (drive || !fs.ValidPath(path) || !filepath.IsLocal(path) || strings.ContainsAny(path, "\\\x00")) {
		return "[invalid item path]"
	}
	return scanText(path, 512)
}

// BoundLegacyErrors applies current display and payload limits to persisted
// pre-errors_omitted reports without rewriting the job or its event history.
func (r *ScanReport) BoundLegacyErrors() {
	old, failed := r.Errors, r.Failed
	r.Errors, r.Failed, r.ErrorsOmitted = []string{}, 0, 0
	budget := scanErrorBudget
	for _, msg := range old {
		path, reason, ok := strings.Cut(msg, ": ")
		if ok {
			r.addFailure(path, errors.New(reason), &budget)
		}
	}
	r.Failed = failed
	r.ErrorsOmitted = max(0, failed-len(r.Errors))
}

func (r *ScanReport) addFailure(path string, err error, remaining *int) {
	r.Failed++
	r.ErrorsOmitted++
	if len(r.Errors) >= 100 || *remaining <= 0 {
		return
	}
	var pe *fs.PathError
	var db *pgconn.PgError
	var conn *pgconn.ConnectError
	var reason string
	switch {
	case errors.Is(err, media.ErrToolUnavailable):
		reason = "media tool unavailable (check Poppler installation)"
	case errors.As(err, &pe):
		reason = pe.Op + ": " + pe.Err.Error() // omit server paths
	case errors.As(err, &db):
		reason = "database error (SQLSTATE " + db.Code + ")"
	case errors.As(err, &conn):
		reason = "database connection error"
	default:
		reason = strings.TrimPrefix(err.Error(), strconv.Quote(path)+" ")
	}
	if hostPath.MatchString(reason) {
		reason = "server path omitted from diagnostic"
	}
	msg := ScanDisplayPath(path) + ": " + scanText(reason, 768)
	encoded, _ := json.Marshal(msg)
	cost := len(encoded) + 2
	if cost > *remaining {
		return
	}
	*remaining -= cost
	r.Errors = append(r.Errors, msg)
	r.ErrorsOmitted--
}

// Preserve both ends (including the extension) and never split a UTF-8 rune.
func scanText(s string, limit int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return '�'
		}
		return r
	}, s)
	if len(s) <= limit {
		return s
	}
	a, b := limit/2-2, len(s)-limit/2+2
	for !utf8.RuneStart(s[a]) {
		a--
	}
	for !utf8.RuneStart(s[b]) {
		b++
	}
	return s[:a] + "…" + s[b:]
}
