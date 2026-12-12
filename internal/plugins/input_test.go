package plugins

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"nitold/internal/plugins/builtin"
)

func TestInvalidInputSchema(t *testing.T) {
	raw, src, _ := example(t)
	fields := make([]string, 33)
	for i := range fields {
		fields[i] = fmt.Sprintf(`"f%d":{"type":"string"}`, i)
	}
	for _, schema := range []string{
		`null`, `{}`, `{"type":"array","properties":{}}`, `{"type":"object","properties":null}`,
		`{"type":"object","properties":{},"$ref":"x"}`, `{"type":"object","properties":{},"extra":true}`,
		`{"type":"object","properties":{},"additionalProperties":true}`,
		`{"type":"object","properties":{},"required":["missing"]}`,
		`{"type":"object","properties":{"x":{"type":"string"}},"required":["x","x"]}`,
		`{"type":"object","properties":{"x":{"type":"object"}}}`,
		`{"type":"object","properties":{"x":{"type":"array"}}}`,
		`{"type":"object","properties":{"x":{"type":"string","$ref":"x"}}}`,
		`{"type":"object","properties":{"x":{"type":"string","default":"x"}}}`,
		`{"type":"object","properties":{"x":{"type":"integer","enum":[0.5]}}}`,
		`{"type":"object","properties":{"x":{"type":"boolean","enum":["true"]}}}`,
		`{"type":"object","properties":{"x":{"type":"number","enum":[1,1.0]}}}`,
		`{"type":"object","properties":{"x":{"type":"string","enum":[]}}}`,
		`{"type":"object","properties":{"x":{"type":"string","title":true}}}`,
		`{"type":"object","properties":{"x":{"type":"string","description":"` + strings.Repeat("a", 1025) + `"}}}`,
		`{"type":"object","properties":{` + strings.Join(fields, ",") + `}}`,
	} {
		bad := strings.Replace(string(raw), `{`, `{"inputSchema":`+schema+`,`, 1)
		if _, err := ValidateManifest([]byte(bad), src); err != ErrInvalid {
			t.Errorf("schema %s: got %v", schema, err)
		}
	}
}

func TestRunInput(t *testing.T) {
	raw, src, legacy := example(t)
	if err := validateRunInput(legacy, map[string]any{"custom": []any{true}}); err != nil {
		t.Fatal(err)
	}
	const schema = `{"type":"object","required":["mode","apply"],"properties":{
		"mode":{"type":"string","enum":["a","b"]},"apply":{"type":"boolean"},
		"count":{"type":"integer"},"ratio":{"type":"number","enum":[0.5,1]}}}`
	m, err := ValidateManifest([]byte(strings.Replace(string(raw), `{`, `{"inputSchema":`+schema+`,`, 1)), src)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		input string
		valid bool
	}{
		{`{"mode":"a","apply":false}`, true},
		{`{"mode":"b","apply":true,"count":2,"ratio":0.5}`, true},
		{`{}`, false}, {`{"mode":"a"}`, false}, {`{"mode":"c","apply":true}`, false},
		{`{"mode":"a","apply":"false"}`, false}, {`{"mode":"a","apply":null}`, false},
		{`{"mode":"a","apply":true,"count":1.5}`, false}, {`{"mode":"a","apply":true,"ratio":2}`, false},
		{`{"mode":"a","apply":true,"other":0}`, false}, {`{"mode":"a","apply":true,"ratio":[]}`, false},
	} {
		var input map[string]any
		if err := json.Unmarshal([]byte(tc.input), &input); err != nil {
			t.Fatal(err)
		}
		if err := validateRunInput(m, input); (err == nil) != tc.valid {
			t.Errorf("%s: %v", tc.input, err)
		}
	}
}

func TestBuiltinRunInput(t *testing.T) {
	for _, tc := range []struct {
		plugin, key string
		value       any
		valid       bool
	}{
		{"neo-ehentai", "url", "123/abc", true}, {"neo-ehentai", "galleryUrl", "123/abc", true},
		{"neo-ehentai", "galleryUrl", false, false}, {"neo-ehentai", "timestamp", "123", false},
		{"date-added", "timestamp", "2025-01-01", true}, {"date-added", "timestamp", 1700000000.0, true},
		{"date-added", "timestamp", int64(1700000000000), true}, {"date-added", "timestamp", true, false},
	} {
		b, err := builtin.Read(tc.plugin)
		if err != nil || validateRunInput(b.Parsed, nil) != nil {
			t.Fatal(tc.plugin, err)
		}
		if err := validateRunInput(b.Parsed, map[string]any{tc.key: tc.value}); (err == nil) != tc.valid {
			t.Errorf("%+v: %v", tc, err)
		}
	}
}
