# Phase 3 handoff: search, categories and personal space

```go
loader := authz.NewLoader(pool)
searcher := search.NewServiceWithCursorKey(pool, cfg.CursorKey)
collections := categories.NewService(pool, loader, searcher)
reader := personal.NewService(pool, loader)
```

- `search.NewService(pool)` remains offset-only. Use the keyed constructor to issue and consume cursors. Keep the same key across restarts. Pass `NextCursor` unchanged as `Options.Cursor` with offset zero and the same actor, query, library and sort/order. An empty next cursor means end of results. `Total` is the full authorized total before pagination. Positions are keysets, not historical snapshots across requests.
- For a dynamic category, parse the DSL and serialize `AST.Root` (not the M1 compatibility field `Terms`). The schema version is 1. An empty query matches every readable archive **in the category's library**. A name matching several visible categories matches the union of their members; use a UUID to select just one. Stored queries may not reference any category.
- All category and personal service calls require an authenticated actor. Pass the current read policy; writes reload policy from the primary. Shared/global categories must be enabled for lists/search. The baseline RLS update policy requires `owner_user_id` of a shared row to equal its metadata editor on update; personal ownership never changes. `List` computes `ArchiveCount` for its caller.
- Notes, preferences, and per-archive reader settings: `expectedRowVersion=0` means create only; a positive version means update exactly that row version. Missing settings read as `{}` with version 0. Missing notes return `pgx.ErrNoRows`. Duplicate bookmarks return `personal.ErrVersionConflict`.
- HTTP mapping: `pgx.ErrNoRows` → 404, `categories.ErrVersionConflict` and `personal.ErrVersionConflict` → 409. New errors `search.ErrInvalidCursor` and `categories.ErrInvalidInput` → 400; existing `search.ErrInvalidQuery`, `search.ErrInvalidOptions`, `personal.ErrInvalidInput`, `catalog.ErrInvalidInput` (autocomplete) remain 400. See the batch route contracts below.
- `catalog.ArchiveSummary` adds `IsFavorite bool` (`json:"is_favorite"`). `readmodel.SummaryColumns` includes `readmodel.IsFavorite` under the same user transaction as other personal fields.

## Search and batch selection

- Outside quotes, commas and spaces are AND separators; a leading, doubled or trailing comma is invalid. `-(...)` negates a group. For example: `"parody:touhou project"$, -(rating:r18 OR pages:>50)`.
- Exact label matching is the default; `$` makes it explicit. `*` matches any sequence and `?` matches one character (never combine wildcards with an exact suffix). A whole quoted term without the suffix is still a phrase. `pages:` and `read:` compare the page count and the caller's current page on the active revision (zero if unset), respectively. Use `=`, `>`, `>=`, `<`, `<=` or just the integer for equality.
- Dynamic categories return `query_text` derived from the v1 `query_ast` (omitted for match-all). Save edits using the existing `query` input. `search.FormatExpr` may use `+"..."` for literal Text and `*"..."` for literal Label keys/patterns where the old tree would otherwise be reinterpreted by the current parser.
- All routes below are relative to `/api/v1`, use the authenticated CSRF-protected route group, and require `archive_ids` (1–200 distinct non-nil UUIDs). A batch write is all-or-nothing. `updated` counts selected archives set to the requested state, including no-ops.

| Method and route | Additional JSON fields | Success response |
| --- | --- | --- |
| POST `categories/{id}/archives/remove` | — | `{"removed":n}` (actual deletions) |
| POST `categories/memberships` | — | `{"counts":{"category-uuid":n}}` (nonzero counts, visible static categories and readable archives only) |
| POST `archives/batch-labels` | `add_labels`, `remove_labels` (up to 50 each; removals first) | `{"updated":n}` |
| PUT `archives/batch-favorite` | `is_favorite` (required boolean) | `{"updated":n}` |
| PUT `archives/batch-read-status` | `read_status` (`unread`, `in_progress`, `read`) | `{"updated":n}` |

## Baseline Go declarations

The following `go doc -all` excerpts include M1 API retained for compatibility.

### `internal/search`

