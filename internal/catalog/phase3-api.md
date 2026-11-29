# Phase 3 catalog, search and personal service API

```go
loader := authz.NewLoader(pool) // runtime qi_app pool on the primary
cat := catalog.NewService(pool, loader, auth.ErrForbidden)
scanner := catalog.NewScanner(pool, opener, cfg.LibraryRoot)
searcher := search.NewService(pool)
reader := personal.NewService(pool, loader)
```

- Authorize a library scan on the primary **before** calling `ScanLibrary`; the scanner has no HTTP actor. Item failures are in `ScanReport`; an unchanged source contributes to `Skipped`.
- Pass the authenticated actor's policy. Catalog and personal mutations recheck on the primary. The existing `authz.Loader.Load` uses its own read-only ACL transaction; every personal-state query and mutation runs under `pg.WithUserTx`/`pg.WithUserReadTx` with the actor set.
- `UpdateArchive` returns an error only. Fetch visible detail after a successful commit; changing labels may hide the archive from its editor. Injecting `auth.ErrForbidden` preserves the exact sentinel without creating a `catalog` ↔ `auth` import cycle.
- `ResolveArchiveSource` returns `libraries.root_path` **relative to the configured library root**. Open the subroot via `os.Root.OpenRoot`; never open an unchecked joined path. A nil UUID selects the active revision. No fallback to a different revision's mutable source.
- For searches, `LibraryID == nil` means all visible libraries; omitted limit (`0` in Go) means 24. Reject an explicitly supplied HTTP limit outside 1..100. Pagination past the last item still returns the authorized total.
- Call `OpenArchive` to obtain the progress `RowVersion`. Unopened detail has `RowVersion == 0`; `CurrentPage` and `FurthestPage` can be null. A superseded revision must be reopened. On progress conflict refetch, do not blindly replay a stale turn.
- HTTP errors (`errors.Is`): `pgx.ErrNoRows` → 404; `auth.ErrForbidden` → 403; `personal.ErrVersionConflict` → 409; `catalog.ErrInvalidInput`, `catalog.ErrSystemLabelImmutable`, `personal.ErrInvalidInput`, `search.ErrInvalidQuery`, `search.ErrInvalidOptions` → 400.

## Exported declarations

From `go doc -all` for the three service packages:

### `internal/catalog`

```go

var ErrInvalidInput = errors.New("invalid catalog input")
var ErrSystemLabelImmutable = errors.New("system labels are managed by the catalog")

func CanonicalKey(namespace, name string) (string, error)

func NormalizeKey(raw string) string

func ParseLabel(raw string) (namespaceKey, nameKey string, err error)

type ArchiveDetail struct {
	ArchiveSummary
	SourceURL  *string   `json:"source_url"`
	Pages      []PageDTO `json:"pages"`
	PageOffset float64   `json:"page_offset"`
	RowVersion int64     `json:"row_version"`
}

type ArchiveSummary struct {
	ID               uuid.UUID    `json:"id"`
	LibraryID        uuid.UUID    `json:"library_id"`
	Title            string       `json:"title"`
	Description      string       `json:"description"`
	CanManage        bool         `json:"can_manage"`
	ActiveRevisionID uuid.UUID    `json:"active_revision_id"`
	Format           media.Format `json:"format"`
	PageCount        int          `json:"page_count"`
	CoverPageNo      *int         `json:"cover_page_no"`
	Labels           []LabelDTO   `json:"labels"`
	CreatedAt        time.Time    `json:"created_at"`
	UpdatedAt        time.Time    `json:"updated_at"`
	IsNew            bool         `json:"is_new"`
	ReadStatus       string       `json:"read_status"`
	CurrentPage      *int         `json:"current_page"`
	FurthestPage     *int         `json:"furthest_page"`
}

type LabelDTO struct {
	ID            int64  `json:"id"`
	Namespace     string `json:"namespace"`
	Name          string `json:"name"`
	NormalizedKey string `json:"normalized_key"`
	ArchiveCount  int64  `json:"archive_count,omitempty"`
	IsSystem      bool   `json:"is_system"`
}

type LibrarySummary struct {
	ID                  uuid.UUID `json:"id"`
	Name                string    `json:"name"`
	RootPath            string    `json:"root_path"`
	DefaultLabelVisible bool      `json:"default_label_visible"`
	CanManage           bool      `json:"can_manage"`
	ArchiveCount        int64     `json:"archive_count"`
}

type PageDTO struct {
	PageNo    int    `json:"page_no"`
	MediaType string `json:"media_type"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
}

