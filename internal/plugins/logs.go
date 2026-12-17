package plugins

import (
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"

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
	if json.Unmarshal(raw, &msg) != nil || len(msg.Message) > 1024 || len(msg.Fields) > 32 || strings.ContainsRune(msg.Message, 0) {
		return false
	}
	switch msg.Level {
	case "info", "warn", "error":
	default:
		return false
	}
	for key, v := range msg.Fields {
		if strings.ContainsRune(key, 0) {
			return false
		}
		switch v := v.(type) {
		case string:
			if strings.ContainsRune(v, 0) {
				return false
			}
		case float64, bool, nil:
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

var logKeySeparators = strings.NewReplacer("_", "", "-", "", ".", "", " ", "")

func sensitiveLogKey(key string) bool {
	key = logKeySeparators.Replace(strings.ToLower(key))
	return slices.ContainsFunc([]string{"cookie", "password", "passwd", "authorization", "secret", "credential", "token", "apikey", "sessionid", "ipbmemberid", "ipbpasshash", "igneous"}, func(part string) bool {
		return strings.Contains(key, part)
	})
}

// The broker never gives bound secrets to JS. Still, an upstream might echo
// them. Remove literal echoes (even if JS JSON-escaped them) and drop fields
// with credential-like names. This is not a sandbox for arbitrary log text;
// callers must still enforce run authorization on reads.
func (b *invocationBroker) safeLogs() []Document {
	values := slices.SortedFunc(maps.Keys(b.secretValues), func(a, b string) int {
		return cmp.Or(cmp.Compare(len(b), len(a)), strings.Compare(a, b))
	})
	pairs := make([]string, 0, 2*len(values))
	for _, value := range values {
		pairs = append(pairs, value, "[redacted]")
	}
	redact := strings.NewReplacer(pairs...).Replace
	out := make([]Document, 0, len(b.logs))
	for _, raw := range b.logs {
		var log struct {
			Level   string         `json:"level"`
			Message string         `json:"message"`
			Fields  map[string]any `json:"fields,omitempty"`
		}
		if json.Unmarshal(raw, &log) != nil {
			continue
		}
		log.Message = redact(log.Message)
		for key, value := range log.Fields {
			if redact(key) != key || sensitiveLogKey(key) {
				delete(log.Fields, key)
			} else if str, ok := value.(string); ok {
				log.Fields[key] = redact(str)
			} else if number, ok := value.(float64); ok && redact(strconv.FormatFloat(number, 'f', -1, 64)) != strconv.FormatFloat(number, 'f', -1, 64) {
				log.Fields[key] = "[redacted]"
			}
		}
		data, e := json.Marshal(log)
		if e == nil && validLog(data) {
			out = append(out, data)
		}
	}
	return out
}
