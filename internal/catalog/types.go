package catalog

import (
	"errors"
	"time"

	"github.com/google/uuid"
	"nitold/internal/media"
)

var ErrInvalidInput = errors.New("invalid catalog input")
var ErrSystemLabelImmutable = errors.New("system labels are managed by the catalog")

type LibrarySummary struct {
	AutoTimestampNewArchives bool      `json:"auto_timestamp_new_archives"`
	ID                       uuid.UUID `json:"id"`
	Name                     string    `json:"name"`
	RootPath                 string    `json:"root_path"`
	DefaultLabelVisible      bool      `json:"default_label_visible"`
	CanManage                bool      `json:"can_manage"`
	ArchiveCount             int64     `json:"archive_count"`
}

type LabelDTO struct {
	ID            int64  `json:"id"`
	Namespace     string `json:"namespace"`
	Name          string `json:"name"`
	NormalizedKey string `json:"normalized_key"`
	ArchiveCount  int64  `json:"archive_count,omitempty"`
	IsSystem      bool   `json:"is_system"`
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
	IsUntagged       bool         `json:"is_untagged"`
	IsFavorite       bool         `json:"is_favorite"`
	ReadStatus       string       `json:"read_status"`
	CurrentPage      *int         `json:"current_page"`
	FurthestPage     *int         `json:"furthest_page"`
}

type ArchiveDetail struct {
	ArchiveSummary
	SourceURL  *string   `json:"source_url"`
	Pages      []PageDTO `json:"pages"`
	PageOffset float64   `json:"page_offset"`
	RowVersion int64     `json:"row_version"`
}

type PageDTO struct {
	OriginalOnly bool             `json:"original_only,omitempty"`
	Tiles        []media.TileRect `json:"tiles,omitempty"`
	PageNo       int              `json:"page_no"`
	MediaType    string           `json:"media_type"`
	Width        int              `json:"width"`
	Height       int              `json:"height"`
}

type UpdateArchiveInput struct {
	Title        *string  `json:"title"`
	Description  *string  `json:"description"`
	SourceURL    *string  `json:"source_url"` // Empty string clears the URL.
	CoverPageNo  *int     `json:"cover_page_no"`
	AddLabels    []string `json:"add_labels"`
	RemoveLabels []string `json:"remove_labels"`
}

// ScanProgress counts completed items only, including on item-start notifications.
type ScanProgress struct {
	Done, Total, Discovered           int
	Created, Updated, Skipped, Failed int
	RelPath                           string
}

type ScanReport struct {
	LibraryID     uuid.UUID `json:"library_id"`
	Discovered    int       `json:"discovered"`
	Created       int       `json:"created"`
	Updated       int       `json:"updated"`
	Skipped       int       `json:"skipped"` // Unchanged and unsupported items.
	Failed        int       `json:"failed"`
	Errors        []string  `json:"errors"` // Bounded sample, safe for the completed SSE event.
	ErrorsOmitted int       `json:"errors_omitted"`
}
