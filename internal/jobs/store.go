package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nitold/internal/authz"
	"nitold/internal/cache"
)

type Store struct {
	pool  *pgxpool.Pool
	redis *cache.RedisClient
}

func NewStore(pool *pgxpool.Pool, redis *cache.RedisClient) *Store { return &Store{pool, redis} }

const cols = `id,library_id,archive_id,requested_by,kind,payload,status,priority,
    run_after,attempt,max_attempts,lease_owner,lease_until,lease_token,dedupe_key,
    cancel_requested,progress,event_seq,result,error_code,created_at,updated_at,finished_at`

func readJob(row pgx.Row) (Job, error) {
	var j Job
	err := row.Scan(&j.ID, &j.LibraryID, &j.ArchiveID, &j.RequestedBy, &j.Kind, &j.Payload, &j.Status, &j.Priority, &j.RunAfter, &j.Attempt, &j.MaxAttempts, &j.LeaseOwner, &j.LeaseUntil, &j.LeaseToken, &j.DedupeKey, &j.CancelRequested, &j.Progress, &j.EventSeq, &j.Result, &j.ErrorCode, &j.CreatedAt, &j.UpdatedAt, &j.FinishedAt)
	return j, err
}
func obj(p map[string]any) map[string]any {
	if p == nil {
		return map[string]any{}
	}
	return p
}

// Enqueue returns the active job and deduped=true on a dedupe-key conflict.
func (s *Store) Enqueue(ctx context.Context, in EnqueueInput) (Job, bool, error) {
	if in.Kind == "" {
		return Job{}, false, errors.New("missing job kind")
	}
	if in.MaxAttempts == 0 {
		in.MaxAttempts = 5
	}
	for {
		j, err := readJob(s.pool.QueryRow(ctx, `INSERT INTO qi.jobs(library_id,archive_id,requested_by,kind,payload,priority,dedupe_key,max_attempts)
        VALUES($1,$2,$3,$4,$5,$6,nullif($7,''),$8)
        ON CONFLICT(library_id,kind,dedupe_key)
        WHERE dedupe_key IS NOT NULL AND status IN ('queued','running')
        DO NOTHING RETURNING `+cols, in.LibraryID, in.ArchiveID, in.RequestedBy, in.Kind, obj(in.Payload), in.Priority, in.DedupeKey, in.MaxAttempts))
		if !errors.Is(err, pgx.ErrNoRows) {
			return j, false, err
		}
		// Under READ COMMITTED the conflicting insertion may have been invisible to
		// the first statement. Retry if it already finished before this new snapshot.
		j, err = readJob(s.pool.QueryRow(ctx, `SELECT `+cols+` FROM qi.jobs WHERE library_id IS NOT DISTINCT FROM $1 AND kind=$2 AND dedupe_key=$3 AND status IN ('queued','running')`, in.LibraryID, in.Kind, in.DedupeKey))
		if !errors.Is(err, pgx.ErrNoRows) {
			return j, err == nil, err
		}
	}
}

const ImportHTTPDelayMS = 8000

// Claim returns (nil, nil) when no runnable job is available.
// Serialize plugins for the same import, and automatic HTTP batches for
// the same plugin (including different libraries and watch events). Checking
// earlier queued rows as well as running ones prevents a second SKIP LOCKED
// worker from overtaking the head before its claim commits. Keep cooldowns
// between jobs in the queue, without occupying a worker or a connection.
func (s *Store) Claim(ctx context.Context, workerID uuid.UUID, lease time.Duration) (*Job, error) {
	if workerID == uuid.Nil || lease.Microseconds() < 1 {
		return nil, errors.New("invalid worker or lease")
	}
	j, err := readJob(s.pool.QueryRow(ctx, `UPDATE qi.jobs SET
        status='running',attempt=attempt+1,lease_owner=$1,
        lease_until=now()+$2::bigint*interval '1 microsecond',lease_token=lease_token+1,
        progress=0,result=CASE WHEN kind='plugin.batch' THEN result END,error_code=NULL,updated_at=now()
        WHERE id=(SELECT q.id FROM qi.jobs q WHERE q.status='queued' AND q.run_after<=now()
                  AND (NOT (q.payload ? 'import_group') OR NOT EXISTS (
                    SELECT FROM qi.jobs b WHERE b.kind='plugin.batch' AND b.payload ? 'import_group'
                      AND b.payload->>'import_group'=q.payload->>'import_group'
                      AND b.status IN ('queued','running')
                      AND (b.status='running' OR (b.created_at,b.id)<(q.created_at,q.id))))
                  AND (NOT (q.payload ? 'auto_http_plugin') OR NOT EXISTS (
                    SELECT FROM qi.jobs b WHERE b.kind='plugin.batch' AND b.payload ? 'auto_http_plugin'
                      AND b.payload->>'auto_http_plugin'=q.payload->>'auto_http_plugin'
                      AND coalesce(b.finished_at,'infinity') > now()-$3::int*interval '1 millisecond'
                      AND (b.status<>'queued' OR (b.created_at,b.id)<(q.created_at,q.id))))
                  ORDER BY q.priority DESC,q.run_after,q.id LIMIT 1 FOR UPDATE SKIP LOCKED)
        RETURNING `+cols, workerID, lease.Microseconds(), ImportHTTPDelayMS))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &j, nil
}