```text
package search // import "quic-image/internal/search"

Package search implements the bounded Boolean archive search DSL.

VARIABLES

var ErrInvalidCursor = errors.New("invalid search cursor")
var ErrInvalidOptions = errors.New("invalid search options")
var ErrInvalidQuery = errors.New("invalid search query")

FUNCTIONS

func CompileExpr(expr Expr, start int) (authz.CompiledFilter, error)
    CompileExpr produces a parameterized predicate for aliases a,r,s,p.
    It does not grant access: callers MUST also apply BuildArchiveSQL.
    Category references require transaction-scoped resolution and are disallowed
    in stored queries.

func HasCategoryRef(expr Expr) bool
    HasCategoryRef fails closed for malformed expressions. Dynamic category
    callers should first Parse or UnmarshalAST, then reject any category
    reference.

func MarshalAST(expr Expr) ([]byte, error)

TYPES

type AST struct {
	Root  Expr
	Terms []Term
}
    AST retains the M1 token projection. Root, not Terms, defines Boolean
    semantics.

func Parse(q string) (AST, error)

type AndExpr struct{ Left, Right Expr }

type Expr interface {
	// Has unexported methods.
}
    Expr is a closed algebra; nil is the empty (match-all) query.

func UnmarshalAST(raw []byte) (Expr, error)

type Kind string

const (
	Text     Kind = "text"
	Phrase   Kind = "phrase"
	Title    Kind = "title"
	Label    Kind = "label"
	New      Kind = "new"
	Unread   Kind = "unread"
	Favorite Kind = "favorite"
	Category Kind = "category"
)
type NotExpr struct{ Child Expr }

type Options struct {
	Q             string
	LibraryID     *uuid.UUID
	Sort, Order   string
	Limit, Offset int
	Cursor        string
}

type OrExpr struct{ Left, Right Expr }

type Result struct {
	Total      int64                    `json:"total"`
	Items      []catalog.ArchiveSummary `json:"items"`
	NextCursor string                   `json:"next_cursor,omitempty"`
}

type Service struct {
	// Has unexported fields.
}

func NewService(pool *pgxpool.Pool) *Service
    NewService retains the M1 offset-only constructor.

func NewServiceWithCursorKey(pool *pgxpool.Pool, key []byte) *Service

func (s *Service) Autocomplete(ctx context.Context, userID uuid.UUID, p *authz.UserPolicy, libraryID *uuid.UUID, prefix string) ([]catalog.LabelDTO, error)
    Autocomplete reuses catalog's ACL-scoped canonical/alias prefix and counts.

func (s *Service) CategoryPageTx(ctx context.Context, tx pgx.Tx, p *authz.UserPolicy, lib, id uuid.UUID, limit, offset int) (Result, error)
    CategoryPageTx evaluates a category in the caller's already user-scoped
    transaction, rechecking category visibility at execution. Used for dynamic
    lists.

func (s *Service) Search(ctx context.Context, userID uuid.UUID, p *authz.UserPolicy, o Options) (out Result, err error)

type Term struct {
	Kind    Kind
	Value   string
	Negated bool
}

type TermExpr struct {
	Kind  Kind
	Value string
}

```

### `internal/categories`

```text
package categories // import "quic-image/internal/categories"

Package categories manages library-scoped static and dynamic collections.

VARIABLES

var ErrInvalidInput = errors.New("invalid category input")
var ErrVersionConflict = errors.New("category version or name conflict")

TYPES

type Category struct {
	ID                 uuid.UUID       `json:"id"`
	LibraryID          uuid.UUID       `json:"library_id"`
	OwnerUserID        *uuid.UUID      `json:"owner_user_id"`
	Visibility         string          `json:"visibility"`
	Kind               string          `json:"kind"`
	Name               string          `json:"name"`
	Enabled            bool            `json:"enabled"`
	QueryAST           json.RawMessage `json:"query_ast,omitempty"`
	QuerySchemaVersion *int            `json:"query_schema_version,omitempty"`
	RowVersion         int64           `json:"row_version"`
	CreatedAt          time.Time       `json:"created_at"`
	ArchiveCount       int64           `json:"archive_count"`
}

type CreateInput struct {
	LibraryID  uuid.UUID `json:"library_id"`
	Visibility string    `json:"visibility"`
	Kind       string    `json:"kind"`
	Name       string    `json:"name"`
	Enabled    *bool     `json:"enabled"`
	Query      string    `json:"query"`
}

type Service struct {
	// Has unexported fields.
}

func NewService(pool *pgxpool.Pool, loader *authz.Loader, searcher *search.Service) *Service

func (s *Service) AddArchives(ctx context.Context, user uuid.UUID, p *authz.UserPolicy, id uuid.UUID, ids []uuid.UUID) error

func (s *Service) Create(ctx context.Context, user uuid.UUID, p *authz.UserPolicy, in CreateInput) (out Category, err error)

func (s *Service) Delete(ctx context.Context, user uuid.UUID, p *authz.UserPolicy, id uuid.UUID) error

func (s *Service) List(ctx context.Context, user uuid.UUID, p *authz.UserPolicy, lib *uuid.UUID) (out []Category, err error)

func (s *Service) ListArchives(ctx context.Context, user uuid.UUID, p *authz.UserPolicy, id uuid.UUID, limit, offset int) (out []catalog.ArchiveSummary, err error)

func (s *Service) RemoveArchive(ctx context.Context, user uuid.UUID, p *authz.UserPolicy, id, archiveID uuid.UUID) error

func (s *Service) ReorderArchives(ctx context.Context, user uuid.UUID, p *authz.UserPolicy, id uuid.UUID, ids []uuid.UUID) error
    ReorderArchives replaces the relative order of the supplied members. Other
    members (including unreadable archives) are untouched. The supplied group
    follows any omitted members; callers may send the whole visible sequence.

func (s *Service) Update(ctx context.Context, user uuid.UUID, p *authz.UserPolicy, id uuid.UUID, in UpdateInput) (out Category, err error)

type UpdateInput struct {
	Name       *string `json:"name"`
	Enabled    *bool   `json:"enabled"`
	Query      *string `json:"query"`
	RowVersion int64   `json:"row_version"`
}
    Library, kind and visibility are immutable. A nil field leaves it unchanged.

```

