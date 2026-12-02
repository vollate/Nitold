package httpapi

import (
	"github.com/google/uuid"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestInvalidBatchJSON(t *testing.T) {
	a := new(API)
	ids := `"archive_ids":["` + uuid.NewString() + `"]`
	for _, tc := range []struct {
		fn   endpoint
		body string
	}{
		{a.batchFavorite, `{` + ids + `}`}, {a.batchFavorite, `{` + ids + `,"is_favorite":null}`}, {a.batchFavorite, `{` + ids + `,"is_favorite":"false"}`}, {a.batchReadStatus, `{"archive_ids":["not a UUID"]}`}, {a.batchLabels, `{` + ids + `,"labels":["x"]}`}, {a.memberships, `{` + ids + `} {}`},
	} {
		r := httptest.NewRequest("POST", "/", strings.NewReader(tc.body))
		w := httptest.NewRecorder()
		handle(tc.fn)(w, r)
		if w.Code != 400 {
			t.Errorf("%s: %d", tc.body, w.Code)
		}
	}
}
