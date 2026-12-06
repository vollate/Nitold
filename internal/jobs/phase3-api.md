# Phase 3 handoff: queue, scanner and LANraragi importer

```go
store := jobs.NewStore(pool, redisClient) // nil Redis is supported
runner := jobs.NewRunner(store, cfg.JobWorkers)
runner.RegisterLibraryScan(scanner)
go runner.Run(appCtx) // arrange to wait for Run to return before closing pool
imports := lrr.NewService(pool, cfg.LibraryRoot)
```

- Authorize before enqueue/list/get/cancel/subscribing, including library, archive and label visibility. The queue and scanner are internal services, not an authorization boundary. In particular, a nil library in `ListFilter` means *no library filter*. Do not send raw `Job` or scan path/error details to unauthorized users.
- `Enqueue`'s boolean means **deduped**, not created. An empty `DedupeKey` disables dedupe; a nil `LibraryID` participates in dedupe. `Claim` returns `(nil,nil)` on an empty queue. Handlers must observe cancellation and be safe to retry. Heartbeat is 20s, lease 60s. `ErrLeaseLost` means stop processing that attempt. A queued cancel is immediate; a running cancel is acknowledged by heartbeat/completion/failure or reaping.
- Events are ordered by `seq` starting at 1. Use `ListEventsAfter` for SSE replay; Redis wakes and periodic polling both prompt the same PG read. Phase 3 uses `PublishJobSeq` with `{v,job_id,seq}` after event commit; subscribers still trust only the PG replay.
- `ScanLibrary` retains its M1 signature. Its new synchronous progress variant is:

```go
func (s *Scanner) ScanLibraryWithProgress(ctx context.Context, libraryID uuid.UUID, onProgress func(done, total int, relPath string)) (ScanReport, error)
```

- `Preview` and `Apply` require an active admin. A preview persists a new source snapshot and bounded report (counts plus the first 100 decisions). Only matched archives can receive labels; filename ambiguity and duplicate prefix IDs within the same matching tier are not guessed. Archived revision fingerprints outrank legacy filesystem fallback. Apply revalidates the matched active revisions under lock.
- Larger plans outlive the app process via PostgreSQL large objects referenced by `import_runs.report`. `Apply` unlinks them atomically on success; call `DiscardPreview` for an abandoned preview **before hard-deleting its library/source/run**. Back up large objects along with import tables if outstanding previews must survive restore.
- `ApplyOptions{}` creates supported global categories disabled; `EnableCategories` opts in and `SkipCategories` omits category writes altogether. Unsupported queries, recursion and existing-name collisions produce `needs_review` mappings rather than modifying curated categories. An already-successful run returns its original summary without further writes.
- `ReadOnlyRedisBackup` uses the DB selected by its URL. Supply a read-only source credential; after authentication/connection setup, the reader uses only SCAN and HMGET. Marshal the returned `Backup` to JSON to use the same preview path; do not accept untrusted connection URLs in public endpoints.
- `internal/jobs/jobstest.Pool(t *testing.T) *pgxpool.Pool` is **test-only**. Queue/import PG tests use new socket-only local clusters as `qi_app`. Set `NITOLD_M1_TEST_PG=1 NITOLD_LRR_TEST_REDIS=1` to include the M1 PG suite and isolated Redis ACL test.

## Exact exported declarations


### `internal/jobs`

