package lrr

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"nitold/internal/catalog"
	"nitold/internal/search"
)

// Revalidate each decision under a row lock: a new active revision requires
// another preview, never silent application of tags to replacement content.
func (ap *application) archives(ctx context.Context, batch []planArchive) error {
	matches := make([]Match, len(batch))
	for i, p := range batch {
		matches[i] = p.Match
	}
	tag, err := ap.tx.Exec(ctx, `WITH inputs AS (
        SELECT * FROM jsonb_to_recordset($1::jsonb) AS m(arcid text,archive_id uuid,revision_id uuid,method text)
    ), locked AS MATERIALIZED (
        SELECT m.* FROM inputs m JOIN qi.archives a ON a.id=m.archive_id AND a.active_revision_id=m.revision_id
        WHERE a.library_id=$2 AND a.status='ready' ORDER BY a.id FOR NO KEY UPDATE OF a
    )
    INSERT INTO qi.import_archive_mappings(source_id,library_id,legacy_id,archive_id,confirmed_revision_id,match_method,confirmed_by)
    SELECT $3,$2,arcid,archive_id,revision_id,method,$4 FROM locked
    ON CONFLICT(source_id,legacy_id) DO UPDATE SET archive_id=excluded.archive_id,
        confirmed_revision_id=excluded.confirmed_revision_id,match_method=excluded.match_method,confirmed_by=excluded.confirmed_by`, matches, ap.lib, ap.source, ap.actor)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != int64(len(batch)) {
		return errors.New("archive changed since preview; preview again")
	}
	ap.result.ArchivesMatched += len(batch)
	labels := make([]label, 0, 1024)
	for _, p := range batch {
		for raw := range strings.SplitSeq(p.Tags, ",") {
			l, ok := normalize(raw)
			if !ok {
				continue
			}
			l.Archive = *p.ArchiveID
			labels = append(labels, l)
			if len(labels) == cap(labels) {
				if err = ap.labels(ctx, labels); err != nil {
					return err
				}
				labels = labels[:0]
			}
		}
	}
	if len(labels) > 0 {
		return ap.labels(ctx, labels)
	}
	return nil
}

type label struct {
	Archive   uuid.UUID `json:"archive"`
	Raw       string    `json:"raw"`
	Namespace string    `json:"namespace"`
	Name      string    `json:"name"`
	NS        string    `json:"ns"`
	N         string    `json:"n"`
}

// Legacy LRR tags can mix Unicode with an uploader misread as Latin-1.
// As in NeoEHentai, require strict UTF-8 yielding only printable ASCII,
// CJK (including shared punctuation) and fullwidth/halfwidth forms.
func uploaderName(s string) string {
	b := make([]byte, 0, len(s))
	for _, r := range s {
		if r > 0xff {
			return s
		}
		b = append(b, byte(r))
	}
	if len(b) == len(s) || !utf8.Valid(b) {
		return s
	}
	name := string(b)
	for _, r := range name {
		if (' ' <= r && r <= '~') || (0x3000 <= r && r <= 0x303f) || r == '・' || r == 'ー' || (0xff01 <= r && r <= 0xffef) {
			continue
		}
		if !unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul) {
			return s
		}
	}
	return name
}

func normalize(input string) (label, bool) {
	raw := strings.TrimSpace(input)
	if len(raw) > 4096 {
		return label{}, false
	}
	text := raw
	// TrimSpace would discard a final 0x85 or 0xa0. Decode before trimming
	// or NFKC, but keep the original spelling for import_label_mappings.
	legacy := strings.Trim(input, " \t\r\n")
	if ns, value, ok := strings.Cut(legacy, ":"); ok && strings.EqualFold(strings.TrimSpace(ns), "uploader") {
		if len(legacy) > 4096 {
			return label{}, false
		}
		value = strings.Trim(value, " \t\r\n")
		if repaired := uploaderName(value); repaired != value {
			raw, text = legacy, ns+":"+repaired
		}
	}
	ns, n, err := catalog.ParseLabel(text)
	if err != nil || ns+":"+n == ":untag" {
		return label{}, false
	}
	namespace, name, ok := strings.Cut(text, ":")
	if !ok {
		namespace, name = "", text
	}
	namespace, name = strings.TrimSpace(namespace), strings.TrimSpace(name)
	if utf8.RuneCountInString(namespace) > 128 || utf8.RuneCountInString(name) > 500 {
		return label{}, false
	}
	return label{Raw: raw, NS: ns, N: n, Namespace: namespace, Name: name}, true
}

const labelsCTE = `WITH tags AS (SELECT * FROM jsonb_to_recordset($1::jsonb) AS t(archive uuid,raw text,namespace text,name text,ns text,n text)) `

