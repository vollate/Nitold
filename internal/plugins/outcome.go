package plugins

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"nitold/internal/auth"
	"nitold/internal/catalog"
	"nitold/internal/jobs"
)

var errConfigUnavailable = fmt.Errorf("%w: plugin configuration unavailable", pgx.ErrNoRows)
var errLoginUnavailable = fmt.Errorf("%w: linked login unavailable", errDenied)

// RunError identifies the exact failed invocation. Logs still require the
// normal history endpoint's archive and requester authorization checks.
type RunError struct {
	JobID uuid.UUID
	cause error
}

func (e *RunError) Error() string { return runErrorCode(e.cause) }
func (e *RunError) Unwrap() error { return e.cause }

func SchemaMismatch(err error) bool {
	var db *pgconn.PgError
	return errors.As(err, &db) && (db.Code == "42703" || db.Code == "42P01") // undefined column or table
}

// Failure codes, unlike exceptions or upstream data, are safe to persist and
// return to clients. A JS runtime (including the sidecar) cannot invent codes.
type executionFailure string

func (e executionFailure) Error() string { return string(e) }
func (e executionFailure) Unwrap() error {
	if e == "runtime_unavailable" {
		return ErrRuntimeUnavailable
	}
	return errExecution
}

func safeExecutionFailure(code string) executionFailure {
	switch code {
	case "network_error", "auth_failed", "parse_error", "upstream_error", "timeout", "permission_denied", "runtime_unavailable":
		return executionFailure(code)
	default:
		return "execution_failed"
	}
}

// ExecutionFailureCode is for immediate HTTP failures. Setup/validation and
// authorization errors retain their normal HTTP status mappings.
func ExecutionFailureCode(e error) (string, bool) {
	var failure executionFailure
	if errors.As(e, &failure) {
		return string(failure), true
	}
	if errors.Is(e, context.DeadlineExceeded) {
		return "timeout", true
	}
	return "", false
}

func runErrorCode(e error) string {
	var failure executionFailure
	switch {
	case errors.Is(e, context.Canceled):
		return "cancelled"
	case errors.Is(e, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(e, ErrRuntimeUnavailable):
		return "runtime_unavailable"
	case errors.As(e, &failure):
		return string(failure)
	case SchemaMismatch(e):
		return "plugin_schema_mismatch"
	case errors.Is(e, errConfigUnavailable):
		return "config_unavailable"
	case errors.Is(e, errLoginUnavailable):
		return "login_unavailable"
	case errors.Is(e, ErrConflict):
		return "conflict"
	case errors.Is(e, errDenied), errors.Is(e, auth.ErrForbidden):
		return "permission_denied"
	case errors.Is(e, pgx.ErrNoRows):
		return "unavailable"
	case errors.Is(e, ErrInvalid), errors.Is(e, catalog.ErrInvalidInput), errors.Is(e, catalog.ErrSystemLabelImmutable):
		return "invalid_result"
	default:
		return "execution_failed"
	}
}

func countStep(p *jobs.PluginCounts, changed, failed bool) {
	p.Done++
	switch {
	case failed:
		p.Failed++
	case changed:
		p.Changed++
	default:
		p.Unchanged++
	}
}

// Report the effective delta, not whether the plugin returned a non-empty
// object. Compare labels by canonical key (including dictionary aliases).
// Removing and adding the same label leaves it attached, as in PatchArchive.
func hasChanges(ctx context.Context, tx pgx.Tx, v snapshot, patch catalog.UpdateArchiveInput, clearCover bool) (bool, error) {
	changed := patch.Title != nil && *patch.Title != v.Title ||
		patch.Description != nil && *patch.Description != v.Description ||
		patch.SourceURL != nil && (*patch.SourceURL == "" && v.SourceURL != nil || *patch.SourceURL != "" && (v.SourceURL == nil || *patch.SourceURL != *v.SourceURL)) ||
		patch.CoverPageNo != nil && (v.cover == nil || *patch.CoverPageNo != *v.cover) || clearCover && v.cover != nil
	if len(patch.AddLabels)+len(patch.RemoveLabels) == 0 {
		return changed, nil
	}
	keys := make(map[string]bool)
	add := make(map[string]bool)
	for _, list := range [][]string{patch.RemoveLabels, patch.AddLabels} {
		for _, raw := range list {
			ns, name, e := catalog.ParseLabel(raw)
			if e != nil {
				return false, ErrInvalid
			}
			keys[ns+":"+name] = true
		}
	}
	for _, raw := range patch.AddLabels {
		ns, name, _ := catalog.ParseLabel(raw) // already checked above
		add[ns+":"+name] = true
	}
	rows, e := tx.Query(ctx, `with resolved as (
 select normalized_key,id,is_system as forbidden from qi.labels where normalized_key=any($2::text[])
 union all
 select x.normalized_key,l.id,l.is_system or x.namespace_key<>l.namespace_key from qi.label_aliases x join qi.labels l on l.id=x.label_id where x.normalized_key=any($2::text[])
 ) select r.normalized_key,r.id,r.forbidden,al.label_id is not null from resolved r
 left join qi.archive_labels al on al.archive_id=$1 and al.label_id=r.id`, v.ID, slices.Sorted(maps.Keys(keys)))
	if e != nil {
		return false, e
	}
	defer rows.Close()
	type labelChange struct{ attached, add bool }
	ids := make(map[int64]labelChange)
	for rows.Next() {
		var key string
		var id int64
		var forbidden, attached bool
		if e := rows.Scan(&key, &id, &forbidden, &attached); e != nil {
			return false, e
		}
		if forbidden {
			return false, errDenied
		}
		ids[id] = labelChange{attached: attached, add: ids[id].add || add[key]}
		delete(add, key)
	}
	if e = rows.Err(); e != nil {
		return false, e
	}
	for _, l := range ids {
		changed = changed || l.attached != l.add
	}
	return changed || len(add) > 0, nil
}
