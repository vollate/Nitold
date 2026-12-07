// Package backup exports explicit catalog projections in the caller's admin
// transaction. FORCE RLS still applies to personal data and categories.
package backup

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

type Stats struct {
	Libraries  int `json:"libraries"`
	Archives   int `json:"archives"`
	Labels     int `json:"labels"`
	Categories int `json:"categories"`
	Users      int `json:"users"`
	Groups     int `json:"groups"`
}

type Document struct {
	SchemaVersion   int            `json:"schema_version"`
	ExportedAt      time.Time      `json:"exported_at"`
	IncludePersonal bool           `json:"include_personal"`
	Libraries       []Library      `json:"libraries"`
	Namespaces      []Namespace    `json:"namespaces"`
	Labels          []Label        `json:"labels"`
	LabelAliases    []LabelAlias   `json:"label_aliases"`
	Archives        []Archive      `json:"archives"`
	Categories      []Category     `json:"categories"`
	Groups          []Group        `json:"groups"`
	LibraryGrants   []LibraryGrant `json:"library_grants"`
	LabelGates      []LabelGate    `json:"label_gates"`
	LabelRules      []LabelRule    `json:"label_rules"`
	Personal        *Personal      `json:"personal,omitempty"`
}

type Library struct {
	ID                       uuid.UUID `json:"id"`
	Name                     string    `json:"name"`
	RootPath                 string    `json:"root_path"`
	DefaultLabelVisible      bool      `json:"default_label_visible"`
	AutoTimestampNewArchives bool      `json:"auto_timestamp_new_archives"`
}
type Namespace struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	NameKey string `json:"name_key"`
}
type Label struct {
	ID            int64  `json:"id"`
	Namespace     string `json:"namespace"`
	Name          string `json:"name"`
	NormalizedKey string `json:"normalized_key"`
	IsSystem      bool   `json:"is_system"`
}
type LabelAlias struct {
	LabelID       int64  `json:"label_id"`
	NamespaceKey  string `json:"namespace_key"`
	NameKey       string `json:"name_key"`
	NormalizedKey string `json:"normalized_key"`
}
type Archive struct {
	ID           uuid.UUID `json:"id"`
	LibraryID    uuid.UUID `json:"library_id"`
	Title        string    `json:"title"`
	Description  string    `json:"description"`
	SourceURL    *string   `json:"source_url"`
	CoverPageNo  *int      `json:"cover_page_no"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
	Format       *string   `json:"format"`
	SourceSHA256 *string   `json:"source_sha256"`
	ObjectKey    *string   `json:"object_key"`
	Labels       []string  `json:"labels"`
}
type Category struct {
	ID         uuid.UUID       `json:"id"`
	LibraryID  uuid.UUID       `json:"library_id"`
	OwnerLogin *string         `json:"owner_login"`
	Visibility string          `json:"visibility"`
	Kind       string          `json:"kind"`
	Name       string          `json:"name"`
	Enabled    bool            `json:"enabled"`
	QueryAST   json.RawMessage `json:"query_ast"`
	ArchiveIDs []uuid.UUID     `json:"archive_ids"`
	QueryText  string          `json:"query_text" db:"-"`
}
type Group struct {
	ID           uuid.UUID `json:"id"`
	NameKey      string    `json:"name_key"`
	DisplayName  string    `json:"display_name"`
	MemberLogins []string  `json:"member_logins"`
}
type LibraryGrant struct {
	LibraryID    uuid.UUID `json:"library_id"`
	UserLogin    *string   `json:"user_login"`
	GroupNameKey *string   `json:"group_name_key"`
	CanManage    bool      `json:"can_manage"`
}
type LabelGate struct {
	LibraryID    *uuid.UUID `json:"library_id"`
	LabelKey     *string    `json:"label_key"`
	NamespaceKey *string    `json:"namespace_key"`
}
type LabelRule struct {
	LabelGate
	UserLogin    *string `json:"user_login"`
	GroupNameKey *string `json:"group_name_key"`
	Effect       string  `json:"effect"`
}
type Personal struct {
	Favorites []Favorite `json:"favorites"`
	Bookmarks []Bookmark `json:"bookmarks"`
	Notes     []Note     `json:"notes"`
	Progress  []Progress `json:"progress"`
}
type Favorite struct {
	UserLogin string    `json:"user_login"`
	ArchiveID uuid.UUID `json:"archive_id"`
}
type Bookmark struct {
	Favorite
	PageNo int    `json:"page_no"`
	Note   string `json:"note"`
}
type Note struct {
	Favorite
	Body string `json:"body"`
}
type Progress struct {
	Favorite
	CurrentPage  *int   `json:"current_page"`
	FurthestPage *int   `json:"furthest_page"`
	ReadStatus   string `json:"read_status"`
}