func (ap *application) labels(ctx context.Context, labels []label) error {
	data, err := json.Marshal(labels)
	if err != nil {
		return err
	}
	b := &pgx.Batch{}
	b.Queue(labelsCTE+`INSERT INTO qi.namespaces(name,name_key)
        SELECT DISTINCT ON(ns) namespace,ns FROM tags ORDER BY ns,namespace
        ON CONFLICT(name_key) DO NOTHING`, data)
	b.Queue(labelsCTE+`INSERT INTO qi.labels(namespace_id,namespace_key,name,name_key)
        SELECT DISTINCT ON(t.ns,t.n) ns.id,t.ns,t.name,t.n FROM tags t
        JOIN qi.namespaces ns ON ns.name_key=t.ns
        WHERE NOT EXISTS(SELECT FROM qi.label_aliases x WHERE x.normalized_key=t.ns||':'||t.n)
        ORDER BY t.ns,t.n,t.name ON CONFLICT(normalized_key) DO NOTHING`, data)
	b.Queue(labelsCTE+`, resolved AS (
            SELECT DISTINCT raw,coalesce(l.id,x.label_id) AS id FROM tags t
            LEFT JOIN qi.labels l ON l.normalized_key=t.ns||':'||t.n
            LEFT JOIN qi.label_aliases x ON x.normalized_key=t.ns||':'||t.n
        ) INSERT INTO qi.import_label_mappings(source_id,legacy_key,label_id)
        SELECT $2,r.raw,r.id FROM resolved r JOIN qi.labels l ON l.id=r.id
        WHERE NOT l.is_system ORDER BY r.raw
        ON CONFLICT(source_id,legacy_key) DO UPDATE SET label_id=excluded.label_id`, data, ap.source)
	b.Queue(labelsCTE+`, inserted AS (INSERT INTO qi.archive_labels(archive_id,label_id,added_by,source)
        SELECT DISTINCT t.archive,m.label_id,$3::uuid,'lrr_import' FROM tags t
        JOIN qi.import_label_mappings m ON m.source_id=$2 AND m.legacy_key=t.raw
        JOIN qi.labels l ON l.id=m.label_id WHERE NOT l.is_system
        ORDER BY t.archive,m.label_id ON CONFLICT DO NOTHING RETURNING archive_id,label_id) SELECT i.archive_id,count(*),bool_or(inserted_label.namespace_key NOT IN ('timestamp','date_added')) AND EXISTS(SELECT FROM qi.archive_labels al JOIN qi.labels l ON l.id=al.label_id WHERE al.archive_id=i.archive_id AND l.normalized_key=':untag') FROM inserted i JOIN qi.labels inserted_label ON inserted_label.id=i.label_id GROUP BY i.archive_id`, data, ap.source, ap.actor)
	res := ap.tx.SendBatch(ctx, b)
	defer res.Close()
	for range 3 {
		if _, err = res.Exec(); err != nil {
			return err
		}
	}
	rows, err := res.Query()
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		var n int64
		var untag bool
		if err := rows.Scan(&id, &n, &untag); err != nil {
			return err
		}
		ap.result.LabelsAdded += n
		ap.tagged[id] = true
		if untag {
			ap.untagged[id] = true
		}
	}
	return rows.Err()
}

// Preserve unrecognized legacy syntax for review; do not silently reinterpret
// LRR's exact-match $, regex, comparisons, commas, etc. as literal search text.
func categoryQuery(q string) (kind string, ast json.RawMessage, review bool) {
	if q == "" {
		return "static", nil, false
	}
	if strings.TrimSpace(q) == "" || strings.ContainsAny(q, `$,~%|&!<>=[]/{}?`) {
		return "dynamic", nil, true
	}
	v, err := search.Parse(q)
	if err != nil || search.HasCategoryRef(v.Root) {
		return "dynamic", nil, true
	}
	ast, err = search.MarshalAST(v.Root)
	return "dynamic", ast, err != nil
}
func (ap *application) category(ctx context.Context, c Category, opts ApplyOptions) error {
	kind, ast, review := categoryQuery(c.Search)
	var id *uuid.UUID
	var storedKind *string
	if !review {
		var version *int
		if kind == "dynamic" {
			v := 1
			version = &v
		}
		var cid uuid.UUID
		var owner *uuid.UUID
		if opts.Visibility == "shared" || opts.Visibility == "personal" {
			owner = &ap.actor
		}
		err := ap.tx.QueryRow(ctx, `INSERT INTO qi.categories(library_id,visibility,kind,name,name_key,enabled,query_ast,query_schema_version,owner_user_id) VALUES($1,$8,$2,$3,$4,$5,$6,$7,$9) ON CONFLICT DO NOTHING RETURNING id`, ap.lib, kind, c.Name, catalog.NormalizeKey(c.Name), opts.EnableCategories, ast, version, opts.Visibility, owner).Scan(&cid)
		if errors.Is(err, pgx.ErrNoRows) {
			review = true // A name collision must not overwrite a previously curated category.
		} else if err != nil {
			return err
		} else {
			id = &cid
			storedKind = &kind
			ap.result.CategoriesCreated++
		}
	}
	if review {
		ap.result.CategoriesForReview++
	}
	_, err := ap.tx.Exec(ctx, `INSERT INTO qi.import_category_mappings(source_id,library_id,legacy_id,category_id,category_kind,legacy_query,needs_review) VALUES($1,$2,$3,$4,$5,$6,$7)`, ap.source, ap.lib, c.CatID, id, storedKind, c.Search, review)
	if err != nil || id == nil || kind != "static" || len(c.Archives) == 0 {
		return err
	}
	for start := 0; start < len(c.Archives); start += 4096 {
		members := c.Archives[start:min(start+4096, len(c.Archives))]
		_, err = ap.tx.Exec(ctx, `INSERT INTO qi.category_archives(category_id,library_id,archive_id,position)
            SELECT $1,$2,m.archive_id,$5::integer+min(ids.pos)-1
            FROM unnest($3::text[]) WITH ORDINALITY ids(arcid,pos)
            JOIN qi.import_archive_mappings m ON m.source_id=$4 AND m.legacy_id=ids.arcid
            GROUP BY m.archive_id ON CONFLICT DO NOTHING`, id, ap.lib, members, ap.source, start)
		if err != nil {
			return err
		}
	}
	return nil
}
