package harness

import (
	"encoding/json"
	"math"
	"testing"
)

func TestParsePositiveJSONInt64OverflowSaturationAndValidation(t *testing.T) {
	cases := []struct {
		name string
		raws []json.RawMessage
		want int64
	}{
		{"exact MaxInt64", []json.RawMessage{json.RawMessage(`9223372036854775807`)}, math.MaxInt64},
		{"MaxInt64+1 saturates", []json.RawMessage{json.RawMessage(`9223372036854775808`)}, math.MaxInt64},
		{"1e20 saturates", []json.RawMessage{json.RawMessage(`1e20`)}, math.MaxInt64},
		{"negative ignored", []json.RawMessage{json.RawMessage(`-5`)}, 0},
		{"zero ignored", []json.RawMessage{json.RawMessage(`0`)}, 0},
		{"null falls back to second candidate", []json.RawMessage{json.RawMessage(`null`), json.RawMessage(`42`)}, 42},
		{"bool and string ignored", []json.RawMessage{json.RawMessage(`true`), json.RawMessage(`"99"`), json.RawMessage(`7`)}, 7},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := parsePositiveJSONInt64(tc.raws...); got != tc.want {
				t.Fatalf("parsePositiveJSONInt64(%s) = %d, want %d", tc.name, got, tc.want)
			}
		})
	}

	// Verify Claude stream usage extraction never produces negative token counts on huge JSON numbers.
	st := newClaudeStreamState(1_000_000)
	st.translateFrame(json.RawMessage(
		`{"type":"result","is_error":false,"result":"ok","usage":{"input_tokens":9223372036854775808,"output_tokens":1e20,"cache_read_input_tokens":-5}}`,
	), RunRequest{RunID: "run_huge"}, defaultRedactor(nil))
	if st.inputTokens != math.MaxInt64 {
		t.Fatalf("expected inputTokens saturated to MaxInt64, got %d", st.inputTokens)
	}
	if st.outputTokens != math.MaxInt64 {
		t.Fatalf("expected outputTokens saturated to MaxInt64, got %d", st.outputTokens)
	}
	if st.cacheReadTokens != 0 {
		t.Fatalf("expected negative cacheReadTokens ignored (0), got %d", st.cacheReadTokens)
	}
}
