package plugins

import (
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func validLog(raw Document) bool {
	if len(raw) > 2048 {
		return false
	}
	var msg struct {
		Level   string
		Message string
		Fields  map[string]any
	}
	if json.Unmarshal(raw, &msg) != nil || len(msg.Message) > 1024 || len(msg.Fields) > 32 {
		return false
	}
	switch msg.Level {
	case "info", "warn", "error":
	default:
		return false
	}
	for _, v := range msg.Fields {
		switch v.(type) {
		case string, float64, bool, nil:
		default:
			return false
		}
	}
	return true
}

// Reserve contiguous sequence numbers and publish bounded logs only on commit.
func recordLogs(ctx context.Context, tx pgx.Tx, job, run uuid.UUID, logs []Document) error {
	if len(logs) == 0 {
		return nil
	}
	_, e := tx.Exec(ctx, `with bump as (update qi.jobs set event_seq=event_seq+$2 where id=$1 returning event_seq) insert into qi.job_events(job_id,seq,event_type,payload) select $1,bump.event_seq-$2+x.i,'plugin.log',jsonb_build_object('run_id',$3::uuid,'log',x.v) from bump,jsonb_array_elements($4::jsonb) with ordinality x(v,i)`, job, len(logs), run, logs)
	return e
}
