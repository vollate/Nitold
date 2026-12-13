package jobs

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"nitold/internal/catalog"
	"nitold/internal/jobs/jobstest"
	"nitold/internal/media"
)

func TestPruneEvents(t *testing.T) {
	ctx := t.Context()
	pool := jobstest.Pool(t)
	s := NewStore(pool, nil)
	_, err := pool.Exec(ctx, `INSERT INTO qi.jobs(kind,status,finished_at,lease_owner,lease_until) VALUES
        ('queued','queued',NULL,NULL,NULL),
        ('running','running',NULL,gen_random_uuid(),now()+interval '1 minute'),
        ('succeeded','succeeded',now(),NULL,NULL),
        ('failed','failed',now(),NULL,NULL),
        ('cancelled','cancelled',now(),NULL,NULL);
        INSERT INTO qi.job_events(job_id,seq,event_type,created_at)
        SELECT id,i,'plugin.log',now()-interval '31 days' FROM qi.jobs,
            generate_series(1, CASE WHEN kind='succeeded' THEN 5001 ELSE 1 END) i;
        INSERT INTO qi.job_events(job_id,seq,event_type)
        SELECT id,5002,'recent' FROM qi.jobs WHERE kind='succeeded'`)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []time.Duration{0, -time.Hour} {
		if n, err := s.PruneEvents(ctx, d); n != 0 || err != nil {
			t.Fatal("disabled", n, err)
		}
	}
	if n, err := s.PruneEvents(ctx, 30*24*time.Hour); n != 5003 || err != nil {
		t.Fatal("pruned", n, err)
	}
	jobs, err := s.List(ctx, ListFilter{})
	if err != nil || len(jobs) != 5 {
		t.Fatal("lost jobs", len(jobs), err)
	}
	for _, j := range jobs {
		events, err := s.ListEventsAfter(ctx, j.ID, 0, 10)
		want := map[string]string{"queued": "plugin.log", "running": "plugin.log", "succeeded": "recent"}[j.Kind]
		if err != nil || (want == "" && len(events) != 0) || (want != "" && (len(events) != 1 || events[0].EventType != want)) {
			t.Fatal(j.Kind, events, err)
		}
	}
}

