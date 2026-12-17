// Package jobs implements the durable, fenced background queue. Authorization
// belongs to callers: Get/List/Cancel and event reads are not policy filters.
package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
)

const KindCoversGenerate = "covers.generate"
const KindLibraryScan = "library.scan"
const KindPluginBatch = "plugin.batch"
const KindPluginRun = "plugin.run"

// PluginCounts describes completed steps, not search hits. Cancelled or
// unstarted steps need not contribute to Done.
type PluginCounts struct {
	Done      int `json:"done"`
	Total     int `json:"total"`
	Failed    int `json:"failed"`
	Changed   int `json:"changed"`
	Unchanged int `json:"unchanged"`
}

func (p PluginCounts) Event() map[string]any {
	return map[string]any{"done": p.Done, "total": p.Total, "failed": p.Failed, "changed": p.Changed, "unchanged": p.Unchanged}
}

func (p PluginCounts) Result() map[string]any {
	v := p.Event()
	v["completed"] = p.Done // legacy result field
	return v
}

var ErrLeaseLost = errors.New("job lease lost")

type EnqueueInput struct {
	LibraryID, ArchiveID, RequestedBy *uuid.UUID
	Kind                              string
	Payload                           map[string]any
	Priority                          int16
	DedupeKey                         string // empty disables deduplication
	MaxAttempts                       int    // zero selects the schema default, 5
}
type Job struct {
	ID              uuid.UUID       `json:"id"`
	LibraryID       *uuid.UUID      `json:"library_id,omitempty"`
	ArchiveID       *uuid.UUID      `json:"archive_id,omitempty"`
	RequestedBy     *uuid.UUID      `json:"requested_by,omitempty"`
	Kind            string          `json:"kind"`
	Payload         json.RawMessage `json:"payload"`
	Status          string          `json:"status"`
	Priority        int16           `json:"priority"`
	RunAfter        time.Time       `json:"run_after"`
	Attempt         int             `json:"attempt"`
	MaxAttempts     int             `json:"max_attempts"`
	LeaseOwner      *uuid.UUID      `json:"lease_owner,omitempty"`
	LeaseUntil      *time.Time      `json:"lease_until,omitempty"`
	LeaseToken      int64           `json:"lease_token"`
	DedupeKey       *string         `json:"dedupe_key,omitempty"`
	CancelRequested bool            `json:"cancel_requested"`
	Progress        float64         `json:"progress"`
	EventSeq        int64           `json:"event_seq"`
	Result          json.RawMessage `json:"result,omitempty"`
	ErrorCode       *string         `json:"error_code,omitempty"`
	CreatedAt       time.Time       `json:"created_at"`
	UpdatedAt       time.Time       `json:"updated_at"`
	FinishedAt      *time.Time      `json:"finished_at,omitempty"`
}
type JobEvent struct {
	JobID     uuid.UUID       `json:"job_id"`
	Seq       int64           `json:"seq"`
	EventType string          `json:"event_type"`
	Payload   json.RawMessage `json:"payload"`
	CreatedAt time.Time       `json:"created_at"`
}
type ListFilter struct {
	LibraryID, ArchiveID, RequestedBy *uuid.UUID
	Kind, Status                      string
	Limit                             int
}

// Handler reports fractional progress. It must stop promptly on cancellation
// and tolerate retries: leases fence database transitions, not external I/O.
type Handler func(ctx context.Context, job Job, progress func(float64)) (any, error)
