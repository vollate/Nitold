package jobs

import (
	"context"
	"testing"
	"time"

	"nitold/internal/jobs/jobstest"
)

func TestTrashPurgeSchedule(t *testing.T) {
	r := NewRunner(NewStore(jobstest.Pool(t), nil), 1)
	calls := make(chan struct{}, 2)
	fn := func(ctx context.Context) (int, error) {
		select {
		case calls <- struct{}{}:
		case <-ctx.Done():
		}
		return 0, nil
	}
	r.SetTrashPurge(0, fn)
	if r.trashPurge != nil || r.maintenanceInterval != time.Hour {
		t.Fatal("invalid defaults")
	}
	r.SetTrashPurge(time.Hour, fn)
	r.maintenanceInterval = 20 * time.Millisecond
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); r.Run(ctx) }()
	for range 2 {
		select {
		case <-calls:
		case <-ctx.Done():
			t.Fatal("missing purge callback")
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("runner did not stop")
	}
}