const fence = ` WHERE id=$1 AND status='running' AND lease_owner=$2 AND lease_token=$3 AND lease_until>clock_timestamp()`

func (s *Store) Heartbeat(ctx context.Context, jobID, workerID uuid.UUID, leaseToken int64, lease time.Duration, progress float64) (bool, error) {
	if lease.Microseconds() < 1 {
		return false, errors.New("invalid lease")
	}
	var cancel bool
	err := s.pool.QueryRow(ctx, `UPDATE qi.jobs SET lease_until=clock_timestamp()+$4::bigint*interval '1 microsecond',progress=CASE WHEN kind='plugin.batch' THEN progress ELSE $5 END,updated_at=now()`+fence+` RETURNING cancel_requested`, jobID, workerID, leaseToken, lease.Microseconds(), progress).Scan(&cancel)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrLeaseLost
	}
	return cancel, err
}
func readEvent(row pgx.Row) (JobEvent, error) {
	var e JobEvent
	err := row.Scan(&e.JobID, &e.Seq, &e.EventType, &e.Payload, &e.CreatedAt)
	return e, err
}

// AppendEvent commits the event and sequence atomically. Redis is only a wake-up.
func (s *Store) AppendEvent(ctx context.Context, jobID uuid.UUID, eventType string, payload map[string]any) (JobEvent, error) {
	return s.append(ctx, jobID, eventType, payload, nil)
}

// AppendOwnedEvent refuses events from cancelled jobs or stale workers.
func (s *Store) AppendOwnedEvent(ctx context.Context, j Job, kind string, p map[string]any) error {
	_, err := s.append(ctx, j.ID, kind, p, &j)
	return err
}
func (s *Store) append(ctx context.Context, id uuid.UUID, kind string, p map[string]any, owned *Job) (JobEvent, error) {
	snapshot := ""
	where := ` WHERE id=$1`
	args := []any{id, kind, obj(p)}
	if owned != nil {
		if kind == "scan.progress" {
			// Commit the public snapshot and its private event under the same fence.
			snapshot = `,result=($3::jsonb - 'rel_path')`
		}
		if kind == "plugin.progress" {
			snapshot = `,progress=($3::jsonb->>'done')::float8 / nullif(($3::jsonb->>'total')::float8,0),result=$3::jsonb || jsonb_build_object('completed',$3::jsonb->'done')`
		}
		where += ` AND status='running' AND lease_owner=$4 AND lease_token=$5 AND lease_until>clock_timestamp() AND NOT cancel_requested`
		args = append(args, owned.LeaseOwner, owned.LeaseToken)
	}
	e, err := readEvent(s.pool.QueryRow(ctx, `WITH bump AS (UPDATE qi.jobs SET event_seq=event_seq+1,updated_at=now()`+snapshot+where+` RETURNING id,event_seq)
        INSERT INTO qi.job_events(job_id,seq,event_type,payload)
        SELECT id,event_seq,$2,$3 FROM bump RETURNING job_id,seq,event_type,payload,created_at`, args...))
	if err == nil {
		_ = s.redis.PublishJobSeq(ctx, id, e.Seq)
	} else if owned != nil && errors.Is(err, pgx.ErrNoRows) {
		err = ErrLeaseLost
	}
	return e, err
}
func (s *Store) Complete(ctx context.Context, jobID, workerID uuid.UUID, leaseToken int64, result any) error {
	var raw json.RawMessage
	if result != nil {
		b, err := json.Marshal(result)
		if err != nil {
			return err
		}
		raw = b
	}
	// The completion event is derived from the committed result under the
	// same lease fence. A cancel, rollback or retry cannot leave a stray
	// scan.completed event in the replay stream.
	var seq *int64
	err := s.pool.QueryRow(ctx, `WITH finished AS (UPDATE qi.jobs SET
        status=CASE WHEN cancel_requested THEN 'cancelled' ELSE 'succeeded' END::qi.job_status,
        result=CASE WHEN NOT cancel_requested THEN $4::jsonb
                    WHEN kind='plugin.batch' THEN coalesce($4::jsonb,result) END,
        event_seq=event_seq+CASE WHEN kind=$5 AND NOT cancel_requested AND $4::jsonb IS NOT NULL THEN 1 ELSE 0 END,
        progress=CASE WHEN cancel_requested THEN progress ELSE 1 END,
        finished_at=now(),updated_at=now(),lease_owner=NULL,lease_until=NULL`+fence+`
        RETURNING id,kind,event_seq,result), emitted AS (
        INSERT INTO qi.job_events(job_id,seq,event_type,payload)
        SELECT id,event_seq,'scan.completed',jsonb_build_object('report',result) FROM finished WHERE kind=$5 AND result IS NOT NULL
        RETURNING seq)
        SELECT (SELECT seq FROM emitted) FROM finished`, jobID, workerID, leaseToken, raw, KindLibraryScan).Scan(&seq)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrLeaseLost
	}
	if err == nil && seq != nil {
		_ = s.redis.PublishJobSeq(ctx, jobID, *seq)
	}
	return err
}

