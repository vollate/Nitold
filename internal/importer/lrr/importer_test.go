package lrr

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"

	"nitold/internal/catalog"
	"nitold/internal/jobs/jobstest"
	"nitold/internal/media/source"
	"nitold/internal/search"
	"nitold/internal/storage/pg"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func TestParser(t *testing.T) {
	id := strings.Repeat("a", 40)
	data := `{"progress":[{"test":[1,2]}],"categories":[{"catid":"set1","name":"中文","archives":["` + strings.ToUpper(id) + `"]}],"archives":[{"title":"漫画","arcid":"` + id + `","tags":"artist:猫,date_added:123","session":"private"}],"tankoubons":[[[],{}]]}`
	parsed, err := ParseBackup(iotest.OneByteReader(strings.NewReader(data)))
	check(t, err)
	if len(parsed.Archives) != 1 || parsed.Archives[0].ArcID != id || parsed.Categories[0].Archives[0] != id {
		t.Fatal(parsed)
	}
	projected, err := json.Marshal(parsed)
	check(t, err)
	if strings.Contains(string(projected), "private") {
		t.Fatal("stored an unknown field")
	}
	for _, v := range []string{`{}`, `{"archives":{}}`, `{"archives":[]} {}`, `{"archives":[] ,"archives":[]}`, `{"archives":[{"arcid":"nope"}]}`, `{"archives":[`, `{"categories":[{"catid":"x","name":"c","archives":["bad"]}]}`, `{"categories":[],"ignored":[[[}`} {
		if _, err := ParseBackup(strings.NewReader(v)); err == nil {
			t.Errorf("accepted %s", v)
		}
	}
	f := func(s string, n int64, count int) error {
		return parse(strings.NewReader(s), n, count, func(Archive) error { return nil }, func(Category) error { return nil })
	}
	check(t, f(data, int64(len(data)), 1))
	if !errors.Is(f(data+" ", int64(len(data)), 1), ErrLimit) || !errors.Is(f(data, int64(len(data)), 0), ErrLimit) {
		t.Fatal("bounds not enforced")
	}
	if _, err := ParseBackup(strings.NewReader(fmt.Sprintf(`{"archives":[{"arcid":%q},{"arcid":%q}]}`, id, strings.ToUpper(id)))); !errors.Is(err, ErrInvalidBackup) {
		t.Fatal("duplicate ID accepted", err)
	}
}

func TestUploaderEncoding(t *testing.T) {
	// Synthetic example, not a guess at the original handle. Its old key
	// looks exactly like the report when C1 controls are not rendered.
	const data = `{"archives":[{"arcid":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","tags":"artist:猫, uploader:æ\u009c¨å£°å\u009c¨ä¸\u0096æ\u0083\u0085å\u009c¨"}]}`
	b, err := ParseBackup(iotest.OneByteReader(strings.NewReader(data)))
	check(t, err)
	_, raw, _ := strings.Cut(b.Archives[0].Tags, ", ")
	oldKey := catalog.NormalizeKey(raw)
	visible := strings.Map(func(r rune) rune {
		if r >= 0x80 && r <= 0x9f {
			return -1
		}
		return r
	}, oldKey)
	if visible != "uploader:æ ̈å£°å ̈ä ̧æå ̈" || visible == oldKey {
		t.Fatalf("unexpected projection: %q from %q", visible, oldKey)
	}
	l, ok := normalize(raw)
	if !ok || l.Raw != raw || l.Name != "木声在世情在" || l.N != l.Name || l.NS != "uploader" {
		t.Fatalf("%+q", l)
	}
	for _, name := range []string{
		"横声在中央", "桜声", "中", "声", "한글", "FR春風", "你", "内", "情",
		"ラーメン", "ユーザー", "スター", "桜・声", "【汉化】", "「桜声」", "（中文）",
		"『桜』〜〆　声", "ＡＢＣ", "１２３", "ﾕｰｻﾞｰ", "人", "赵", "麺", "說", "庵", "媪", "FR人",
	} {
		var latin strings.Builder
		for _, v := range []byte(name) {
			latin.WriteRune(rune(v))
		}
		for _, input := range []string{name, latin.String()} {
			for _, prefix := range []string{"Uploader:", "uploader:\t\r\n "} {
				raw := prefix + input
				l, ok := normalize(" " + raw + " \t\r\n")
				if !ok || l.Raw != raw || l.Name != name || l.N != catalog.NormalizeKey(name) {
					t.Errorf("%q: %+q", raw, l)
				}
			}
		}
	}
	for _, name := range []string{"Café", "Müller", "Björk", "über", "éäöå", "Ã©", "å£°\tA", "ï»¿å£°", "å£°æ", "æ ̈å£°å ̈ä ̧æå ̈", "å£°猫", "å£°ï¿½", "å£°À¯", "å£°í\u00a0\u0080"} {
		if l, ok := normalize("uploader:" + name); !ok || l.Name != name {
			t.Errorf("unexpected change: %q -> %q", name, l.Name)
		}
	}
	if l, ok := normalize("artist:å£°"); !ok || l.Name != "å£°" {
		t.Fatal(l)
	}
}

