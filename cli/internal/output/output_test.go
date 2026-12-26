package output

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestPrinterWriteJSONIsCompactAndDeterministic(t *testing.T) {
	var out, errBuf bytes.Buffer
	p := NewPrinter(&out, &errBuf)

	payload := map[string]any{
		"ok":       true,
		"items":    []string{},
		"count":    0,
		"has_more": false,
	}
	if err := p.WriteJSON(payload); err != nil {
		t.Fatalf("WriteJSON: %v", err)
	}
	got := out.String()
	if strings.Count(got, "\n") != 1 {
		t.Fatalf("expected single-line compact JSON, got %q", got)
	}
	want := `{"count":0,"has_more":false,"items":[],"ok":true}` + "\n"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestPrinterWriteErrorRFC7807(t *testing.T) {
	var out, errBuf bytes.Buffer
	p := NewPrinter(&out, &errBuf)

	retryAfter := 15
	err := p.WriteError(ErrorDetail{
		Code:              "RATE_LIMITED",
		Message:           "too many requests",
		Hint:              "retry after backoff",
		Retryable:         true,
		RetryAfterSeconds: &retryAfter,
		Guidance:          "Wait before retrying.",
		NextActions: []NextAction{
			{Command: "ello doctor --ping", Description: "Check server health"},
		},
	})
	if err != nil {
		t.Fatalf("WriteError: %v", err)
	}
	if out.Len() != 0 {
		t.Fatalf("expected empty stdout, got %q", out.String())
	}
	var env ErrorEnvelope
	if err := json.Unmarshal(errBuf.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal RFC 7807 envelope: %v (%q)", err, errBuf.String())
	}
	if env.OK {
		t.Fatal("expected ok=false")
	}
	if env.Error.Type != "urn:ello:error:rate_limited" {
		t.Fatalf("unexpected type: %q", env.Error.Type)
	}
	if env.Error.Code != "RATE_LIMITED" || !env.Error.Retryable {
		t.Fatalf("unexpected error detail: %+v", env.Error)
	}
	if env.Error.RetryAfterSeconds == nil || *env.Error.RetryAfterSeconds != 15 {
		t.Fatalf("expected retry_after_seconds=15, got %v", env.Error.RetryAfterSeconds)
	}
	if len(env.Error.NextActions) != 1 || env.Error.NextActions[0].Command != "ello doctor --ping" {
		t.Fatalf("unexpected next_actions: %+v", env.Error.NextActions)
	}
}

func TestParseFieldsValidation(t *testing.T) {
	valid, err := ParseFields("id, owner.name, id, status")
	if err != nil {
		t.Fatalf("ParseFields valid: %v", err)
	}
	if len(valid) != 3 || valid[0] != "id" || valid[1] != "owner.name" || valid[2] != "status" {
		t.Fatalf("unexpected parsed fields: %v", valid)
	}

	for _, bad := range []string{"id,", ".id", "id.", "a..b", "id?x=1", "id#frag", "id%2e", "id\x00"} {
		if _, err := ParseFields(bad); err == nil {
			t.Fatalf("expected ParseFields to reject %q", bad)
		}
	}
}

func TestProjectFieldsListAndSingleObject(t *testing.T) {
	listPayload := map[string]any{
		"ok":       true,
		"has_more": false,
		"items": []map[string]any{
			{"id": "wi_1", "title": "first", "owner": map[string]any{"name": "dev", "id": "bot_1"}, "extra": "drop"},
		},
	}
	proj, err := ProjectFields(listPayload, []string{"id", "owner.name"})
	if err != nil {
		t.Fatalf("ProjectFields list: %v", err)
	}
	raw, _ := json.Marshal(proj)
	text := string(raw)
	if !strings.Contains(text, `"owner":{"name":"dev"}`) || strings.Contains(text, `"extra"`) || !strings.Contains(text, `"has_more":false`) {
		t.Fatalf("unexpected projected list: %s", text)
	}

	single := map[string]any{
		"ok":  true,
		"bot": map[string]any{"id": "bot_1", "name": "dev"},
		"run": "run_1",
	}
	projSingle, err := ProjectFields(single, []string{"bot.name"})
	if err != nil {
		t.Fatalf("ProjectFields single: %v", err)
	}
	rawSingle, _ := json.Marshal(projSingle)
	if string(rawSingle) != `{"bot":{"name":"dev"},"ok":true}` {
		t.Fatalf("unexpected projected single: %s", rawSingle)
	}

	// Regression: mixing element fields with top-level envelope keys (e.g.
	// `memory list --fields name,bot_id` and `items list --fields id,ok`) MUST
	// keep and project the collection instead of dropping `items`.
	memPayload := map[string]any{
		"ok":     true,
		"bot_id": "bot_1",
		"scope":  "bot",
		"items": []map[string]any{
			{"name": "architecture", "bot_id": "bot_1", "revision": "r1", "size_bytes": 42},
		},
	}
	projMem, err := ProjectFields(memPayload, []string{"name", "bot_id"})
	if err != nil {
		t.Fatalf("ProjectFields memory list: %v", err)
	}
	rawMem, _ := json.Marshal(projMem)
	memText := string(rawMem)
	if !strings.Contains(memText, `"items":[{"bot_id":"bot_1","name":"architecture"}]`) || !strings.Contains(memText, `"bot_id":"bot_1"`) || strings.Contains(memText, `"size_bytes"`) {
		t.Fatalf("unexpected memory list projection: %s", memText)
	}

	projItemsOK, err := ProjectFields(listPayload, []string{"id", "ok"})
	if err != nil {
		t.Fatalf("ProjectFields items id,ok: %v", err)
	}
	rawItemsOK, _ := json.Marshal(projItemsOK)
	itemsOKText := string(rawItemsOK)
	if !strings.Contains(itemsOKText, `"items":[{"id":"wi_1"}]`) || !strings.Contains(itemsOKText, `"ok":true`) || strings.Contains(itemsOKText, `"extra"`) {
		t.Fatalf("unexpected items id,ok projection: %s", itemsOKText)
	}

	// Pure top-level envelope metadata projection omits items when no element field is requested.
	metaList := map[string]any{
		"ok":       true,
		"has_more": false,
		"total":    5,
		"items":    []map[string]any{{"id": "wi_1"}},
	}
	projMeta, err := ProjectFields(metaList, []string{"has_more", "total"})
	if err != nil {
		t.Fatalf("ProjectFields pure metadata: %v", err)
	}
	rawMeta, _ := json.Marshal(projMeta)
	if string(rawMeta) != `{"has_more":false,"ok":true,"total":5}` {
		t.Fatalf("unexpected pure metadata projection: %s", rawMeta)
	}
}

func TestTruncateToBudgetCollectionAndText(t *testing.T) {
	// 1. Oversized collection truncates cleanly on item boundaries <= 16 KiB.
	items := make([]map[string]any, 0, 200)
	for i := range 200 {
		items = append(items, map[string]any{
			"id":          "wi_item",
			"index":       i,
			"description": strings.Repeat("abcdefghij", 20),
		})
	}
	listResp := map[string]any{
		"ok":       true,
		"items":    items,
		"has_more": false,
	}
	truncated, err := TruncateToBudget(listResp, TruncateOptions{
		MaxBytes:    MaxOutputBytes,
		NextCommand: "ello items list --limit 20 --cursor next_tok",
	})
	if err != nil {
		t.Fatalf("TruncateToBudget list: %v", err)
	}
	raw, _ := json.Marshal(truncated)
	if len(raw) > MaxOutputBytes {
		t.Fatalf("truncated list exceeded 16 KiB: %d bytes", len(raw))
	}
	m := truncated.(map[string]any)
	if m["truncated"] != true {
		t.Fatalf("expected truncated=true, got %v", m["truncated"])
	}
	if returned, _ := m["returned_items"].(int); returned <= 0 || returned >= 200 {
		t.Fatalf("expected 0 < returned_items < 200, got %v", m["returned_items"])
	}
	if m["next_command"] != "ello items list --limit 20 --cursor next_tok" {
		t.Fatalf("missing next_command: %v", m["next_command"])
	}

	// 2. Oversized UTF-8 log output truncates safely without breaking runes.
	logPayload := map[string]any{
		"ok":          true,
		"terminal_id": "term_1",
		"output":      strings.Repeat("中文日志行-0123456789\n", 1500),
	}
	truncLog, err := TruncateToBudget(logPayload, TruncateOptions{
		MaxBytes:    MaxOutputBytes,
		NextCursor:  "120",
		NextCommand: "ello terminal read term_1 --lines 80 --cursor 120",
	})
	if err != nil {
		t.Fatalf("TruncateToBudget log: %v", err)
	}
	rawLog, _ := json.Marshal(truncLog)
	if len(rawLog) > MaxOutputBytes {
		t.Fatalf("truncated log exceeded 16 KiB: %d bytes", len(rawLog))
	}
	lm := truncLog.(map[string]any)
	if lm["truncated"] != true || lm["next_cursor"] != "120" {
		t.Fatalf("unexpected truncated log metadata: %v", lm)
	}
}
