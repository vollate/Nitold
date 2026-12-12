package httpapi

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	"nitold/internal/authz"
	"nitold/internal/jobs"
)

func TestScanJobResultAuthorization(t *testing.T) {
	lib := uuid.New()
	p := authz.UserPolicy{Status: "active", Role: authz.RoleManager, Libraries: map[uuid.UUID]authz.LibraryScope{lib: {CanManage: true}}}
	s := scope{policy: &p}
	j := jobs.Job{Kind: jobs.KindLibraryScan, LibraryID: &lib, Result: json.RawMessage(`{"failed":3,"rel_path":"never public","errors":["sub/book.zip: invalid manifest length","bad.zip: open /private/scratch/tmp: denied"]}`)}
	check := func(details bool) {
		t.Helper()
		b := string(s.job(j).Result)
		if strings.Contains(b, "/private") || strings.Contains(b, "never public") || !strings.Contains(b, `"failed":3`) || strings.Contains(b, "sub/book.zip: invalid manifest length") != details || strings.Contains(b, `"errors_omitted":1`) != details {
			t.Fatal(b)
		}
	}
	check(true)
	p.Libraries[lib] = authz.LibraryScope{}
	check(false)
	p.Role = authz.RoleAdmin
	check(true)
	j.Kind = jobs.KindCoversGenerate
	check(false)
}
