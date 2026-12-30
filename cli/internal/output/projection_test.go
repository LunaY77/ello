package output

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestProjectFieldsPreservesWholeContainerArraysAndObjects(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		payload map[string]any
		fields  []string
		want    string
	}{
		{
			name: "explicit items container preserves full elements without hollowing",
			payload: map[string]any{
				"ok": true,
				"items": []map[string]any{
					{"id": "bot_1", "name": "alpha", "role": "dev"},
					{"id": "bot_2", "name": "beta", "role": "qa"},
				},
				"count":    2,
				"has_more": false,
				"extra":    "drop-me",
			},
			fields: []string{"items", "count", "has_more"},
			want:   `{"count":2,"has_more":false,"items":[{"id":"bot_1","name":"alpha","role":"dev"},{"id":"bot_2","name":"beta","role":"qa"}],"ok":true}`,
		},
		{
			name: "arbitrary array container key bots preserved in full",
			payload: map[string]any{
				"ok": true,
				"bots": []map[string]any{
					{"id": "bot_1", "name": "developer", "harness": "agy"},
				},
				"total": 1,
				"debug": "omit",
			},
			fields: []string{"bots", "total"},
			want:   `{"bots":[{"harness":"agy","id":"bot_1","name":"developer"}],"ok":true,"total":1}`,
		},
		{
			name: "arbitrary array container keys sessions runs events files preserved in full",
			payload: map[string]any{
				"ok":       true,
				"sessions": []map[string]any{{"id": "sess_1", "title": "Main"}},
				"runs":     []map[string]any{{"id": "run_1", "status": "completed"}},
				"events":   []map[string]any{{"seq": 1, "event": "run.state"}},
				"files":    []map[string]any{{"path": "a.go", "size": 10}},
				"unused":   true,
			},
			fields: []string{"sessions", "runs", "events", "files"},
			want:   `{"events":[{"event":"run.state","seq":1}],"files":[{"path":"a.go","size":10}],"ok":true,"runs":[{"id":"run_1","status":"completed"}],"sessions":[{"id":"sess_1","title":"Main"}]}`,
		},
		{
			name: "explicit object container preserves all nested keys",
			payload: map[string]any{
				"ok": true,
				"bot": map[string]any{
					"id":   "bot_1",
					"name": "lead",
					"meta": map[string]any{"tier": 1},
				},
				"extra": "drop",
			},
			fields: []string{"bot"},
			want:   `{"bot":{"id":"bot_1","meta":{"tier":1},"name":"lead"},"ok":true}`,
		},
		{
			name: "empty array container stays empty JSON array",
			payload: map[string]any{
				"ok":       true,
				"items":    []map[string]any{},
				"count":    0,
				"has_more": false,
			},
			fields: []string{"items", "count"},
			want:   `{"count":0,"items":[],"ok":true}`,
		},
		{
			name: "combining bare container with subpath preserves full container without hollowing",
			payload: map[string]any{
				"ok":    true,
				"items": []map[string]any{{"id": "b1", "name": "dev"}},
				"count": 1,
			},
			fields: []string{"items", "items.id", "count"},
			want:   `{"count":1,"items":[{"id":"b1","name":"dev"}],"ok":true}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := ProjectFields(tc.payload, tc.fields)
			if err != nil {
				t.Fatalf("ProjectFields: %v", err)
			}
			raw, err := json.Marshal(got)
			if err != nil {
				t.Fatalf("json.Marshal: %v", err)
			}
			if string(raw) != tc.want {
				t.Fatalf("got  %s\nwant %s", string(raw), tc.want)
			}
		})
	}
}

func TestProjectFieldsDotPathTrimmingAndNestedArrays(t *testing.T) {
	t.Parallel()

	payload := map[string]any{
		"ok": true,
		"items": []map[string]any{
			{
				"id":    "bot_1",
				"name":  "developer",
				"role":  "engineer",
				"owner": map[string]any{"name": "alice", "email": "alice@example.com"},
				"tags": []map[string]any{
					{"id": "t1", "name": "go", "color": "blue"},
					{"id": "t2", "name": "cli", "color": "green"},
				},
			},
			{
				"id":    "bot_2",
				"name":  "reviewer",
				"role":  "auditor",
				"owner": map[string]any{"name": "bob", "email": "bob@example.com"},
				"tags":  []map[string]any{},
			},
		},
		"count":    2,
		"has_more": false,
	}

	// 1. Container-prefixed dot-paths trim only requested subfields across elements.
	got, err := ProjectFields(payload, []string{"items.id", "items.name", "items.owner.name", "count"})
	if err != nil {
		t.Fatalf("ProjectFields dot paths: %v", err)
	}
	raw, _ := json.Marshal(got)
	want := `{"count":2,"items":[{"id":"bot_1","name":"developer","owner":{"name":"alice"}},{"id":"bot_2","name":"reviewer","owner":{"name":"bob"}}],"ok":true}`
	if string(raw) != want {
		t.Fatalf("dot paths mismatch:\ngot  %s\nwant %s", string(raw), want)
	}

	// 2. Multi-level nested arrays (items.tags.name) project cleanly across both array levels.
	nested, err := ProjectFields(payload, []string{"items.id", "items.tags.name"})
	if err != nil {
		t.Fatalf("ProjectFields nested arrays: %v", err)
	}
	rawNested, _ := json.Marshal(nested)
	wantNested := `{"items":[{"id":"bot_1","tags":[{"name":"go"},{"name":"cli"}]},{"id":"bot_2","tags":[]}],"ok":true}`
	if string(rawNested) != wantNested {
		t.Fatalf("nested array dot paths mismatch:\ngot  %s\nwant %s", string(rawNested), wantNested)
	}

	// 3. Bare leaf fields on non-"items" primary collection key (e.g. "bots") preserve backward-compatible projection.
	botsPayload := map[string]any{
		"ok":       true,
		"has_more": true,
		"bots": []map[string]any{
			{"id": "bot_1", "name": "dev", "secret": "drop"},
			{"id": "bot_2", "name": "qa", "secret": "drop"},
		},
	}
	bareBots, err := ProjectFields(botsPayload, []string{"id", "name"})
	if err != nil {
		t.Fatalf("ProjectFields bare leaf on bots: %v", err)
	}
	rawBare, _ := json.Marshal(bareBots)
	if !strings.Contains(string(rawBare), `"bots":[{"id":"bot_1","name":"dev"},{"id":"bot_2","name":"qa"}]`) || !strings.Contains(string(rawBare), `"has_more":true`) || strings.Contains(string(rawBare), `"secret"`) {
		t.Fatalf("unexpected bare bots projection: %s", string(rawBare))
	}

	// 4. Empty array with container dot-path returns empty array.
	emptyPayload := map[string]any{
		"ok":    true,
		"items": []map[string]any{},
		"count": 0,
	}
	emptyProj, err := ProjectFields(emptyPayload, []string{"items.id", "count"})
	if err != nil {
		t.Fatalf("ProjectFields empty array dot path: %v", err)
	}
	rawEmpty, _ := json.Marshal(emptyProj)
	if string(rawEmpty) != `{"count":0,"items":[],"ok":true}` {
		t.Fatalf("unexpected empty array dot path projection: %s", string(rawEmpty))
	}

	// 5. Custom unknown collection key with object elements supports both container and dot-path projection.
	customPayload := map[string]any{
		"ok":      true,
		"records": []map[string]any{{"id": "r1", "label": "one", "extra": "x"}},
		"total":   1,
	}
	customDot, err := ProjectFields(customPayload, []string{"records.id", "total"})
	if err != nil {
		t.Fatalf("ProjectFields custom array dot path: %v", err)
	}
	rawCustom, _ := json.Marshal(customDot)
	if string(rawCustom) != `{"ok":true,"records":[{"id":"r1"}],"total":1}` {
		t.Fatalf("unexpected custom dot path projection: %s", string(rawCustom))
	}
}
