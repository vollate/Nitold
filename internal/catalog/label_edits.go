package catalog

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// applyLabelChanges runs after authorization and archive locking. Resolve both
// lists before changing any associations; an ID in both lists ends up attached.
func applyLabelChanges(ctx context.Context, tx pgx.Tx, actor *uuid.UUID, archives []uuid.UUID, add, remove []string, source string) error {
	old, err := resolveLabelIDs(ctx, tx, remove, false, source == "plugin")
	if err != nil {
		return err
	}
	newIDs, err := resolveLabelIDs(ctx, tx, add, true, source == "plugin")
	if err != nil {
		return err
	}
	if len(old) > 0 {
		if _, err := tx.Exec(ctx, `DELETE FROM qi.archive_labels WHERE archive_id=ANY($1::uuid[]) AND label_id=ANY($2::bigint[])`, archives, old); err != nil {
			return err
		}
	}
	if len(newIDs) > 0 {
		_, err = tx.Exec(ctx, `INSERT INTO qi.archive_labels(archive_id,label_id,added_by,source)
   SELECT a.id,l.id,$3,$4 FROM unnest($1::uuid[]) a(id) CROSS JOIN unnest($2::bigint[]) l(id)
   ORDER BY a.id,l.id ON CONFLICT DO NOTHING`, archives, newIDs, actor, source)
	}
	return err
}

// Resolve a list with one dictionary lookup, irrespective of archive count.
// Keep the first requested display spelling, but deduplicate normalized keys
// before upserting, and deduplicate IDs again after alias resolution.
func resolveLabelIDs(ctx context.Context, tx pgx.Tx, raw []string, create, restrictNamespace bool) ([]int64, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	display := make(map[string]string, len(raw))
	keys := make([]string, 0, len(raw))
	for _, s := range raw {
		ns, name, err := ParseLabel(s)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidInput, err)
		}
		key := ns + ":" + name
		if key == ":untag" {
			return nil, ErrSystemLabelImmutable
		}
		if _, ok := display[key]; !ok {
			keys = append(keys, key)
			display[key] = s
		}
	}
	resolved := make(map[string]int64, len(keys))
	// qi_app must use the public dictionaries, not the private key registry.
	collect := func(sql string, args ...any) error {
		rows, err := tx.Query(ctx, sql, args...)
		if err != nil {
			return err
		}
		var key string
		var id int64
		var system bool
		_, err = pgx.ForEachRow(rows, []any{&key, &id, &system}, func() error {
			if system {
				return ErrSystemLabelImmutable
			}
			resolved[key] = id
			return nil
		})
		return err
	}
	if err := collect(`SELECT normalized_key,id,is_system FROM qi.labels WHERE normalized_key=ANY($1::text[])
  UNION ALL SELECT x.normalized_key,l.id,l.is_system OR ($2 AND x.namespace_key<>l.namespace_key) FROM qi.label_aliases x JOIN qi.labels l ON l.id=x.label_id WHERE x.normalized_key=ANY($1::text[])`, keys, restrictNamespace); err != nil {
		return nil, err
	}
	if create && len(resolved) < len(keys) {
		var namespaces, names, nsKeys, nameKeys []string
		for _, key := range keys {
			if _, ok := resolved[key]; ok {
				continue
			}
			ns, name, scoped := strings.Cut(display[key], ":")
			if !scoped {
				ns, name = "", ns
			}
			ns, name = strings.TrimSpace(ns), strings.TrimSpace(name)
			if utf8.RuneCountInString(ns) > 128 || utf8.RuneCountInString(name) > 500 {
				return nil, ErrInvalidInput
			}
			nsKey, nameKey, _ := strings.Cut(key, ":")
			namespaces = append(namespaces, ns)
			names = append(names, name)
			nsKeys = append(nsKeys, nsKey)
			nameKeys = append(nameKeys, nameKey)
		}
		// Upsert each missing canonical label and its namespace in stable key
		// order. RETURNING also supplies the ID if a concurrent insert won.
		if err := collect(`WITH input AS (
    SELECT * FROM unnest($1::text[], $2::text[], $3::text[], $4::text[]) WITH ORDINALITY AS x(ns, name, ns_key, name_key, ord)
   ), ns AS (
    INSERT INTO qi.namespaces(name,name_key) SELECT DISTINCT ON(ns_key) ns,ns_key FROM input ORDER BY ns_key,ord
    ON CONFLICT(name_key) DO UPDATE SET name_key=excluded.name_key RETURNING id,name_key
   ) INSERT INTO qi.labels(namespace_id,namespace_key,name,name_key)
    SELECT ns.id,x.ns_key,x.name,x.name_key FROM input x JOIN ns ON ns.name_key=x.ns_key ORDER BY x.ns_key,x.name_key
    ON CONFLICT(namespace_id,name_key) DO UPDATE SET name_key=excluded.name_key RETURNING normalized_key,id,is_system`, namespaces, names, nsKeys, nameKeys); err != nil {
			return nil, err
		}
	}
	return slices.Compact(slices.Sorted(maps.Values(resolved))), nil
}
