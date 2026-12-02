// Package categories manages library-scoped static and dynamic collections.
package categories

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
)

var ErrInvalidInput = errors.New("invalid category input")
var ErrVersionConflict = errors.New("category version or name conflict")

type Category struct {
	CanEdit            bool            `json:"can_edit"`
	ID                 uuid.UUID       `json:"id"`
	LibraryID          uuid.UUID       `json:"library_id"`
	OwnerUserID        *uuid.UUID      `json:"owner_user_id"`
	Visibility         string          `json:"visibility"`
	Kind               string          `json:"kind"`
	Name               string          `json:"name"`
	Enabled            bool            `json:"enabled"`
	QueryText          string          `json:"query_text,omitempty"`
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

// Library, kind and visibility are immutable. A nil field leaves it unchanged.
type UpdateInput struct {
	Name       *string `json:"name"`
	Enabled    *bool   `json:"enabled"`
	Query      *string `json:"query"`
	RowVersion int64   `json:"row_version"`
}