func TestIdentityAndCategoryConversion(t *testing.T) {
	for raw, want := range map[string]string{" ＡrTiSt:  猫 ": "artist:猫", "Language:Chinese": "language:chinese", "Full Color": ":full color", "类别:中文": "类别:中文", "date_added:1": "date_added:1", "ns:a:b": "ns:a:b"} {
		l, ok := normalize(raw)
		if !ok || l.NS+":"+l.N != want {
			t.Fatal(raw, l)
		}
	}
	for _, bad := range []string{"  ", ":untag", "ＵＮＴＡＧ", "artist:", "a\x00b"} {
		if _, ok := normalize(bad); ok {
			t.Fatal(bad)
		}
	}
	for _, tt := range []struct {
		q, kind string
		review  bool
	}{{"", "static", false}, {"artist:猫", "dynamic", false}, {`artist:"Alicia`, "dynamic", true}, {"artist:cat$", "dynamic", true}, {"category:loop", "dynamic", true}} {
		k, ast, review := categoryQuery(tt.q)
		if k != tt.kind || review != tt.review {
			t.Fatal(tt, k, review)
		}
		if k == "dynamic" && !review {
			_, err := search.UnmarshalAST(ast)
			check(t, err)
		}
	}
}

func TestPreviewApply(t *testing.T) {
	ctx := context.Background()
	pool := jobstest.Pool(t)
	root := t.TempDir()
	libPath := filepath.Join(root, "books")
	check(t, os.Mkdir(libPath, 0700))
	s := NewService(pool, root)
	var admin, reader, lib, other uuid.UUID
	id := func(stmt string, args ...any) uuid.UUID {
		t.Helper()
		var id uuid.UUID
		check(t, pool.QueryRow(ctx, stmt, args...).Scan(&id))
		return id
	}
	admin = id(`INSERT INTO qi.users(login_key,display_name,role) VALUES('admin','Admin','admin') RETURNING id`)
	reader = id(`INSERT INTO qi.users(login_key,display_name) VALUES('reader','Reader') RETURNING id`)
	lib = id(`INSERT INTO qi.libraries(name,root_path) VALUES('books','books') RETURNING id`)
	other = id(`INSERT INTO qi.libraries(name,root_path) VALUES('other','missing') RETURNING id`)
	// Real M2 ZIP scanner and a pre-M2 revision with no fingerprint.
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	noise, err := w.CreateHeader(&zip.FileHeader{Name: "padding.bin", Method: zip.Store})
	check(t, err)
	_, err = noise.Write(bytes.Repeat([]byte("z"), 512100))
	check(t, err)
	img, err := w.Create("page.png")
	check(t, err)
	check(t, png.Encode(img, image.NewGray(image.Rect(0, 0, 5, 8))))
	check(t, w.Close())
	zid := fmt.Sprintf("%x", sha1.Sum(buf.Bytes()[:512000]))
	check(t, os.WriteFile(filepath.Join(libPath, "A.cbz"), buf.Bytes(), 0600))
	sc := catalog.NewScanner(pool, source.Opener{}, root)
	seen := 0
	rep, err := sc.ScanLibraryWithProgress(ctx, lib, func(done, total int, path string) {
		seen++
		if done != 1 || total != 1 || path != "A.cbz" {
			t.Fatal(done, total, path)
		}
	})
	check(t, err)
	if seen != 1 || rep.Created != 1 {
		t.Fatal(rep)
	}
	var saved string
	check(t, pool.QueryRow(ctx, `SELECT source_fingerprint->>'prefix_sha1' FROM qi.archive_revisions`).Scan(&saved))
	if saved != zid {
		t.Fatal(saved, zid)
	}
	check(t, os.Remove(filepath.Join(libPath, "A.cbz"))) // persisted prefix must work without disk.
	legacy := append(bytes.Repeat([]byte("x"), 512000), []byte("ignored")...)
	lid := fmt.Sprintf("%x", sha1.Sum(legacy[:512000]))
	check(t, os.WriteFile(filepath.Join(libPath, "legacy.rar"), legacy, 0600))
	seed := func(l uuid.UUID, title, path, key, prefix string) uuid.UUID {
		t.Helper()
		a := id(`INSERT INTO qi.archives(library_id,title,title_sort) VALUES($1,$2,$2) RETURNING id`, l, title)
		r := id(`INSERT INTO qi.archive_revisions(archive_id,revision_no,format,source_bytes,source_fingerprint,page_count,budget_checked,status,published_at,manifest_sha256) VALUES($1,1,'rar',50,$2,1,true,'ready',now(),decode(repeat('00',32),'hex')) RETURNING id`, a, map[string]string{"prefix_sha1": prefix})
		_, err := pool.Exec(ctx, `UPDATE qi.archives SET active_revision_id=$2,status='ready' WHERE id=$1`, a, r)
		check(t, err)
		_, err = pool.Exec(ctx, `INSERT INTO qi.archive_locations(archive_id,library_id,revision_id,storage_root,object_key) VALUES($1,$2,$3,$4,$5)`, a, l, r, path, key)
		check(t, err)
		return a
	}
	legacyA := seed(lib, "DUP", "books", "legacy.rar", "")
	seed(lib, "ＤＵＰ", "books", "other.rar", strings.Repeat("1", 40))
	seed(other, "elsewhere", "missing", "no-file.rar", zid)
	// Both canonical and alias matches; do not import aliases of system labels.
	var real int64
	check(t, pool.QueryRow(ctx, `INSERT INTO qi.labels(namespace_id,namespace_key,name,name_key) SELECT id,'','Full color','full color' FROM qi.namespaces WHERE name_key='' RETURNING id`).Scan(&real))
	_, err = pool.Exec(ctx, `INSERT INTO qi.label_aliases(label_id,namespace_key,name_key) VALUES($1,'','colored')`, real)
	check(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO qi.label_aliases(label_id,namespace_key,name_key) SELECT id,'','unlabeled' FROM qi.labels WHERE is_system`)
	check(t, err)
	dupID := strings.Repeat("2", 40)
	unknownID := strings.Repeat("3", 40)
	nameID := strings.Repeat("4", 40)
	b := Backup{Archives: []Archive{{ArcID: zid, Title: "DUP", Tags: "Artist:猫,Colored, full color,ＵＮＴＡＧ, unlabeled, date_added:10"}, {ArcID: strings.ToUpper(lid), Tags: "语言:中文"}, {ArcID: dupID, Title: "dup", Tags: "must-not-import"}, {ArcID: unknownID, Title: "unknown"}, {ArcID: nameID, Filename: "other.rar", Tags: "b"}}, Categories: []Category{{CatID: "s", Name: "Static", Archives: []string{lid, zid, dupID}}, {CatID: "d", Name: "Dynamic", Search: "artist:猫"}, {CatID: "r", Name: "Legacy", Search: "artist:cats$"}}}
	ab, _ := json.Marshal(b.Archives)
	cb, _ := json.Marshal(b.Categories)
	input := fmt.Sprintf(`{"categories":%s,"sessions":{"secret":"private"},"archives":%s,"progress":[123]}  `, cb, ab)
	if _, err = s.Preview(ctx, reader, lib, "source", strings.NewReader(input)); !errors.Is(err, ErrForbidden) {
		t.Fatal(err)
	}
	p, err := s.Preview(ctx, admin, lib, "source", strings.NewReader(input))
	check(t, err)
	if p.Matched != 3 || p.Ambiguous != 1 || p.Unmatched != 1 || p.Categories != 3 || p.InputDigest != fmt.Sprintf("%x", sha256.Sum256([]byte(input))) || len(p.MappingDigest) != 64 {
		t.Fatal(p)
	}
	if p.Matches[1].ArchiveID == nil || *p.Matches[1].ArchiveID != legacyA || p.Matches[1].Method != "prefix_sha1" || p.Matches[2].Method != "ambiguous" || p.Matches[4].Method != "filename" {
		t.Fatal(p.Matches)
	}
	count := func(stmt string, args ...any) int {
		t.Helper()
		var n int
		check(t, pool.QueryRow(ctx, stmt, args...).Scan(&n))
		return n
	}
	if count(`SELECT count(*) FROM qi.archive_labels WHERE source='lrr_import'`) != 0 {
		t.Fatal("preview mutated labels")
	}
	if _, err = s.Apply(ctx, reader, p.RunID, ApplyOptions{}); !errors.Is(err, ErrForbidden) {
		t.Fatal(err)
	}
	// Restart (new service, library path no longer needed), category-first input.
	s = NewService(pool, "/nonexistent")
	a, err := s.Apply(ctx, admin, p.RunID, ApplyOptions{})
	check(t, err)
	if a.ArchivesMatched != 3 || a.LabelsAdded != 5 || a.CategoriesCreated != 2 || a.CategoriesForReview != 1 {
		t.Fatal(a)
	}
	if count(`SELECT count(*) FROM qi.archives WHERE id=$1 AND created_at=to_timestamp(10)`, p.Matches[0].ArchiveID) != 1 {
		t.Fatal("date_added import did not update archive date")
	}
	a2, err := s.Apply(ctx, admin, p.RunID, ApplyOptions{EnableCategories: true})
	check(t, err)
	if a != a2 {
		t.Fatal(a, a2)
	}
	if count(`SELECT count(*) FROM qi.audit_events WHERE action='lrr.apply'`) != 1 || count(`SELECT count(*) FROM qi.categories WHERE enabled`) != 0 || count(`SELECT count(*) FROM qi.import_category_mappings WHERE needs_review AND category_id IS NULL`) != 1 {
		t.Fatal("unexpected category/audit state")
	}
	if count(`SELECT count(*) FROM qi.import_label_mappings WHERE legacy_key='Colored' AND label_id=$1`, real) != 1 || count(`SELECT count(*) FROM qi.import_label_mappings m JOIN qi.labels l ON l.id=m.label_id WHERE l.is_system`) != 0 || count(`SELECT count(*) FROM qi.labels WHERE name='must-not-import'`) != 0 {
		t.Fatal("alias/untag/ambiguous archive handling")
	}
	if count(`SELECT count(*) FROM qi.archive_labels al JOIN qi.labels l ON l.id=al.label_id WHERE al.archive_id=$1 AND l.is_system`, legacyA) != 0 {
		t.Fatal("untag not removed")
	}
	if count(`SELECT count(*) FROM qi.category_archives`) != 2 || count(`SELECT count(*) FROM qi.category_archives WHERE position=0 AND archive_id=$1`, legacyA) != 1 {
		t.Fatal("lost static category order")
	}
	var ast []byte
	check(t, pool.QueryRow(ctx, `SELECT query_ast FROM qi.categories WHERE kind='dynamic'`).Scan(&ast))
	expr, err := search.UnmarshalAST(ast)
	check(t, err)
	if !reflect.DeepEqual(expr, search.TermExpr{Kind: search.Label, Value: "artist:猫"}) {
		t.Fatal(expr)
	}
	if count(`SELECT count(*) FROM qi.user_revision_progress`) != 0 || count(`SELECT count(*) FROM qi.sessions`) != 0 {
		t.Fatal("imported private data")
	}
	after, err := os.ReadFile(filepath.Join(libPath, "legacy.rar"))
	check(t, err)
	if !bytes.Equal(after, legacy) {
		t.Fatal("modified source archive")
	}
	// Even a library with old unfingerprinted revisions requires no file access
	// if all input IDs resolve in the persisted index.
	only, err := s.Preview(ctx, admin, lib, "cached", strings.NewReader(fmt.Sprintf(`{"archives":[{"arcid":%q}]}`, zid)))
	check(t, err)
	check(t, s.DiscardPreview(ctx, admin, only.RunID))
	t.Run("uploader legacy keys resolve to the same searchable label", func(t *testing.T) {
		input := fmt.Sprintf(`{"archives":[{"arcid":%q,"tags":"uploader:æ¡\u009cå£°, uploader:桜声"}]}`, zid)
		p, err := s.Preview(ctx, admin, lib, "uploader", strings.NewReader(input))
		check(t, err)
		a, err := s.Apply(ctx, admin, p.RunID, ApplyOptions{})
		check(t, err)
		q, err := search.Parse(`uploader:"桜声"`)
		check(t, err)
		if p.Labels != 1 || a.LabelsAdded != 1 || count(`SELECT count(*) FROM qi.import_label_mappings m
			JOIN qi.labels l ON l.id=m.label_id WHERE m.source_id=$1 AND l.normalized_key=$2 AND l.name='桜声'`, p.SourceID, q.Terms[0].Value) != 2 {
			t.Fatal(p, a)
		}
	})
	t.Run("personal categories belong to the importing admin", func(t *testing.T) {
		input := fmt.Sprintf(`{"archives":[{"arcid":%q}],"categories":[{"catid":"p","name":"Private shelf","archives":[%q]}]}`, zid, zid)
		p, err := s.Preview(ctx, admin, lib, "personal", strings.NewReader(input))
		check(t, err)
		_, err = s.Apply(ctx, admin, p.RunID, ApplyOptions{Visibility: "personal"})
		check(t, err)
		var owner uuid.UUID
		check(t, pg.WithUserTx(ctx, pool, admin, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT owner_user_id FROM qi.categories WHERE visibility='personal' AND name='Private shelf'`).Scan(&owner)
		}))
		if owner != admin {
			t.Fatal("unexpected category owner", owner)
		}
	})
	t.Run("durable plan larger than JSONB report", func(t *testing.T) {
		svc := NewService(pool, root)
		var b Backup
		tags := strings.Repeat("x", 800) + ",batch label"
		for i := range 110 {
			b.Archives = append(b.Archives, Archive{ArcID: fmt.Sprintf("%040x", i+1000)})
		}
		for i := range 500 {
			b.Archives = append(b.Archives, Archive{ArcID: fmt.Sprintf("%040x", i), Filename: "other.rar", Tags: tags})
		}
		b.Categories = []Category{{CatID: "enable", Name: "Enabled", Search: "artist:猫"}}
		raw, err := json.Marshal(b)
		check(t, err)
		p, err := svc.Preview(ctx, admin, lib, "large", bytes.NewReader(raw))
		check(t, err)
		if p.Matched != 500 || p.Unmatched != 110 || len(p.Matches) != 100 || len(p.MatchedSamples) != 50 || len(p.UnmatchedSamples) != 50 || p.MatchedSamples[0].ArcID != b.Archives[110].ArcID || p.UnmatchedSamples[0].ArchiveID != nil {
			t.Fatal(p)
		}
		res, err := svc.Apply(ctx, admin, p.RunID, ApplyOptions{EnableCategories: true})
		check(t, err)
		if res.ArchivesMatched != 500 || res.LabelsAdded != 1 || count(`SELECT count(*) FROM qi.categories WHERE name='Enabled' AND enabled`) != 1 {
			t.Fatal(res)
		}
	})
	// A stale preview cannot tag replacement content or commit partial work.
	s = NewService(pool, root)
	p2, err := s.Preview(ctx, admin, lib, "rerun", strings.NewReader(input))
	check(t, err)
	if p.MappingDigest != p2.MappingDigest {
		t.Fatal("nondeterministic mapping digest")
	}
	_, err = pool.Exec(ctx, `UPDATE qi.archives SET status='deleted' WHERE id=$1`, legacyA)
	check(t, err)
	if _, err = s.Apply(ctx, admin, p2.RunID, ApplyOptions{}); err == nil {
		t.Fatal("applied stale match")
	}
	if count(`SELECT count(*) FROM qi.import_archive_mappings WHERE source_id=$1`, p2.SourceID) != 0 {
		t.Fatal("partial apply")
	}
	check(t, s.DiscardPreview(ctx, admin, p2.RunID))
	if _, err = s.Apply(ctx, admin, p2.RunID, ApplyOptions{}); err == nil {
		t.Fatal("applied discarded preview")
	}
	if count(`SELECT count(*) FROM pg_largeobject_metadata WHERE lomowner=current_user::regrole`) != 0 {
		t.Fatal("leaked preview objects")
	}
}

