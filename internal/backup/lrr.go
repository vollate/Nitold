package backup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type lrrRow struct {
	ID                                   uuid.UUID
	Title, SHA1, SHA256, ObjectKey, Tags string
}
type LRRArchive struct {
	ArcID    string `json:"arcid"`
	Title    string `json:"title"`
	Tags     string `json:"tags"`
	Filename string `json:"filename"`
}
type LRRCategory struct {
	CatID    string   `json:"catid"`
	Name     string   `json:"name"`
	Search   string   `json:"search"`
	Pinned   int      `json:"pinned"`
	Archives []string `json:"archives"`
}
type LRRDocument struct {
	Archives   []LRRArchive  `json:"archives"`
	Categories []LRRCategory `json:"categories"`
}

func LRR(ctx context.Context, tx pgx.Tx, lib *uuid.UUID) (LRRDocument, error) {
	var rows []lrrRow
	var cats []Category
	var b pgx.Batch
	project(&b, &rows, `SELECT a.id,a.title,coalesce(r.source_fingerprint->>'prefix_sha1',r.source_fingerprint->>'source_sha1',''),coalesce(encode(r.source_sha256,'hex'),''),coalesce(x.object_key,''),
 coalesce((SELECT string_agg(l.normalized_key,', ' ORDER BY l.normalized_key)`+archiveLabelFrom+` AND NOT l.is_system),'')`+archiveFrom, lib)
	project(&b, &cats, categorySQL, lib)
	if err := tx.SendBatch(ctx, &b).Close(); err != nil {
		return LRRDocument{}, err
	}
	if err := queryText(cats); err != nil {
		return LRRDocument{}, err
	}
	return lrrDocument(rows, cats), nil
}

func lrrDocument(rows []lrrRow, cats []Category) LRRDocument {
	out := LRRDocument{Archives: make([]LRRArchive, 0, len(rows)), Categories: make([]LRRCategory, 0, len(cats))}
	ids := make(map[uuid.UUID]string, len(rows))
	used := make(map[string]bool, len(rows))
	for _, a := range rows {
		id := strings.ToLower(a.SHA1)
		if raw, err := hex.DecodeString(id); err != nil || len(raw) != 20 {
			id = ""
		}
		if id == "" && len(a.SHA256) >= 40 {
			id = a.SHA256[:40]
		}
		// LRR requires unique 40-hex IDs, even when two archives have identical
		// content or neither has been scanned. Rows are ordered by archive UUID.
		for i := 0; id == "" || used[id]; i++ {
			sum := sha256.Sum256([]byte(fmt.Sprintf("%s:%d", a.ID, i)))
			id = hex.EncodeToString(sum[:20])
		}
		used[id] = true
		ids[a.ID] = id
		file := ""
		if a.ObjectKey != "" {
			file = filepath.Base(a.ObjectKey)
		}
		out.Archives = append(out.Archives, LRRArchive{id, a.Title, a.Tags, file})
	}
	for _, c := range cats {
		members := make([]string, 0, len(c.ArchiveIDs))
		for _, archive := range c.ArchiveIDs {
			if id, ok := ids[archive]; ok {
				members = append(members, id)
			}
		}
		out.Categories = append(out.Categories, LRRCategory{CatID: c.ID.String(), Name: c.Name, Search: c.QueryText, Archives: members})
	}
	return out
}
