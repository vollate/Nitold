package lrr

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"

	"github.com/redis/go-redis/v9"
)

// ReadOnlyRedisBackup reads the database selected by redisURL. The source ACL
// need only permit connection setup, SCAN and HMGET. No KEYS, wildcard HGETALL,
// session reads or writes. SCAN can yield duplicate keys, so deduplicate locally.
func ReadOnlyRedisBackup(ctx context.Context, redisURL string) (Backup, error) {
	opt, err := redis.ParseURL(redisURL)
	if err != nil {
		return Backup{}, err
	}
	opt.DisableIdentity = true
	opt.ClientName = ""
	opt.Protocol = 2
	opt.ContextTimeoutEnabled = true
	client := redis.NewClient(opt)
	defer client.Close()
	out := Backup{Archives: []Archive{}, Categories: []Category{}}
	seen := map[string]bool{}
	total := 0
	for _, pattern := range []string{strings.Repeat("?", 40), "SET_*"} {
		var cursor uint64
		for {
			keys, next, err := client.ScanType(ctx, cursor, pattern, 256, "hash").Result()
			if err != nil {
				return Backup{}, err
			}
			for _, key := range keys {
				if seen[key] {
					continue
				}
				cat := strings.HasPrefix(key, "SET_")
				if !cat && !validID(key) {
					continue
				}
				seen[key] = true
				fields := []string{"name", "tags"}
				if cat {
					fields = []string{"name", "archives", "search"}
				} else if len(out.Archives) >= MaxArchives {
					return Backup{}, ErrLimit
				}
				vals, err := client.HMGet(ctx, key, fields...).Result()
				if err != nil {
					return Backup{}, err
				}
				s := make([]string, len(vals))
				total += len(key) + 64
				for i, v := range vals {
					if v == nil {
						continue
					}
					var ok bool
					s[i], ok = v.(string)
					if !ok {
						return Backup{}, errors.New("invalid Redis hash value")
					}
					total += len(s[i])
					if total > MaxBackupBytes {
						return Backup{}, ErrLimit
					}
				}
				if cat {
					c := Category{CatID: strings.TrimPrefix(key, "SET_"), Name: s[0], Search: s[2]}
					if !validCategory(c) {
						return Backup{}, ErrInvalidBackup
					}
					if members := strings.TrimSpace(s[1]); members != "" {
						if !strings.HasPrefix(members, "[") {
							c.Archives = strings.Split(members, ",")
						} else if err = json.Unmarshal([]byte(s[1]), &c.Archives); err != nil {
							return Backup{}, err
						}
					}
					for i, id := range c.Archives {
						id = strings.TrimSpace(id)
						if !validID(id) {
							return Backup{}, ErrInvalidBackup
						}
						c.Archives[i] = strings.ToLower(id)
					}
					out.Categories = append(out.Categories, c)
				} else {
					out.Archives = append(out.Archives, Archive{ArcID: strings.ToLower(key), Title: s[0], Tags: s[1]})
				}
			}
			cursor = next
			if cursor == 0 {
				break
			}
		}
	}
	sort.Slice(out.Archives, func(i, j int) bool { return out.Archives[i].ArcID < out.Archives[j].ArcID })
	sort.Slice(out.Categories, func(i, j int) bool { return out.Categories[i].CatID < out.Categories[j].CatID })
	return out, nil
}
