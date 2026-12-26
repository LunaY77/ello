package app

import (
	"encoding/json"
	"testing"
)

func TestDecodePatchPayloadPreservesNativeJSONTypesAndDropsNull(t *testing.T) {
	raw := `{"title":"Deploy","enabled":true,"count":42,"big_id":9007199254740993,"ratio":3.5,"tags":["a","b"],"meta":{"nested":true,"n":7},"cleared":null}`
	got := decodePatchPayload(&raw)

	if s, ok := got["title"].(string); !ok || s != "Deploy" {
		t.Fatalf("title = %#v (%T), want string \"Deploy\"", got["title"], got["title"])
	}
	if b, ok := got["enabled"].(bool); !ok || !b {
		t.Fatalf("enabled = %#v (%T), want bool true", got["enabled"], got["enabled"])
	}
	if n, ok := got["count"].(int64); !ok || n != 42 {
		t.Fatalf("count = %#v (%T), want int64 42", got["count"], got["count"])
	}
	if big, ok := got["big_id"].(int64); !ok || big != 9007199254740993 {
		t.Fatalf("big_id = %#v (%T), want exact int64 9007199254740993", got["big_id"], got["big_id"])
	}
	if f, ok := got["ratio"].(float64); !ok || f != 3.5 {
		t.Fatalf("ratio = %#v (%T), want float64 3.5", got["ratio"], got["ratio"])
	}
	tags, ok := got["tags"].([]any)
	if !ok || len(tags) != 2 || tags[0] != "a" || tags[1] != "b" {
		t.Fatalf("tags = %#v (%T), want []any{\"a\",\"b\"}", got["tags"], got["tags"])
	}
	meta, ok := got["meta"].(map[string]any)
	if !ok || meta["nested"] != true {
		t.Fatalf("meta = %#v (%T), want nested object with bool true", got["meta"], got["meta"])
	}
	if n, ok := meta["n"].(int64); !ok || n != 7 {
		t.Fatalf("meta.n = %#v (%T), want int64 7", meta["n"], meta["n"])
	}
	if _, exists := got["cleared"]; exists {
		t.Fatalf("expected null key 'cleared' to be dropped, got %#v", got["cleared"])
	}

	// Verify round-trip through SecretRedactorAdapter.RedactMap preserves JSON wire types.
	redactor := NewSecretRedactorAdapter("secret-token-value")
	scrubbed := redactor.RedactMap(got)
	wire, err := json.Marshal(scrubbed)
	if err != nil {
		t.Fatalf("marshal scrubbed payload: %v", err)
	}
	var roundTrip map[string]any
	if err := json.Unmarshal(wire, &roundTrip); err != nil {
		t.Fatalf("unmarshal round-trip payload: %v (%s)", err, string(wire))
	}
	if _, ok := roundTrip["enabled"].(bool); !ok {
		t.Fatalf("round-trip enabled lost bool type: %#v (%s)", roundTrip["enabled"], string(wire))
	}
	if _, ok := roundTrip["count"].(float64); !ok {
		t.Fatalf("round-trip count lost numeric type: %#v (%s)", roundTrip["count"], string(wire))
	}
	if _, ok := roundTrip["meta"].(map[string]any); !ok {
		t.Fatalf("round-trip meta lost object type: %#v (%s)", roundTrip["meta"], string(wire))
	}
	if gotMeta, _ := roundTrip["meta"].(map[string]any); gotMeta != nil {
		if _, ok := gotMeta["n"].(float64); !ok {
			t.Fatalf("round-trip meta.n lost numeric type: %#v (%s)", gotMeta["n"], string(wire))
		}
	}

	// Nil, empty, empty object, and malformed JSON all return a safe empty non-nil map.
	for _, input := range []*string{nil, strPtr(""), strPtr("  "), strPtr("{}"), strPtr("null"), strPtr("{bad")} {
		res := decodePatchPayload(input)
		if res == nil || len(res) != 0 {
			t.Fatalf("decodePatchPayload(%v) = %#v, want empty non-nil map", input, res)
		}
	}
}

func strPtr(s string) *string { return &s }
