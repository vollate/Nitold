package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"nitold/internal/auth"
	"nitold/internal/authz"
	"nitold/internal/catalog"
	"nitold/internal/jobs"
)

// Select explicit public fields. Queue payloads, leases and scanner paths are internal.
type jobDTO struct {
	ID              uuid.UUID       `json:"id"`
	LibraryID       *uuid.UUID      `json:"library_id,omitempty"`
	ArchiveID       *uuid.UUID      `json:"archive_id,omitempty"`
	Kind            string          `json:"kind"`
	Status          string          `json:"status"`
	Progress        float64         `json:"progress"`
	Attempt         int             `json:"attempt"`
	MaxAttempts     int             `json:"max_attempts"`
	CancelRequested bool            `json:"cancel_requested"`
	Result          json.RawMessage `json:"result,omitempty"`
	ErrorCode       *string         `json:"error_code,omitempty"`
	CreatedAt       time.Time       `json:"created_at"`
	UpdatedAt       time.Time       `json:"updated_at"`
	FinishedAt      *time.Time      `json:"finished_at,omitempty"`
}

func (s scope) canSeeScanDetails(j jobs.Job) bool {
	return j.Kind == jobs.KindLibraryScan && j.LibraryID != nil && s.policy.HasLibraryRead(*j.LibraryID) && s.policy.HasLibraryManage(*j.LibraryID)
}

// A plugin job may summarize archives the viewer cannot access anymore.
// Never put per-archive IDs, names, or errors in either public count snapshot.
func publicPluginCounts(raw json.RawMessage) json.RawMessage {
	var in map[string]json.RawMessage
	if json.Unmarshal(raw, &in) != nil {
		return nil
	}
	out := make(map[string]int, 6)
	for _, key := range []string{"done", "total", "failed", "changed", "unchanged", "completed"} {
		var n *int
		if json.Unmarshal(in[key], &n) == nil && n != nil && *n >= 0 && *n <= 200 {
			out[key] = *n
		}
	}
	b, _ := json.Marshal(out)
	return b
}

func (s scope) publicResult(j jobs.Job, raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return nil
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return nil
	}
	if j.Kind == jobs.KindPluginBatch || j.Kind == jobs.KindPluginRun {
		return publicPluginCounts(raw)
	}
	if !s.canSeeScanDetails(j) {
		delete(m, "errors")
		delete(m, "errors_omitted")
		if j.Kind == jobs.KindLibraryScan {
			delete(m, "current")
		}
	} else if m["errors"] != nil && m["errors_omitted"] == nil {
		var historical catalog.ScanReport
		if json.Unmarshal(raw, &historical) != nil {
			return nil
		}
		historical.BoundLegacyErrors()
		b, _ := json.Marshal(historical)
		return b
	}
	delete(m, "rel_path")
	b, _ := json.Marshal(m)
	return b
}
func (s scope) job(j jobs.Job) jobDTO {
	return jobDTO{ID: j.ID, LibraryID: j.LibraryID, ArchiveID: j.ArchiveID,
		Kind: j.Kind, Status: j.Status, Progress: j.Progress, Attempt: j.Attempt, MaxAttempts: j.MaxAttempts,
		CancelRequested: j.CancelRequested, Result: s.publicResult(j, j.Result), ErrorCode: j.ErrorCode,
		CreatedAt: j.CreatedAt, UpdatedAt: j.UpdatedAt, FinishedAt: j.FinishedAt}
}
func (a *API) enqueueScan(s scope, w http.ResponseWriter, r *http.Request) error {
	if !s.policy.HasLibraryRead(s.id) {
		return pgx.ErrNoRows
	}
	if !s.policy.HasLibraryManage(s.id) {
		return auth.ErrForbidden
	}
	j, _, e := a.Jobs.Enqueue(s, jobs.EnqueueInput{Kind: jobs.KindLibraryScan, LibraryID: &s.id, RequestedBy: &s.user, DedupeKey: "scan"})
	return reply(w, 202, map[string]any{"job": s.job(j)}, e)
}

