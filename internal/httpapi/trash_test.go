package httpapi

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"nitold/internal/catalog"
)

func TestTrashErrors(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
		code   string
	}{
		{catalog.ErrArchiveBusy, 409, "archive_busy"},
		{catalog.ErrTrashStorageReadOnly, 409, "trash_storage_readonly"},
		{catalog.ErrTrashDeleteFailed, 500, "trash_delete_failed"},
		{&pgconn.PgError{Code: "55006", Message: "archive has active running jobs"}, 409, "archive_busy"},
		{&pgconn.PgError{Code: "55006", Message: "library has active running jobs"}, 409, "busy"},
	} {
		w := httptest.NewRecorder()
		failure(w, tc.err)
		var result struct{ Code string }
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != tc.status || result.Code != tc.code {
			t.Errorf("%v: got %d %s", tc.err, w.Code, w.Body)
		}
	}
}
