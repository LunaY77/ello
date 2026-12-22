package harness_test

import (
	"encoding/json"
	"math"
	"testing"

	"github.com/LunaY77/ello/server/biz/service/harness/claude"
	"github.com/LunaY77/ello/server/biz/service/harness/core"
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
			if got := core.ParsePositiveJSONInt64(tc.raws...); got != tc.want {
				t.Fatalf("ParsePositiveJSONInt64(%s) = %d, want %d", tc.name, got, tc.want)
			}
		})
	}

	// Verify Claude stream usage extraction never produces negative token counts on huge JSON numbers.
	st := claude.NewStreamState(1_000_000)
	st.TranslateFrame(json.RawMessage(
		`{"type":"result","is_error":false,"result":"ok","usage":{"input_tokens":9223372036854775808,"output_tokens":1e20,"cache_read_input_tokens":-5}}`,
	), core.RunRequest{RunID: "run_huge"}, core.DefaultRedactor(nil))
	if st.InputTokens() != math.MaxInt64 {
		t.Fatalf("expected InputTokens saturated to MaxInt64, got %d", st.InputTokens())
	}
	if st.OutputTokens() != math.MaxInt64 {
		t.Fatalf("expected OutputTokens saturated to MaxInt64, got %d", st.OutputTokens())
	}
	if st.CacheReadTokens() != 0 {
		t.Fatalf("expected negative CacheReadTokens ignored (0), got %d", st.CacheReadTokens())
	}
}
