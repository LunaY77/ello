package prs

import (
	"context"
	"encoding/json"
	"os/exec"
	"testing"
	"time"

	wsmodel "github.com/LunaY77/ello/server/biz/model/public/workspace"
	wsgit "github.com/LunaY77/ello/server/biz/service/workspace/git"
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

func TestParseGHPRListOutputAndErrors(t *testing.T) {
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

	badJSON := parseGHPRListOutput("{not valid json")
	if badJSON.Available || badJSON.Reason == nil || *badJSON.Reason != "invalid_response" {
		t.Fatalf("expected invalid_response for malformed JSON, got %+v", badJSON)
	}

	notInstalled := classifyGHRunError(&exec.Error{Name: "gh", Err: exec.ErrNotFound})
	if notInstalled.Available || notInstalled.Reason == nil || *notInstalled.Reason != "gh_not_installed" {
		t.Fatalf("expected gh_not_installed, got %+v", notInstalled)
	}
}

type stubRepoCtxProvider struct {
	runner    *wsgit.Runner
	remoteURL string
	provider  string
	ghAccount *wsmodel.GitHubAccountBinding
}

func (s *stubRepoCtxProvider) GetWorktreeRepoContext(_ context.Context, _ string, _ *string) (string, string, string, *string, *string, error) {
	rem := s.remoteURL
	prov := s.provider
	return "/tmp/repo", "", "feat/ghe", &rem, &prov, nil
}

func (s *stubRepoCtxProvider) GetWorktreeGHAccount(_ context.Context, _ string) (*wsmodel.GitHubAccountBinding, error) {
	return s.ghAccount, nil
}

func (s *stubRepoCtxProvider) Git() *wsgit.Runner { return s.runner }

func TestPRServiceInjectsGHHostAndCompactsCacheOrder(t *testing.T) {
	var capturedHost string
	runner := wsgit.NewRunner(func(_ context.Context, _ []string, _ string, envExtra map[string]string, _ []byte, _ time.Duration) (wsgit.CommandResult, error) {
		capturedHost = envExtra["GH_HOST"]
		return wsgit.CommandResult{ReturnCode: 0, Stdout: []byte("[]")}, nil
	})
	svc := NewService(Config{
		Workspace: &stubRepoCtxProvider{
			runner:    runner,
			remoteURL: "https://git.corp.example.com/org/repo.git",
			provider:  "other",
			ghAccount: &wsmodel.GitHubAccountBinding{Host: "git.corp.example.com", User: "alice"},
		},
	})

	res, err := svc.ListPRs(context.Background(), "wt_1", nil, false)
	if err != nil || !res.Available {
		t.Fatalf("ListPRs GHE expected available=true, got %+v err=%v", res, err)
	}
	if capturedHost != "git.corp.example.com" {
		t.Fatalf("expected GH_HOST=git.corp.example.com, got %q", capturedHost)
	}

	svc.Invalidate("wt_1")
	svc.cacheMu.Lock()
	orderLen := len(svc.cacheOrder)
	cacheLen := len(svc.cache)
	svc.cacheMu.Unlock()
	if orderLen != 0 || cacheLen != 0 {
		t.Fatalf("expected empty cache and cacheOrder after Invalidate, got cache=%d order=%d", cacheLen, orderLen)
	}
}