type ScanReport struct {
	LibraryID  uuid.UUID `json:"library_id"`
	Discovered int       `json:"discovered"`
	Created    int       `json:"created"`
	Updated    int       `json:"updated"`
	Skipped    int       `json:"skipped"` // Unchanged and unsupported items.
	Failed     int       `json:"failed"`
	Errors     []string  `json:"errors"` // Per-item failures; truncated after 100 entries.
}

type Scanner struct {
	// Has unexported fields.
}

func NewScanner(pool *pgxpool.Pool, opener media.SourceOpener, libraryRoot string) *Scanner

func (s *Scanner) ScanLibrary(ctx context.Context, libraryID uuid.UUID) (ScanReport, error)

type Service struct {
	// Has unexported fields.
}

func NewService(pool *pgxpool.Pool, loader *authz.Loader, forbidden error) *Service

func (s *Service) GetArchive(ctx context.Context, userID uuid.UUID, p *authz.UserPolicy, id uuid.UUID) (d ArchiveDetail, err error)

func (s *Service) ListLibraries(ctx context.Context, p *authz.UserPolicy) ([]LibrarySummary, error)

func (s *Service) ListVisibleLabels(ctx context.Context, p *authz.UserPolicy, libraryID *uuid.UUID, prefix string) ([]LabelDTO, error)

func (s *Service) ResolveArchiveSource(ctx context.Context, p *authz.UserPolicy, id, revisionID uuid.UUID) (libraryRootPath, objectKey string, format media.Format, activeRevisionID uuid.UUID, err error)

func (s *Service) UpdateArchive(ctx context.Context, actorID uuid.UUID, policy *authz.UserPolicy, id uuid.UUID, in UpdateArchiveInput) error

type UpdateArchiveInput struct {
	Title        *string  `json:"title"`
	Description  *string  `json:"description"`
	SourceURL    *string  `json:"source_url"` // Empty string clears the URL.
	CoverPageNo  *int     `json:"cover_page_no"`
	AddLabels    []string `json:"add_labels"`
	RemoveLabels []string `json:"remove_labels"`
}

```

### `internal/search`

```go

var ErrInvalidOptions = errors.New("invalid search options")
var ErrInvalidQuery = errors.New("invalid search query")

type AST struct{ Terms []Term }

func Parse(q string) (AST, error)

type Kind string

const (
	Text   Kind = "text"
	Phrase Kind = "phrase"
	Title  Kind = "title"
	Label  Kind = "label"
	New    Kind = "new"
	Unread Kind = "unread"
)
type Options struct {
	Q             string
	LibraryID     *uuid.UUID
	Sort, Order   string
	Limit, Offset int
}

type Result struct {
	Total int64                    `json:"total"`
	Items []catalog.ArchiveSummary `json:"items"`
}

type Service struct {
	// Has unexported fields.
}

func NewService(pool *pgxpool.Pool) *Service

func (s *Service) Search(ctx context.Context, userID uuid.UUID, p *authz.UserPolicy, o Options) (out Result, err error)

type Term struct {
	Kind    Kind
	Value   string
	Negated bool
}

```

### `internal/personal`

```go

var ErrInvalidInput = errors.New("invalid personal input")
var ErrVersionConflict = errors.New("progress row version conflict")

type Progress struct {
	ArchiveID    uuid.UUID `json:"archive_id"`
	RevisionID   uuid.UUID `json:"revision_id"`
	CurrentPage  *int      `json:"current_page"`
	FurthestPage *int      `json:"furthest_page"`
	PageOffset   float64   `json:"page_offset"`
	Continuity   string    `json:"continuity"`
	ReadStatus   string    `json:"read_status"`
	RowVersion   int64     `json:"row_version"`
	IsNew        bool      `json:"is_new"`
}

type Service struct {
	// Has unexported fields.
}

func NewService(pool *pgxpool.Pool, loader *authz.Loader) *Service

func (s *Service) OpenArchive(ctx context.Context, userID uuid.UUID, policy *authz.UserPolicy, id uuid.UUID) (out Progress, err error)

func (s *Service) SetReadStatus(ctx context.Context, userID uuid.UUID, policy *authz.UserPolicy, id uuid.UUID, status string) error

func (s *Service) UpdateProgress(ctx context.Context, userID uuid.UUID, policy *authz.UserPolicy, id, revisionID uuid.UUID, currentPage int, pageOffset float64, rowVersion int64) (out Progress, err error)

```
