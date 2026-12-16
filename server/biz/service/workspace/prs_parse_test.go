package workspace

import (
	"encoding/json"
	"testing"
)

func TestParseGHMergeable(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{name: "empty", raw: "", want: "unknown"},
		{name: "whitespace", raw: "   ", want: "unknown"},
		{name: "json_null", raw: "null", want: "unknown"},
		{name: "padded_json_null", raw: "  null  ", want: "unknown"},
		{name: "bool_true", raw: "true", want: "mergeable"},
		{name: "bool_false", raw: "false", want: "conflicted"},
		{name: "padded_bool_false", raw: " false ", want: "conflicted"},
		{name: "enum_mergeable", raw: `"MERGEABLE"`, want: "mergeable"},
		{name: "enum_conflicting", raw: `"CONFLICTING"`, want: "conflicted"},
		{name: "enum_dirty_lowercase", raw: `" dirty "`, want: "conflicted"},
		{name: "enum_unknown", raw: `"UNKNOWN"`, want: "unknown"},
		{name: "number_ignored", raw: "123", want: "unknown"},
		{name: "object_ignored", raw: `{"state":"MERGEABLE"}`, want: "unknown"},
		{name: "invalid_t_token", raw: "trueish", want: "unknown"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := parseGHMergeable(json.RawMessage(tc.raw)); got != tc.want {
				t.Fatalf("parseGHMergeable(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

func TestParseGHUnresolvedThreads(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want int32
	}{
		{name: "empty", raw: "", want: 0},
		{name: "json_null", raw: "null", want: 0},
		{name: "padded_json_null", raw: "  null  ", want: 0},
		{name: "node_array", raw: `[{"isResolved": false}, {"isResolved": true}, {"isResolved": false}]`, want: 2},
		{name: "graphql_connection", raw: `{"nodes": [{"isResolved": false}, {"isResolved": true}]}`, want: 1},
		{name: "numeric_positive", raw: "3", want: 3},
		{name: "numeric_zero", raw: "0", want: 0},
		{name: "numeric_negative", raw: "-2", want: 0},
		{name: "string_ignored", raw: `"2"`, want: 0},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := parseGHUnresolvedThreads(json.RawMessage(tc.raw)); got != tc.want {
				t.Fatalf("parseGHUnresolvedThreads(%q) = %d, want %d", tc.raw, got, tc.want)
			}
		})
	}
}

func TestParseGHPRListOutputNullMergeableAndReviewThreads(t *testing.T) {
	stdout := `[{
		"number": 99,
		"title": "wip: computing mergeability",
		"state": "OPEN",
		"isDraft": false,
		"url": "https://github.com/LunaY77/ello/pull/99",
		"headRefName": "feat/demo",
		"baseRefName": "dev",
		"updatedAt": "2026-12-16T00:00:00Z",
		"mergeable": null,
		"reviewThreads": null
	}]`

	res := parseGHPRListOutput(stdout)
	if !res.Available || len(res.Items) != 1 {
		t.Fatalf("unexpected result: %+v", res)
	}
	if res.Items[0].Mergeable != "unknown" {
		t.Fatalf("expected mergeable=unknown for JSON null, got %q", res.Items[0].Mergeable)
	}
	if res.Items[0].UnresolvedThreads != 0 {
		t.Fatalf("expected unresolved_threads=0 for JSON null, got %d", res.Items[0].UnresolvedThreads)
	}
}