### `internal/personal`

```text
package personal // import "quic-image/internal/personal"

Package personal owns user-scoped reader state. Policy loading belongs to authz;
no personal query runs outside a transaction with app.user_id set.

VARIABLES

var ErrInvalidInput = errors.New("invalid personal input")
var ErrVersionConflict = errors.New("progress row version conflict")

TYPES

type ArchiveReaderSettings struct {
	ArchiveID  uuid.UUID       `json:"archive_id"`
	Settings   json.RawMessage `json:"settings"`
	RowVersion int64           `json:"row_version"`
}

type Bookmark struct {
	ID         uuid.UUID `json:"id"`
	ArchiveID  uuid.UUID `json:"archive_id"`
	RevisionID uuid.UUID `json:"revision_id"`
	PageNo     int       `json:"page_no"`
	Note       string    `json:"note"`
	RowVersion int64     `json:"row_version"`
	CreatedAt  time.Time `json:"created_at"`
}

type Note struct {
	ArchiveID  uuid.UUID `json:"archive_id"`
	Body       string    `json:"body"`
	RowVersion int64     `json:"row_version"`
	UpdatedAt  time.Time `json:"updated_at"`
}

type Preferences struct {
	ReaderSettings json.RawMessage `json:"reader_settings"`
	UISettings     json.RawMessage `json:"ui_settings"`
	RowVersion     int64           `json:"row_version"`
}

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

func (s *Service) AddBookmark(ctx context.Context, user uuid.UUID, p *authz.UserPolicy, id, revisionID uuid.UUID, pageNo int, note string) (out Bookmark, err error)

func (s *Service) DeleteBookmark(ctx context.Context, user, bookmarkID uuid.UUID) error

func (s *Service) DeleteNote(ctx context.Context, user uuid.UUID, p *authz.UserPolicy, id uuid.UUID) error

func (s *Service) GetArchiveReaderSettings(ctx context.Context, user uuid.UUID, p *authz.UserPolicy, id uuid.UUID) (out ArchiveReaderSettings, err error)

func (s *Service) GetNote(ctx context.Context, user uuid.UUID, p *authz.UserPolicy, id uuid.UUID) (out Note, err error)

func (s *Service) GetPreferences(ctx context.Context, user uuid.UUID) (out Preferences, err error)

func (s *Service) ListAllBookmarks(ctx context.Context, user uuid.UUID, p *authz.UserPolicy, limit, offset int) (out []Bookmark, err error)

func (s *Service) ListBookmarks(ctx context.Context, user uuid.UUID, p *authz.UserPolicy, id uuid.UUID) (out []Bookmark, err error)

func (s *Service) ListFavorites(ctx context.Context, userID uuid.UUID, p *authz.UserPolicy, limit, offset int) (out []catalog.ArchiveSummary, err error)

func (s *Service) OpenArchive(ctx context.Context, userID uuid.UUID, policy *authz.UserPolicy, id uuid.UUID) (out Progress, err error)

func (s *Service) SetFavorite(ctx context.Context, userID uuid.UUID, p *authz.UserPolicy, id uuid.UUID, fav bool) error

func (s *Service) SetReadStatus(ctx context.Context, userID uuid.UUID, policy *authz.UserPolicy, id uuid.UUID, status string) error

func (s *Service) UpdateArchiveReaderSettings(ctx context.Context, user uuid.UUID, p *authz.UserPolicy, id uuid.UUID, settings json.RawMessage, expectedRowVersion int64) (out ArchiveReaderSettings, err error)

func (s *Service) UpdatePreferences(ctx context.Context, user uuid.UUID, readerSettings, uiSettings json.RawMessage, expectedRowVersion int64) (out Preferences, err error)

func (s *Service) UpdateProgress(ctx context.Context, userID uuid.UUID, policy *authz.UserPolicy, id, revisionID uuid.UUID, currentPage int, pageOffset float64, rowVersion int64) (out Progress, err error)
    UpdateProgress only mutates the active revision. A superseded tab must open
    the new revision to inherit progress before it can advance archive state.

func (s *Service) UpsertNote(ctx context.Context, user uuid.UUID, p *authz.UserPolicy, id uuid.UUID, body string, expectedRowVersion int64) (out Note, err error)
    expectedRowVersion=0 creates only; positive versions update only. Neither
    stale updates nor racing creates can resurrect or overwrite another write.

```

### `internal/catalog/readmodel` addition

```go
const IsFavorite = `EXISTS (SELECT 1 FROM qi.user_favorites uf WHERE uf.archive_id=a.id AND uf.user_id=qi.current_user_id())`
```