func TestQueue(t *testing.T) {
	pool := jobstest.Pool(t)
	s := NewStore(pool, nil)
	ctx := context.Background()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	input := EnqueueInput{Kind: "test", DedupeKey: "same", MaxAttempts: 2, Priority: 10}
	j, d, err := s.Enqueue(ctx, input)
	check(err)
	if d {
		t.Fatal("first insert deduped")
	}
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			other, d, err := s.Enqueue(ctx, input)
			if err != nil || !d || other.ID != j.ID {
				t.Errorf("dedupe %v %v %v", other, d, err)
			}
			_, err = s.AppendEvent(ctx, j.ID, "step", nil)
			if err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	events, err := s.ListEventsAfter(ctx, j.ID, 7, 4)
	check(err)
	if len(events) != 4 || events[0].Seq != 8 || events[3].Seq != 11 {
		t.Fatal(events)
	}
	_, err = s.AppendEvent(ctx, j.ID, "oversized", map[string]any{"x": strings.Repeat("x", 17000)})
	if err == nil {
		t.Fatal("unbounded event")
	}
	jj, err := s.Get(ctx, j.ID)
	check(err)
	if jj.EventSeq != 12 {
		t.Fatal("non-atomic event seq", jj)
	}
	low, _, err := s.Enqueue(ctx, EnqueueInput{Kind: KindLibraryScan})
	check(err)
	worker := uuid.New()
	claimed, err := s.Claim(ctx, worker, time.Minute)
	check(err)
	if claimed == nil || claimed.ID != j.ID || claimed.Attempt != 1 || claimed.LeaseToken != 1 {
		t.Fatal(claimed)
	}
	second, err := s.Claim(ctx, worker, time.Minute)
	check(err)
	if second.ID != low.ID {
		t.Fatal(second)
	}
	next, err := s.Claim(ctx, worker, time.Minute)
	check(err)
	if next != nil {
		t.Fatal(next)
	}
	cancelled, err := s.Heartbeat(ctx, j.ID, worker, 1, time.Minute, .3)
	check(err)
	if cancelled {
		t.Fatal("spurious cancel")
	}
	_, err = s.Heartbeat(ctx, j.ID, uuid.New(), 1, time.Minute, .9)
	if !errors.Is(err, ErrLeaseLost) {
		t.Fatal(err)
	}
	_, err = pool.Exec(ctx, `UPDATE qi.jobs SET lease_until=now()-interval '1 second' WHERE id=$1`, j.ID)
	check(err)
	if err = s.Complete(ctx, j.ID, worker, 1, nil); !errors.Is(err, ErrLeaseLost) {
		t.Fatal(err)
	}
	n, err := s.ReapExpired(ctx)
	check(err)
	if n != 1 {
		t.Fatal(n)
	}
	reclaim, err := s.Claim(ctx, worker, time.Minute)
	check(err)
	if reclaim.ID != j.ID || reclaim.LeaseToken != 2 || reclaim.Attempt != 2 {
		t.Fatal(reclaim)
	}
	if err = s.Fail(ctx, j.ID, worker, 1, "stale", 0); !errors.Is(err, ErrLeaseLost) {
		t.Fatal(err)
	}
	check(s.Fail(ctx, j.ID, worker, 2, "broken", 0))
	jj, err = s.Get(ctx, j.ID)
	check(err)
	if jj.Status != "failed" || *jj.ErrorCode != "broken" || jj.LeaseOwner != nil {
		t.Fatal(jj)
	}
	// If the event cannot be stored, do not commit just the result.
	if err := s.Complete(ctx, low.ID, worker, 1, map[string]string{"error": strings.Repeat("x", 17000)}); err == nil {
		t.Fatal("non-atomic scan completion")
	}
	check(s.Cancel(ctx, low.ID))
	cancelled, err = s.Heartbeat(ctx, low.ID, worker, 1, time.Minute, .5)
	check(err)
	if !cancelled {
		t.Fatal("missed cancel")
	}
	check(s.Complete(ctx, low.ID, worker, 1, catalog.ScanReport{Failed: 1}))
	list, err := s.List(ctx, ListFilter{Status: "cancelled"})
	check(err)
	if len(list) != 1 || list[0].ID != low.ID || list[0].Result != nil || list[0].EventSeq != 0 {
		t.Fatal(list)
	}
	replacement, d, err := s.Enqueue(ctx, input)
	check(err)
	if d || replacement.ID == j.ID {
		t.Fatal(replacement)
	}
	retryJob, err := s.Claim(ctx, worker, time.Minute)
	check(err)
	if retryJob == nil || retryJob.ID != replacement.ID {
		t.Fatal(retryJob)
	}
	check(s.Cancel(ctx, replacement.ID))
	check(s.Fail(ctx, replacement.ID, worker, retryJob.LeaseToken, "handler_failed", 0))
	cancelledJob, err := s.Get(ctx, replacement.ID)
	check(err)
	if cancelledJob.Status != "cancelled" || cancelledJob.ErrorCode != nil {
		t.Fatal(cancelledJob)
	}
	next, err = s.Claim(ctx, worker, time.Minute)
	check(err)
	if next != nil {
		t.Fatal(next)
	}
	t.Run("parallel claims", func(t *testing.T) {
		const count = 8
		for range count {
			_, _, err := s.Enqueue(ctx, EnqueueInput{Kind: "many", MaxAttempts: 1})
			check(err)
		}
		ids := make(chan uuid.UUID, count)
		for range count {
			wg.Add(1)
			go func() {
				defer wg.Done()
				v, err := s.Claim(ctx, uuid.New(), time.Minute)
				if err != nil || v == nil {
					t.Errorf("claim %v %v", v, err)
					return
				}
				ids <- v.ID
			}()
		}
		wg.Wait()
		close(ids)
		seen := map[uuid.UUID]bool{}
		for id := range ids {
			if seen[id] {
				t.Fatal("duplicate claim")
			}
			seen[id] = true
		}
		_, err := pool.Exec(ctx, `UPDATE qi.jobs SET lease_until=now()-interval '1 second' WHERE kind='many'`)
		check(err)
		n, err := s.ReapExpired(ctx)
		check(err)
		if n != count {
			t.Fatal(n)
		}
		list, err := s.List(ctx, ListFilter{Kind: "many", Status: "failed"})
		check(err)
		if len(list) != count {
			t.Fatal(list)
		}
	})
	t.Run("runner retries then succeeds", func(t *testing.T) {
		r := NewRunner(s, 2)
		r.Register("work", func(ctx context.Context, j Job, progress func(float64)) (any, error) {
			if j.Attempt == 1 {
				return nil, errors.New("transient")
			}
			progress(.9)
			return map[string]int{"done": 1}, nil
		})
		j, _, err := s.Enqueue(ctx, EnqueueInput{Kind: "work"})
		check(err)
		ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
		done := make(chan struct{})
		go func() { r.Run(ctx); close(done) }()
		defer func() { cancel(); <-done }()
		for {
			v, err := s.Get(ctx, j.ID)
			check(err)
			if v.Status == "succeeded" {
				if v.Attempt != 2 || v.Progress != 1 || len(v.Result) == 0 {
					t.Fatal(v)
				}
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
	})
}

// One page for each discovered item; this fixture deliberately knows nothing
// about decoding. Format-specific decoders have their own media/source tests.
type allFormats struct {
	items   []media.DiscoveredItem
	release chan struct{}
}

func (f allFormats) Discover(context.Context, *os.Root) ([]media.DiscoveredItem, error) {
	return f.items, nil
}
func (f allFormats) Open(_ *os.Root, key string, format media.Format) (media.MediaSource, error) {
	if key == "private/book.zip" {
		<-f.release
	}
	return fixedPage{format}, nil
}

type fixedPage struct{ format media.Format }

func (f fixedPage) Format() media.Format { return f.format }
func (fixedPage) Close() error           { return nil }
func (fixedPage) SourceSHA256(context.Context) ([32]byte, error) {
	return sha256.Sum256([]byte("test")), nil
}
func (fixedPage) ListPages(context.Context) ([]media.PageInfo, error) {
	return []media.PageInfo{{PageNo: 1, MemberKey: "p", Width: 1, Height: 1, MediaType: "image/png"}}, nil
}
func (fixedPage) OpenPage(context.Context, string) (io.ReadCloser, string, int64, error) {
	return nil, "", 0, errors.New("unused")
}
func TestRunnerHeartbeatAndScan(t *testing.T) {
	pool := jobstest.Pool(t)
	s := NewStore(pool, nil)
	r := NewRunner(s, 2)
	r.beat = 150 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var lib uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO qi.libraries(name) VALUES('all formats') RETURNING id`).Scan(&lib); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	f := allFormats{release: make(chan struct{})}
	if err := os.Mkdir(filepath.Join(root, "private"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, format := range []media.Format{media.FormatZIP, media.FormatFolder, media.FormatRAR, media.FormatSevenZip, media.FormatTAR, media.FormatPDF} {
		key := string(format)
		if format == media.FormatZIP {
			key = "private/book.zip"
		}
		if err := os.WriteFile(filepath.Join(root, key), []byte("test"), 0600); err != nil {
			t.Fatal(err)
		}
		st, err := os.Stat(filepath.Join(root, key))
		if err != nil {
			t.Fatal(err)
		}
		f.items = append(f.items, media.DiscoveredItem{RelPath: key, Title: key, Format: format, SizeBytes: st.Size(), ModTimeUnixNS: st.ModTime().UnixNano()})
	}
	scanner := catalog.NewScanner(pool, f, root)
	scanner.Concurrency = 1
	r.RegisterLibraryScan(scanner)
	start := make(chan struct{})
	r.Register("block", func(ctx context.Context, _ Job, progress func(float64)) (any, error) {
		close(start)
		progress(.25)
		<-ctx.Done()
		return nil, ctx.Err()
	})
	block, _, err := s.Enqueue(ctx, EnqueueInput{Kind: "block"})
	if err != nil {
		t.Fatal(err)
	}
	scan, _, err := s.Enqueue(ctx, EnqueueInput{Kind: KindLibraryScan, LibraryID: &lib})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { r.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	var release sync.Once
	unblock := func() { release.Do(func() { close(f.release) }) }
	defer unblock()
	select {
	case <-start:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	poll := func(id uuid.UUID, f func(Job) bool) Job {
		t.Helper()
		for {
			v, err := s.Get(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			if f(v) {
				return v
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	live := poll(scan.ID, func(v Job) bool { return v.EventSeq >= 2 })
	var snapshot map[string]any
	if err := json.Unmarshal(live.Result, &snapshot); err != nil {
		t.Fatal(err)
	}
	if live.Status != "running" || len(snapshot) != 8 || snapshot["current"] != "book.zip" {
		t.Fatal(live, snapshot)
	}
	for key, n := range map[string]float64{"done": 0, "total": 6, "discovered": 6, "created": 0, "updated": 0, "skipped": 0, "failed": 0} {
		if snapshot[key] != n {
			t.Fatal(snapshot)
		}
	}
	evs, err := s.ListEventsAfter(ctx, scan.ID, 0, 2)
	if err != nil || len(evs) != 2 {
		t.Fatal(evs, err)
	}
	for i, e := range evs {
		var v map[string]any
		if err := json.Unmarshal(e.Payload, &v); err != nil {
			t.Fatal(err)
		}
		if v["done"] != float64(0) || v["total"] != float64(6) || v["rel_path"] != []string{"", "private/book.zip"}[i] {
			t.Fatal(v)
		}
	}
	unblock()
	poll(block.ID, func(v Job) bool { return v.Progress == .25 })
	if err := s.Cancel(ctx, block.ID); err != nil {
		t.Fatal(err)
	}
	if j := poll(block.ID, func(v Job) bool { return v.Status == "cancelled" }); j.ErrorCode != nil {
		t.Fatalf("cancelled job has error code %q", *j.ErrorCode)
	}
	v := poll(scan.ID, func(j Job) bool { return j.FinishedAt != nil })
	var rep catalog.ScanReport
	if err := json.Unmarshal(v.Result, &rep); err != nil {
		t.Fatal(err)
	}
	if v.Status != "succeeded" || rep.Created != 6 || rep.Failed != 0 {
		t.Fatal(v, rep)
	}
	events, err := s.ListEventsAfter(ctx, scan.ID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) < 2 || events[0].EventType != "scan.progress" || events[len(events)-1].EventType != "scan.completed" {
		t.Fatal(events)
	}
	var final map[string]any
	if err := json.Unmarshal(events[len(events)-2].Payload, &final); err != nil {
		t.Fatal(err)
	}
	if final["done"] != float64(6) || final["created"] != float64(6) {
		t.Fatal(final)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM qi.archive_revisions WHERE source_fingerprint->>'prefix_sha1'=$1`, fmt.Sprintf("%x", sha1.Sum([]byte("test")))).Scan(&n); err != nil || n != 5 {
		t.Fatal(n, err)
	}
}
