package worker

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"testing"

	"nitold/internal/media"
)

func TestStreamOnlyPageIsRejectedAtIPCHeader(t *testing.T) {
	if media.MaxPageBytes != 64<<20 || media.MaxSourcePageBytes <= media.MaxPageBytes {
		t.Fatal("render/source budget split changed")
	}
	meta, err := json.Marshal(header{Bytes: media.MaxPageBytes + 1})
	if err != nil {
		t.Fatal(err)
	}
	frame := binary.BigEndian.AppendUint32(nil, uint32(len(meta)))
	_, payload, err := receive(bytes.NewReader(append(frame, meta...)))
	if err == nil || payload != nil {
		t.Fatal("oversized payload allocated or accepted")
	}
}
