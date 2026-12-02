// Package lrr imports only labels and categories. Progress, title changes,
// sessions, tankoubons and source-file writes have no representation in a plan.
package lrr

import (
	"errors"

	"github.com/google/uuid"
)

const MaxBackupBytes = 256 << 20
const MaxArchives = 100000

var ErrLimit = errors.New("LANraragi backup limit exceeded")
var ErrInvalidBackup = errors.New("invalid LANraragi backup")
var ErrForbidden = errors.New("LANraragi import requires active admin")

type Archive struct {
	ArcID    string `json:"arcid"`
	Title    string `json:"title"`
	Filename string `json:"filename,omitempty"`
	Tags     string `json:"tags"`
}
type Category struct {
	CatID    string   `json:"catid"`
	Name     string   `json:"name"`
	Archives []string `json:"archives"`
	Search   string   `json:"search"`
}
type Backup struct {
	Archives   []Archive  `json:"archives"`
	Categories []Category `json:"categories"`
}
type Match struct {
	ArcID      string     `json:"arcid"`
	Method     string     `json:"method"`
	ArchiveID  *uuid.UUID `json:"archive_id,omitempty"`
	RevisionID *uuid.UUID `json:"revision_id,omitempty"`
}
type PreviewResult struct {
	BySHA1           int       `json:"matched_by_sha1"`
	ByFilename       int       `json:"matched_by_filename"`
	Labels           int       `json:"total_labels"`
	CategoryNames    []string  `json:"category_previews"`
	RunID            uuid.UUID `json:"run_id"`
	SourceID         uuid.UUID `json:"source_id"`
	InputDigest      string    `json:"input_digest"`
	MappingDigest    string    `json:"mapping_digest"`
	Matched          int       `json:"matched"`
	Ambiguous        int       `json:"ambiguous"`
	Unmatched        int       `json:"unmatched"`
	Categories       int       `json:"categories"`
	MatchedSamples   []Match   `json:"matched_samples"`
	UnmatchedSamples []Match   `json:"unmatched_samples"`
	Matches          []Match   `json:"matches"`
} // Matches is a bounded preview sample.
type ApplyOptions struct {
	Visibility       string `json:"category_visibility"`
	SkipCategories   bool   `json:"skip_categories"`
	EnableCategories bool   `json:"enable_categories"`
}
type ApplyResult struct {
	Tagged              int       `json:"archives_tagged"`
	UntagRemoved        int       `json:"untag_removed"`
	RunID               uuid.UUID `json:"run_id"`
	ArchivesMatched     int       `json:"archives_matched"`
	LabelsAdded         int64     `json:"labels_added"`
	CategoriesCreated   int       `json:"categories_created"`
	CategoriesForReview int       `json:"categories_for_review"`
}