func TestRedisWhitelist(t *testing.T) {
	if os.Getenv("NITOLD_LRR_TEST_REDIS") != "1" {
		t.Skip("set NITOLD_LRR_TEST_REDIS=1 for disposable Redis ACL test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	u := privateRedisURL(t, ctx)
	opts, err := redis.ParseURL(u.String())
	check(t, err)
	c := redis.NewClient(opts)
	defer c.Close()
	for c.Ping(ctx).Err() != nil {
		if ctx.Err() != nil {
			t.Fatal(ctx.Err())
		}
		time.Sleep(10 * time.Millisecond)
	}
	id := strings.Repeat("0", 40)
	check(t, c.HSet(ctx, id, "name", "Title", "tags", "ns:猫", "session", "secret").Err())
	check(t, c.HSet(ctx, "SET_cat", "name", "Book", "archives", fmt.Sprintf(`["%s"]`, id)).Err())
	check(t, c.HSet(ctx, "sessions", "name", "private").Err())
	check(t, c.Do(ctx, "ACL", "SETUSER", "ro", "on", ">test", "~"+id, "~SET_*", "-@all", "+scan", "+hmget", "+hello", "+auth").Err())
	u.User = url.UserPassword("ro", "test")
	b, err := ReadOnlyRedisBackup(ctx, u.String())
	check(t, err)
	if len(b.Archives) != 1 || b.Archives[0].Title != "Title" || len(b.Categories) != 1 || b.Categories[0].Archives[0] != id {
		t.Fatal(b)
	}
}

// Never change ACLs on a developer's existing Redis instance.
func privateRedisURL(t *testing.T, ctx context.Context) *url.URL {
	t.Helper()
	if bin, err := exec.LookPath("redis-server"); err == nil {
		dir := t.TempDir()
		sock := filepath.Join(dir, "redis.sock")
		cmd := exec.CommandContext(ctx, bin, "--port", "0", "--unixsocket", sock, "--unixsocketperm", "700", "--dir", dir, "--save", "", "--appendonly", "no")
		check(t, cmd.Start())
		t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
		return &url.URL{Scheme: "unix", Path: sock}
	}
	docker := func(args ...string) string {
		t.Helper()
		o, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("docker: %s: %v", o, err)
		}
		return strings.TrimSpace(string(o))
	}
	name := "nitold-lrr-test-" + uuid.NewString()
	docker("run", "-d", "--rm", "--name", name, "--pull=never", "-p", "127.0.0.1::6379", "docker.io/library/redis:latest")
	t.Cleanup(func() {
		o, err := exec.Command("docker", "rm", "-f", name).CombinedOutput()
		if err != nil {
			t.Errorf("cleanup: %s %v", o, err)
		}
	})
	return &url.URL{Scheme: "redis", Host: docker("port", name, "6379/tcp"), Path: "/0"}
}