```go

const KindLibraryScan = "library.scan"


var ErrLeaseLost = errors.New("job lease lost")


type EnqueueInput struct {
	LibraryID, ArchiveID, RequestedBy *uuid.UUID
	Kind                              string
	Payload                           map[string]any
	Priority                          int16
	DedupeKey                         string // empty disables deduplication
	MaxAttempts                       int    // zero selects the schema default, 5
}

type Handler func(ctx context.Context, job Job, progress func(float64)) (any, error)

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

type Runner struct {
	// Has unexported fields.
}

func NewRunner(store *Store, workers int) *Runner

func (r *Runner) Register(kind string, h Handler)

func (r *Runner) RegisterLibraryScan(scanner *catalog.Scanner)

func (r *Runner) Run(ctx context.Context)

type Store struct {
	// Has unexported fields.
}

func NewStore(pool *pgxpool.Pool, redis *cache.RedisClient) *Store

func (s *Store) AppendEvent(ctx context.Context, jobID uuid.UUID, eventType string, payload map[string]any) (JobEvent, error)

func (s *Store) Cancel(ctx context.Context, jobID uuid.UUID) error

func (s *Store) Claim(ctx context.Context, workerID uuid.UUID, lease time.Duration) (*Job, error)

func (s *Store) Complete(ctx context.Context, jobID, workerID uuid.UUID, leaseToken int64, result any) error

func (s *Store) Enqueue(ctx context.Context, in EnqueueInput) (Job, bool, error)

func (s *Store) Fail(ctx context.Context, jobID, workerID uuid.UUID, leaseToken int64, errCode string, retryAfter time.Duration) error

func (s *Store) Get(ctx context.Context, id uuid.UUID) (Job, error)

func (s *Store) Heartbeat(ctx context.Context, jobID, workerID uuid.UUID, leaseToken int64, lease time.Duration, progress float64) (bool, error)

func (s *Store) List(ctx context.Context, f ListFilter) ([]Job, error)

func (s *Store) ListEventsAfter(ctx context.Context, id uuid.UUID, afterSeq int64, limit int) ([]JobEvent, error)

func (s *Store) ReapExpired(ctx context.Context) (int64, error)


```

### `internal/importer/lrr`

```go

const MaxArchives = 100000
const MaxBackupBytes = 256 << 20


var ErrForbidden = errors.New("LANraragi import requires active admin")
var ErrInvalidBackup = errors.New("invalid LANraragi backup")
var ErrLimit = errors.New("LANraragi backup limit exceeded")


type ApplyOptions struct {
	SkipCategories   bool `json:"skip_categories"`
	EnableCategories bool `json:"enable_categories"`
}

type ApplyResult struct {
	RunID               uuid.UUID `json:"run_id"`
	ArchivesMatched     int       `json:"archives_matched"`
	LabelsAdded         int64     `json:"labels_added"`
	CategoriesCreated   int       `json:"categories_created"`
	CategoriesForReview int       `json:"categories_for_review"`
}

type Archive struct {
	ArcID    string `json:"arcid"`
	Title    string `json:"title"`
	Filename string `json:"filename,omitempty"`
	Tags     string `json:"tags"`
}

type Backup struct {
	Archives   []Archive  `json:"archives"`
	Categories []Category `json:"categories"`
}

func ParseBackup(r io.Reader) (Backup, error)

func ReadOnlyRedisBackup(ctx context.Context, redisURL string) (Backup, error)

type Category struct {
	CatID    string   `json:"catid"`
	Name     string   `json:"name"`
	Archives []string `json:"archives"`
	Search   string   `json:"search"`
}

type Match struct {
	ArcID      string     `json:"arcid"`
	Method     string     `json:"method"`
	ArchiveID  *uuid.UUID `json:"archive_id,omitempty"`
	RevisionID *uuid.UUID `json:"revision_id,omitempty"`
}

type PreviewResult struct {
	RunID         uuid.UUID `json:"run_id"`
	SourceID      uuid.UUID `json:"source_id"`
	InputDigest   string    `json:"input_digest"`
	MappingDigest string    `json:"mapping_digest"`
	Matched       int       `json:"matched"`
	Ambiguous     int       `json:"ambiguous"`
	Unmatched     int       `json:"unmatched"`
	Categories    int       `json:"categories"`
	Matches       []Match   `json:"matches"`
} // Matches is a bounded preview sample.

type Service struct {
	// Has unexported fields.
}

func NewService(pool *pgxpool.Pool, libraryRoot string) *Service

func (s *Service) Apply(ctx context.Context, actorID, runID uuid.UUID, opts ApplyOptions) (ApplyResult, error)

func (s *Service) DiscardPreview(ctx context.Context, actorID, runID uuid.UUID) error

func (s *Service) Preview(ctx context.Context, actorID, libraryID uuid.UUID, sourceName string, backupData io.Reader) (PreviewResult, error)


```