const retry = `status=CASE WHEN cancel_requested THEN 'cancelled' WHEN attempt<max_attempts THEN 'queued' ELSE 'failed' END::qi.job_status,
        finished_at=CASE WHEN cancel_requested OR attempt>=max_attempts THEN now() END,updated_at=now(),lease_owner=NULL,lease_until=NULL`

func (s *Store) Fail(ctx context.Context, jobID, workerID uuid.UUID, leaseToken int64, errCode string, retryAfter time.Duration) error {
	return s.fail(ctx, jobID, workerID, leaseToken, errCode, retryAfter, nil)
}

// Finalize invocations left running by a lost lease or interrupted handler.
// The job update and run repair commit together; a stale worker cannot later
// publish a patch because it no longer owns a running job.
const repairPluginRuns = `, repaired AS (
        UPDATE qi.plugin_runs r SET status=(CASE WHEN j.status='cancelled' THEN 'cancelled' ELSE 'failed' END)::qi.plugin_run_status,
          finished_at=now(),error_code=CASE WHEN j.status='cancelled' THEN 'cancelled' ELSE coalesce(j.error_code,'execution_failed') END
        FROM finished j WHERE r.job_id=j.id AND r.status='running' AND j.kind IN ('plugin.batch','plugin.run')
    )`

func (s *Store) fail(ctx context.Context, jobID, workerID uuid.UUID, leaseToken int64, errCode string, retryAfter time.Duration, counts *PluginCounts) error {
	var result any
	if counts != nil {
		result = counts.Result()
	}
	var id uuid.UUID
	err := s.pool.QueryRow(ctx, `WITH finished AS (UPDATE qi.jobs SET `+retry+`,
        result=CASE WHEN kind='plugin.batch' AND (cancel_requested OR attempt>=max_attempts) THEN coalesce($6::jsonb,result) END,
        progress=CASE WHEN kind='plugin.batch' AND $6::jsonb IS NOT NULL THEN ($6::jsonb->>'done')::float8 / nullif(($6::jsonb->>'total')::float8,0) ELSE progress END,
        error_code=CASE WHEN NOT cancel_requested THEN nullif($4,'') END,run_after=now()+$5::bigint*interval '1 microsecond'`+fence+`
        RETURNING id,kind,status,error_code)`+repairPluginRuns+` SELECT id FROM finished`, jobID, workerID, leaseToken, errCode, max(int64(0), retryAfter.Microseconds()), result).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrLeaseLost
	}
	return err
}
func (s *Store) Cancel(ctx context.Context, jobID uuid.UUID) error {
	tag, err := s.pool.Exec(ctx, `UPDATE qi.jobs SET cancel_requested=true,error_code=NULL,status=CASE WHEN status='queued' THEN 'cancelled' ELSE status END,finished_at=CASE WHEN status='queued' THEN now() ELSE finished_at END,updated_at=now() WHERE id=$1 AND status IN ('running','queued')`, jobID)
	if err == nil && tag.RowsAffected() == 0 {
		_, err = s.Get(ctx, jobID)
	}
	return err
}
func (s *Store) ReapExpired(ctx context.Context) (int64, error) {
	var n int64
	err := s.pool.QueryRow(ctx, `WITH finished AS (UPDATE qi.jobs SET `+retry+`,
        result=CASE WHEN kind IN ('plugin.batch','plugin.run') AND (cancel_requested OR attempt>=max_attempts) THEN result END,
        error_code=CASE WHEN NOT cancel_requested THEN 'lease_expired' END,run_after=now() WHERE status='running' AND lease_until<=now()
        RETURNING id,kind,status,error_code)`+repairPluginRuns+` SELECT count(*) FROM finished`).Scan(&n)
	return n, err
}