// Filter before ORDER/LIMIT; single-job access and SSE reuse this exact predicate.
func (a *API) visibleJobs(s scope, lib *uuid.UUID, status string, limit int) ([]jobs.Job, error) {
	return a.Jobs.Visible(s, s.policy, s.id, lib, status, limit)
}
func (a *API) listJobs(s scope, w http.ResponseWriter, r *http.Request) error {
	lib, e := libraryFilter(r)
	if e != nil {
		return e
	}
	limit, _, e := pagination(r)
	if e != nil {
		return e
	}
	status := r.URL.Query().Get("status")
	switch status {
	case "", "queued", "running", "succeeded", "failed", "cancelled":
	default:
		return auth.ErrInvalidInput
	}
	v, e := a.visibleJobs(s, lib, status, limit)
	out := make([]jobDTO, len(v))
	for i := range v {
		out[i] = s.job(v[i])
	}
	return items(w, out, e)
}
func (a *API) visibleJob(s scope) (jobs.Job, error) {
	v, e := a.visibleJobs(s, nil, "", 1)
	if e != nil {
		return jobs.Job{}, e
	}
	if len(v) == 0 {
		return jobs.Job{}, pgx.ErrNoRows
	}
	return v[0], nil
}
func (a *API) oneJob(s scope, w http.ResponseWriter, r *http.Request) error {
	j, e := a.visibleJob(s)
	if e == nil && r.Method == "POST" {
		if e = a.Jobs.Cancel(s, s.id); e == nil {
			j, e = a.visibleJob(s)
		}
	}
	return reply(w, 200, s.job(j), e)
}
func (a *API) events(s scope, w http.ResponseWriter, r *http.Request) error {
	var seq int64
	var e error
	if last := r.Header.Get("Last-Event-ID"); last != "" {
		seq, e = strconv.ParseInt(last, 10, 64)
		if e != nil || seq < 0 {
			return auth.ErrInvalidInput
		}
	}
	cookie, e := r.Cookie(a.cookieName())
	if e != nil {
		return auth.ErrSessionInvalid
	}
	check := func() (jobs.Job, error) {
		p, e := a.Auth.AuthenticateSession(s, cookie.Value)
		if e != nil {
			return jobs.Job{}, e
		}
		if p.User.ID != s.user {
			return jobs.Job{}, auth.ErrSessionInvalid
		}
		s.policy, e = a.ACL.Load(s, s.user)
		if e != nil {
			return jobs.Job{}, e
		}
		return a.visibleJob(s)
	}
	if _, e = check(); e != nil {
		return e
	}
	f, ok := w.(http.Flusher)
	if !ok {
		return fmt.Errorf("streaming unavailable")
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(200)
	f.Flush()
	jobID := s.id
	ctx, stop := context.WithCancel(s.Context)
	defer stop()
	wake := make(chan struct{}, 1)
	go func() {
		_ = a.Redis.SubscribeJob(ctx, jobID, func() {
			select {
			case wake <- struct{}{}:
			default:
			}
		})
	}()
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		j, e := check()
		if e != nil {
			return nil
		}
		evs, e := a.Jobs.PublicEventsAfter(s, s.id, seq, 64)
		if e != nil {
			return nil
		}
		for _, ev := range evs {
			if ev.EventType == "plugin.progress" {
				ev.Payload = publicPluginCounts(ev.Payload)
			}
			if ev.EventType == "scan.progress" || ev.EventType == "scan.completed" || ev.EventType == "covers.progress" || ev.EventType == "covers.completed" {
				var m map[string]json.RawMessage
				if json.Unmarshal(ev.Payload, &m) != nil {
					return nil
				}
				delete(m, "rel_path")
				// Library jobs can include archives hidden by label ACLs. Their
				// titles and per-archive errors are not public job metadata.
				if ev.EventType == "covers.progress" && s.policy.Role != authz.RoleAdmin || ev.EventType == "scan.progress" && !s.canSeeScanDetails(j) {
					delete(m, "current")
				}
				if raw := m["report"]; raw != nil {
					m["report"] = s.publicResult(j, raw)
				}
				ev.Payload, _ = json.Marshal(m)
			}
			b, e := json.Marshal(ev)
			if e != nil {
				return nil
			}
			if _, e = fmt.Fprintf(w, "id: %d\nevent: job_event\ndata: %s\n\n", ev.Seq, b); e != nil {
				return nil
			}
			seq = ev.Seq
			f.Flush()
		}
		if len(evs) == 64 {
			continue
		}
		// This page exhausted the public events. Private or pruned trailing
		// sequence numbers must not prevent a terminal status frame.
		if j.FinishedAt != nil {
			b, _ := json.Marshal(s.job(j))
			fmt.Fprintf(w, "event: status\ndata: %s\n\n", b)
			f.Flush()
			return nil
		}
		select {
		case <-s.Done():
			return nil
		case <-t.C:
		case <-wake:
		}
	}
}