// PruneEvents keeps active jobs' replay streams intact and commits each batch separately.
func (s *Store) PruneEvents(ctx context.Context, retention time.Duration) (int64, error) {
	if retention <= 0 {
		return 0, nil
	}
	const batchSize = 5000
	var total int64
	for ctx.Err() == nil {
		tag, err := s.pool.Exec(ctx, `WITH expired AS (
            SELECT e.job_id,e.seq FROM qi.job_events e JOIN qi.jobs j ON j.id=e.job_id
            WHERE e.created_at < now() - $1::bigint * interval '1 microsecond'
              AND j.status NOT IN ('queued','running')
            ORDER BY e.created_at LIMIT $2
        ) DELETE FROM qi.job_events e USING expired x WHERE e.job_id=x.job_id AND e.seq=x.seq`, retention.Microseconds(), batchSize)
		if err != nil {
			return total, err
		}
		total += tag.RowsAffected()
		if tag.RowsAffected() < batchSize {
			break
		}
	}
	return total, ctx.Err()
}

func (s *Store) Get(ctx context.Context, id uuid.UUID) (Job, error) {
	return readJob(s.pool.QueryRow(ctx, `SELECT `+cols+` FROM qi.jobs WHERE id=$1`, id))
}
func bound(n int) int {
	if n <= 0 {
		return 100
	}
	return min(n, 1000)
}
func (s *Store) List(ctx context.Context, f ListFilter) ([]Job, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+cols+` FROM qi.jobs
        WHERE ($1::uuid IS NULL OR library_id=$1) AND ($2::uuid IS NULL OR archive_id=$2)
          AND ($3::uuid IS NULL OR requested_by=$3) AND ($4='' OR kind=$4)
          AND ($5='' OR status::text=$5) ORDER BY created_at DESC,id LIMIT $6`, f.LibraryID, f.ArchiveID, f.RequestedBy, f.Kind, f.Status, bound(f.Limit))
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Job, error) { return readJob(r) })
}
func (s *Store) ListEventsAfter(ctx context.Context, id uuid.UUID, afterSeq int64, limit int) ([]JobEvent, error) {
	return s.listEventsAfter(ctx, id, afterSeq, limit, false)
}

// PublicEventsAfter never reads plugin logs. Job visibility is intentionally
// broader than per-run archive authorization; clients use the runs endpoint.
func (s *Store) PublicEventsAfter(ctx context.Context, id uuid.UUID, afterSeq int64, limit int) ([]JobEvent, error) {
	return s.listEventsAfter(ctx, id, afterSeq, limit, true)
}

func (s *Store) listEventsAfter(ctx context.Context, id uuid.UUID, afterSeq int64, limit int, public bool) ([]JobEvent, error) {
	rows, err := s.pool.Query(ctx, `SELECT job_id,seq,event_type,payload,created_at FROM qi.job_events
        WHERE job_id=$1 AND seq>$2 AND (NOT $4 OR event_type<>'plugin.log') ORDER BY seq LIMIT $3`, id, afterSeq, bound(limit), public)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (JobEvent, error) { return readEvent(r) })
}

// Visible applies caller and archive scope in SQL before pagination. Nil jobID
// (uuid.Nil) lists jobs; all other filters only narrow this scope.
func (s *Store) Visible(ctx context.Context, p *authz.UserPolicy, jobID uuid.UUID, library *uuid.UUID, status string, limit int) ([]Job, error) {
	var managed []uuid.UUID
	for lib := range p.Libraries {
		if p.HasLibraryManage(lib) {
			managed = append(managed, lib)
		}
	}
	admin := p.Role == authz.RoleAdmin && p.Status == "active"
	var id *uuid.UUID
	if jobID != uuid.Nil {
		id = &jobID
	}
	f := authz.BuildArchiveSQL(*p, nil, false, 8)
	rows, err := s.pool.Query(ctx, `SELECT `+cols+` FROM qi.jobs j WHERE ($1::uuid IS NULL OR j.id=$1) AND ($2::uuid IS NULL OR j.library_id=$2) AND ($3='' OR j.status::text=$3) AND ($4 OR ((j.requested_by=$5 OR j.library_id=ANY($6::uuid[])) AND (j.archive_id IS NULL OR EXISTS(SELECT FROM qi.archives a WHERE a.id=j.archive_id AND `+f.SQL+`)))) ORDER BY j.created_at DESC,j.id LIMIT $7`, append([]any{id, library, status, admin, p.UserID, managed, limit}, f.Args...)...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Job, error) { return readJob(r) })
}
