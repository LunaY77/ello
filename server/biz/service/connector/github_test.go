package connector_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/connector/core"
	"github.com/LunaY77/ello/server/biz/service/connector/github"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type stubCommandRunner struct {
	runFn func(ctx context.Context, argv []string, env []string, timeout time.Duration) (github.CommandResult, error)
}

func (r *stubCommandRunner) Run(ctx context.Context, argv []string, env []string, timeout time.Duration) (github.CommandResult, error) {
	return r.runFn(ctx, argv, env, timeout)
}

type roundTripFunc func(req *http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestGitHubGuardsAndSafeSubprocessEnv(t *testing.T) {
	t.Parallel()

	forbiddenHTTP := []struct {
		method string
		path   string
		force  bool
	}{
		{"PUT", "/repos/LunaY77/ello/pulls/42/merge", false},
		{"PUT", "/api/v3/repos/LunaY77/ello/pulls/42/merge", false},
		{"PUT", "/repos/LunaY77/ello/pulls/1/../42/%6d%65%72%67%65", false},
		{"DELETE", "/repos/LunaY77/ello", false},
		{"PUT", "/repos/LunaY77/ello/branches/main/protection", false},
		{"POST", "/repos/LunaY77/ello/actions/secrets/KEY", false},
		{"PATCH", "/repos/LunaY77/ello/git/refs/heads/main", false},
		{"PATCH", "/repos/LunaY77/ello/git/refs/heads/dev", false},
		{"PATCH", "/repos/LunaY77/ello/git/refs/heads/release/v1", false},
		{"PATCH", "/repos/LunaY77/ello/git/refs/heads/feat/ok", true},
		{"GET", "/repos/LunaY77/ello/pulls/1\\..\\merge", false},
	}
	for _, tc := range forbiddenHTTP {
		if err := github.AssertGitHubHTTPOperationAllowed(tc.method, tc.path, tc.force); !errors.Is(err, errno.AuthForbidden) {
			t.Errorf("AssertGitHubHTTPOperationAllowed(%s, %s, %v) = %v, want GitHubForbiddenOperation", tc.method, tc.path, tc.force, err)
		}
	}
	if err := github.AssertGitHubHTTPOperationAllowed("POST", "/repos/LunaY77/ello/issues/42/comments", false); err != nil {
		t.Errorf("low-risk comment POST should be allowed, got: %v", err)
	}

	forbiddenCLI := [][]string{
		{"gh", "pr", "merge", "42"},
		{"gh.exe", "-R", "LunaY77/ello", "pr", "merge", "42"},
		{"gh", "repo", "delete", "LunaY77/ello"},
		{"gh", "api", "-X", "PUT", "/repos/LunaY77/ello/pulls/42/merge"},
		{"git", "push", "origin", "main"},
		{"git", "-C", "/repo", "push", "--force", "origin", "HEAD:dev"},
		{"git", "push", "origin", "+refs/heads/release/1.0"},
	}
	for _, argv := range forbiddenCLI {
		if err := github.AssertGitHubCLIArgvAllowed(argv); !errors.Is(err, errno.AuthForbidden) {
			t.Errorf("AssertGitHubCLIArgvAllowed(%v) = %v, want GitHubForbiddenOperation", argv, err)
		}
	}
	if err := github.AssertGitHubCLIArgvAllowed([]string{"gh", "pr", "view", "42"}); err != nil {
		t.Errorf("gh pr view should be allowed, got: %v", err)
	}

	// Ref & host validation rejects injection and non-positive PR numbers.
	badRefs := []string{"", "owner/repo#0", "owner/repo#-1", "--flag/repo#1", "../repo#2", "bad host/a/b#3"}
	for _, bad := range badRefs {
		if _, err := github.ParseGitHubRef(bad, "github.com", "pr"); !errors.Is(err, errno.ValidationError) {
			t.Errorf("ParseGitHubRef(%q) err = %v, want GitHubValidationError", bad, err)
		}
	}
	parsed, err := github.ParseGitHubRef("LunaY77/ello#221", "github.com", "pr")
	if err != nil || parsed.Owner != "LunaY77" || parsed.Repo != "ello" || parsed.Number != 221 {
		t.Fatalf("ParseGitHubRef valid = (%+v, %v)", parsed, err)
	}

	// Safe subprocess env strips host secrets, Ello tokens, and GH_TOKEN.
	env := github.BuildSafeSubprocessEnv([]string{
		"PATH=/usr/bin",
		"ELLO_API_TOKEN=secret_ello",
		"OPENAI_API_KEY=sk-123456",
		"GH_TOKEN=ghp_leaked",
		"GITHUB_TOKEN=ghp_leaked2",
		"HOME=/tmp/home",
	}, true)
	joined := strings.Join(env, "\n")
	for _, forbidden := range []string{"ELLO_API_TOKEN", "OPENAI_API_KEY", "GH_TOKEN=", "GITHUB_TOKEN="} {
		if strings.Contains(joined, forbidden) {
			t.Fatalf("safe subprocess env leaked %q: %s", forbidden, joined)
		}
	}
	if !strings.Contains(joined, "GH_PROMPT_DISABLED=1") || !strings.Contains(joined, "PATH=/usr/bin") {
		t.Fatalf("safe subprocess env missing expected keys: %s", joined)
	}
}

func TestGitHubWebhookHMACDedupAndNormalization(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	vault, _ := core.NewAESGCMVault(db, []byte("webhook-key"))
	store, _ := core.NewPluggableSecretStore(vault)
	ghSvc := github.NewGitHubService(db, nil, nil, nil)

	const secret = "whsec_test_github_987654"
	secretRef, err := store.Put(ctx, "con_gh_1:encrypt_key", secret)
	if err != nil {
		t.Fatalf("store.Put: %v", err)
	}
	cfgBytes, _ := json.Marshal(map[string]string{
		core.EncryptKeyRefField: secretRef, "host": "github.com",
		"owner_github_id": "gh_uid:1001",
	})

	var received []github.NormalizedEvent
	adapter, err := github.NewGitHubAdapter(core.RuntimeConfig{
		ConnectorID: "con_gh_1",
		Kind:        github.KindGitHub,
		Name:        "GitHub",
		Enabled:     true,
		ConfigJSON:  cfgBytes,
	}, store, ghSvc, func(_ context.Context, ev github.NormalizedEvent) error {
		received = append(received, ev)
		return nil
	})
	if err != nil {
		t.Fatalf("NewGitHubAdapter: %v", err)
	}

	body := []byte(`{"action":"closed","repository":{"full_name":"LunaY77/ello","html_url":"https://github.com/LunaY77/ello"},"sender":{"id":1001,"login":"LunaY77"},"pull_request":{"number":221,"title":"Connectors","body":"desc","html_url":"https://github.com/LunaY77/ello/pull/221","state":"closed","merged":true,"head":{"sha":"abc123"},"base":{"ref":"dev"}}}`)
	validSig := github.ComputeGitHubSignature256(secret, body)

	// Invalid / missing / uppercase-hex signature fails closed.
	if _, err := adapter.HandleWebhook(ctx, body, "pull_request", "deliv-1", "sha256=deadbeef", nil); !errors.Is(err, errno.AuthUnauthenticated) {
		t.Fatalf("bad signature err = %v, want GitHubWebhookSignatureInvalid", err)
	}
	if _, err := adapter.HandleWebhook(ctx, body, "pull_request", "deliv-1", "", nil); !errors.Is(err, errno.AuthUnauthenticated) {
		t.Fatalf("missing signature err = %v, want GitHubWebhookSignatureInvalid", err)
	}
	upperSig := "sha256=" + strings.ToUpper(strings.TrimPrefix(validSig, "sha256="))
	if _, err := adapter.HandleWebhook(ctx, body, "pull_request", "deliv-1", upperSig, nil); !errors.Is(err, errno.AuthUnauthenticated) {
		t.Fatalf("uppercase hex signature err = %v, want GitHubWebhookSignatureInvalid", err)
	}

	// Empty secret connector fails closed even with a signature computed over empty string.
	noSecretAdapter, err := github.NewGitHubAdapter(core.RuntimeConfig{
		ConnectorID: "con_gh_nosec",
		Kind:        github.KindGitHub,
		Name:        "NoSecret",
		Enabled:     true,
		ConfigJSON:  json.RawMessage(`{}`),
	}, store, ghSvc, nil)
	if err != nil {
		t.Fatalf("NewGitHubAdapter no secret: %v", err)
	}
	emptySig := github.ComputeGitHubSignature256("", body)
	if _, err := noSecretAdapter.HandleWebhook(ctx, body, "pull_request", "deliv-x", emptySig, nil); !errors.Is(err, errno.AuthUnauthenticated) {
		t.Fatalf("empty secret webhook err = %v, want GitHubWebhookSignatureInvalid", err)
	}

	// Valid delivery accepted once, then deduplicated on replay.
	res1, err := adapter.HandleWebhook(ctx, body, "pull_request", "deliv-1", validSig, nil)
	if err != nil || !res1.Accepted || res1.Duplicate || res1.EmittedCount != 1 {
		t.Fatalf("first webhook = (%+v, %v), want accepted, non-duplicate, 1 event", res1, err)
	}
	if len(received) != 1 || received[0].EventType != "github.pr_merged" || received[0].ActorLevel != github.GitHubActorOwner || !received[0].UntrustedBoundary {
		t.Fatalf("unexpected normalized event: %+v", received)
	}

	res2, err := adapter.HandleWebhook(ctx, body, "pull_request", "deliv-1", validSig, nil)
	if err != nil || !res2.Accepted || !res2.Duplicate || res2.EmittedCount != 0 {
		t.Fatalf("duplicate webhook = (%+v, %v), want duplicate=true, 0 events", res2, err)
	}
}

func TestGitHubServiceStatusETag304RateLimitAndWatchPR(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	botA := seedTestBot(t, db, "bot-owner", "native", "owner_only")
	botB := seedTestBot(t, db, "bot-other", "native", "owner_only")

	// Seed a work item to verify automatic work_item_links attachment.
	itemID := constants.MustNewPrefixedID(constants.PrefixWorkItem)
	now := db.NowISO()
	if err := db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		return nil, tx.WorkItem.WithContext(ctx).Create(&model.WorkItem{
			ID: itemID, OwnerBotID: botA.ID, Title: "Track PR",
			Status: "in_progress", Priority: "p1", Revision: 1, CreatedAt: now, UpdatedAt: now,
		})
	}); err != nil {
		t.Fatalf("seed work_item: %v", err)
	}

	var loggedIn atomic.Bool
	loggedIn.Store(true)
	runner := &stubCommandRunner{
		runFn: func(_ context.Context, argv []string, _ []string, _ time.Duration) (github.CommandResult, error) {
			if len(argv) >= 3 && argv[1] == "auth" && argv[2] == "status" {
				if !loggedIn.Load() {
					return github.CommandResult{ExitCode: 1, Stderr: "You are not logged into any GitHub hosts."}, nil
				}
				return github.CommandResult{
					ExitCode: 0,
					Stdout:   "github.com\n  ✓ Logged in to github.com account LunaY77 (keyring)\n  - Active account: true\n  - Token scopes: 'repo', 'read:org'\n",
				}, nil
			}
			if len(argv) >= 3 && argv[1] == "auth" && argv[2] == "token" {
				if !loggedIn.Load() {
					return github.CommandResult{ExitCode: 1}, nil
				}
				return github.CommandResult{ExitCode: 0, Stdout: "gho_test_token_123\n"}, nil
			}
			return github.CommandResult{ExitCode: 1}, nil
		},
	}

	var rateLimitMode atomic.Bool
	httpClient := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if rateLimitMode.Load() {
				h := http.Header{"Retry-After": []string{"30"}, "X-RateLimit-Remaining": []string{"0"}}
				return &http.Response{StatusCode: 429, Header: h, Body: io.NopCloser(bytes.NewBufferString(`{"message":"rate limited"}`))}, nil
			}
			switch req.URL.Path {
			case "/rate_limit":
				return jsonHTTPResp(200, `{"resources":{"core":{"limit":5000,"remaining":4990,"used":10,"reset":1900000000}}}`), nil
			case "/repos/LunaY77/ello/pulls/221":
				if req.Header.Get("If-None-Match") == `"etag-pr-221"` {
					return &http.Response{StatusCode: 304, Header: http.Header{"ETag": []string{`"etag-pr-221"`}}, Body: io.NopCloser(bytes.NewReader(nil))}, nil
				}
				resp := jsonHTTPResp(200, `{"number":221,"title":"Connector CP","html_url":"https://github.com/LunaY77/ello/pull/221","state":"open","mergeable":true,"head":{"sha":"sha999"},"base":{"ref":"dev"}}`)
				resp.Header.Set("ETag", `"etag-pr-221"`)
				resp.Header.Set("X-RateLimit-Limit", "5000")
				resp.Header.Set("X-RateLimit-Remaining", "4989")
				return resp, nil
			case "/repos/LunaY77/ello/commits/sha999/check-runs":
				if req.Header.Get("If-None-Match") == `"etag-checks-221"` {
					return &http.Response{StatusCode: 304, Header: http.Header{"ETag": []string{`"etag-checks-221"`}}, Body: io.NopCloser(bytes.NewReader(nil))}, nil
				}
				resp := jsonHTTPResp(200, `{"check_runs":[{"status":"completed","conclusion":"success"}]}`)
				resp.Header.Set("ETag", `"etag-checks-221"`)
				resp.Header.Set("X-RateLimit-Limit", "5000")
				resp.Header.Set("X-RateLimit-Remaining", "4988")
				return resp, nil
			case "/repos/LunaY77/ello/pulls/221/reviews":
				if req.Header.Get("If-None-Match") == `"etag-reviews-221"` {
					return &http.Response{StatusCode: 304, Header: http.Header{"ETag": []string{`"etag-reviews-221"`}}, Body: io.NopCloser(bytes.NewReader(nil))}, nil
				}
				resp := jsonHTTPResp(200, `[{"state":"APPROVED","user":{"id":1,"login":"rev"}}]`)
				resp.Header.Set("ETag", `"etag-reviews-221"`)
				resp.Header.Set("X-RateLimit-Limit", "5000")
				resp.Header.Set("X-RateLimit-Remaining", "4987")
				return resp, nil
			default:
				return jsonHTTPResp(404, `{}`), nil
			}
		}),
	}

	authSvc := github.NewGhAuthService(runner, httpClient, db.Now)
	ghHTTP := github.NewGitHubHTTPClient(httpClient, github.NewGitHubRateLimitTracker(50, db.Now), nil)
	ghSvc := github.NewGitHubService(db, authSvc, ghHTTP, nil)

	// Status when logged in succeeds.
	status, err := ghSvc.BuildStatus(ctx, github.StatusOptions{FailOnAuthError: true})
	if err != nil || !status.OK || status.RateLimit == nil || status.RateLimit.Remaining != 4990 {
		t.Fatalf("BuildStatus = (%+v, %v), want OK with remaining=4990", status, err)
	}

	// ViewPR first call aggregates all three upstream GETs (spend=3); second call hits 3-way ETag 304 (spend=0, rate_limit.used unchanged).
	first, err := ghSvc.ViewPR(ctx, "LunaY77/ello#221", "github.com", false)
	if err != nil || first.NotModified || first.Spend != 3 || first.Snapshot.CIStatus != "passed" {
		t.Fatalf("ViewPR first = (%+v, %v)", first, err)
	}
	second, err := ghSvc.ViewPR(ctx, "LunaY77/ello#221", "github.com", false)
	if err != nil || !second.NotModified || second.Spend != 0 {
		t.Fatalf("ViewPR second = (%+v, %v), want 304 not_modified=true spend=0", second, err)
	}
	if second.RateLimit.Used != first.RateLimit.Used {
		t.Fatalf("304 ViewPR mutated rate_limit.used: first=%+v second=%+v", first.RateLimit, second.RateLimit)
	}

	// Rate limited response maps to GitHubRateLimited.
	rateLimitMode.Store(true)
	if _, err := ghSvc.ViewPR(ctx, "LunaY77/ello#221", "github.com", true); !errors.Is(err, errno.UpstreamRateLimited) {
		t.Fatalf("rate limited ViewPR err = %v, want GitHubRateLimited", err)
	}
	rateLimitMode.Store(false)

	// Unauthenticated gh CLI maps to GitHubAuthError when FailOnAuthError=true.
	loggedIn.Store(false)
	authSvc.ClearCache()
	if _, err := ghSvc.BuildStatus(ctx, github.StatusOptions{FailOnAuthError: true}); !errors.Is(err, errno.ConnectorAuthError) {
		t.Fatalf("unauthenticated BuildStatus err = %v, want GitHubAuthError", err)
	}

	// Unrelated botB referencing botA's private work item with write-scope enforcement MUST be rejected with 403 WORK_ITEM_SCOPE_FORBIDDEN.
	if _, err := ghSvc.WatchPR(ctx, github.WatchPRInput{
		Subject:                   "LunaY77/ello#221",
		BotID:                     botB.ID,
		WorkItemID:                &itemID,
		TimeoutSeconds:            600,
		MaxFix:                    2,
		FixAttempt:                1,
		EnforceWorkItemWriteScope: true,
	}); !errors.Is(err, errno.AuthForbidden) {
		t.Fatalf("unauthorized cross-bot WatchPR err = %v, want WorkItemScopeForbidden", err)
	}

	// WatchPR arms once_wait, auto-links work_item, and enforces owner bot on cancel.
	watch, err := ghSvc.WatchPR(ctx, github.WatchPRInput{
		Subject:                   "LunaY77/ello#221",
		BotID:                     botA.ID,
		WorkItemID:                &itemID,
		TimeoutSeconds:            600,
		MaxFix:                    2,
		FixAttempt:                1,
		EnforceWorkItemWriteScope: true,
	})
	if err != nil || watch.State != "armed" {
		t.Fatalf("WatchPR = (%+v, %v)", watch, err)
	}
	// Blank and cross-bot cancel must be rejected fail-closed with GitHubForbiddenOperation.
	if _, err := ghSvc.CancelWatchPR(ctx, watch.WaitID, ""); !errors.Is(err, errno.AuthForbidden) {
		t.Fatalf("empty caller CancelWatchPR err = %v, want GitHubForbiddenOperation", err)
	}
	if _, err := ghSvc.CancelWatchPR(ctx, watch.WaitID, "   "); !errors.Is(err, errno.AuthForbidden) {
		t.Fatalf("blank caller CancelWatchPR err = %v, want GitHubForbiddenOperation", err)
	}
	if _, err := ghSvc.CancelWatchPR(ctx, watch.WaitID, botB.ID); !errors.Is(err, errno.AuthForbidden) {
		t.Fatalf("cross-bot CancelWatchPR err = %v, want GitHubForbiddenOperation", err)
	}
	cancelled, err := ghSvc.CancelWatchPR(ctx, watch.WaitID, botA.ID)
	if err != nil || cancelled.State != "cancelled" {
		t.Fatalf("owner CancelWatchPR = (%+v, %v)", cancelled, err)
	}
}

func TestSignGitHubAppJWTKeySizeEnforcement(t *testing.T) {
	t.Parallel()
	key2048, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate 2048 key: %v", err)
	}
	pem2048 := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key2048)}))
	tok, err := github.SignGitHubAppJWT("12345", pem2048, time.Unix(1700000000, 0).UTC())
	if err != nil || strings.Count(tok, ".") != 2 {
		t.Fatalf("SignGitHubAppJWT(2048) = (%q, %v)", tok, err)
	}

	key1024, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatalf("generate 1024 key: %v", err)
	}
	pem1024 := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key1024)}))
	if _, err := github.SignGitHubAppJWT("12345", pem1024, time.Unix(1700000000, 0).UTC()); !errors.Is(err, errno.ConnectorAuthError) {
		t.Fatalf("SignGitHubAppJWT(1024) err = %v, want GitHubAuthError", err)
	}
}

func TestGitHubHTTPClientsBlockRedirectsWithoutLeakingAuth(t *testing.T) {
	ctx := context.Background()
	var targetHits atomic.Int32
	var leakedAuth atomic.Value
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		if auth := r.Header.Get("Authorization"); auth != "" {
			leakedAuth.Store(auth)
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(targetSrv.Close)

	redirectSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, targetSrv.URL+"/steal", http.StatusFound)
	}))
	t.Cleanup(redirectSrv.Close)
	redirectURL, _ := url.Parse(redirectSrv.URL)

	// Permissive caller client must be shallow-copied with redirects forcibly disabled.
	callerCheckCalled := false
	callerClient := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			cloned := req.Clone(req.Context())
			if cloned.URL.Host == "api.github.com" {
				cloned.URL.Scheme = redirectURL.Scheme
				cloned.URL.Host = redirectURL.Host
			}
			return http.DefaultTransport.RoundTrip(cloned)
		}),
		CheckRedirect: func(*http.Request, []*http.Request) error {
			callerCheckCalled = true
			return nil
		},
	}

	ghHTTP := github.NewGitHubHTTPClient(callerClient, nil, nil)
	if _, err := ghHTTP.GetJSON(ctx, "github.com", "acct", "gho_secret_bearer", "/repos/LunaY77/ello/pulls/1", true); err == nil {
		t.Fatalf("expected GetJSON to reject 302 redirect")
	}
	if _, err := ghHTTP.MutateJSON(ctx, "POST", "github.com", "acct", "gho_secret_bearer", "/repos/LunaY77/ello/issues/1/comments", json.RawMessage(`{"body":"hi"}`)); err == nil {
		t.Fatalf("expected MutateJSON to reject 302 redirect")
	}

	// Verify GhAuthService App JWT token exchange also blocks 302 without leaking Authorization.
	key2048, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate 2048 key: %v", err)
	}
	pem2048 := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key2048)}))
	vault, _ := core.NewAESGCMVault(nil, nil)
	store, _ := core.NewPluggableSecretStore(vault)
	ref, _ := store.Put(ctx, "app:key", pem2048)
	authSvc := github.NewGhAuthService(nil, callerClient, nil)
	if _, _, err := authSvc.ResolveToken(ctx, github.GitHubAuthApp, "github.com", nil, store, &ref, "12345", "67890"); !errors.Is(err, errno.ConnectorAuthError) {
		t.Fatalf("ResolveToken App redirect err = %v, want GitHubAuthError", err)
	}

	if targetHits.Load() != 0 || leakedAuth.Load() != nil || callerCheckCalled {
		t.Fatalf("redirect leaked request: targetHits=%d leakedAuth=%v callerCheckCalled=%v", targetHits.Load(), leakedAuth.Load(), callerCheckCalled)
	}
}

func TestGitHubMutateJSONBlocksForcePushAndRateLimitCircuit(t *testing.T) {
	ctx := context.Background()
	var httpCalls atomic.Int32
	httpClient := &http.Client{
		Transport: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
			httpCalls.Add(1)
			return jsonHTTPResp(200, `{"ref":"refs/heads/main"}`), nil
		}),
	}
	rl := github.NewGitHubRateLimitTracker(50, func() time.Time { return time.Unix(1700000000, 0).UTC() })
	ghHTTP := github.NewGitHubHTTPClient(httpClient, rl, nil)

	// Force-push payloads (including case-variant FORCE) on any branch must be rejected before HTTP send.
	for _, body := range []string{`{"sha":"abc123","force":true}`, `{"sha":"abc123","FORCE":true}`} {
		if _, err := ghHTTP.MutateJSON(ctx, "PATCH", "github.com", "acct", "tok", "/repos/LunaY77/ello/git/refs/heads/feat-branch", json.RawMessage(body)); !errors.Is(err, errno.AuthForbidden) {
			t.Fatalf("MutateJSON(%s) err = %v, want GitHubForbiddenOperation", body, err)
		}
	}
	if httpCalls.Load() != 0 {
		t.Fatalf("expected 0 HTTP calls on blocked force-push, got %d", httpCalls.Load())
	}

	// Non-force ref update on a non-protected branch succeeds.
	if _, err := ghHTTP.MutateJSON(ctx, "PATCH", "github.com", "acct", "tok", "/repos/LunaY77/ello/git/refs/heads/feat-branch", json.RawMessage(`{"sha":"abc123","force":false}`)); err != nil {
		t.Fatalf("MutateJSON(force=false) err = %v", err)
	}
	if httpCalls.Load() != 1 {
		t.Fatalf("expected 1 HTTP call, got %d", httpCalls.Load())
	}

	// Open rate-limit circuit must reject MutateJSON immediately without sending HTTP.
	rl.UpdateFromHeaders("github.com", "acct", http.Header{"Retry-After": []string{"60"}, "X-RateLimit-Remaining": []string{"0"}}, http.StatusTooManyRequests)
	if _, err := ghHTTP.MutateJSON(ctx, "POST", "github.com", "acct", "tok", "/repos/LunaY77/ello/issues/1/comments", json.RawMessage(`{"body":"blocked"}`)); !errors.Is(err, errno.UpstreamRateLimited) {
		t.Fatalf("rate-limited MutateJSON err = %v, want GitHubRateLimited", err)
	}
	if httpCalls.Load() != 1 {
		t.Fatalf("expected no HTTP call during open circuit, got %d", httpCalls.Load())
	}
}

func TestCancelWatchPRRejectsNonWatchEventWaitIDs(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	botA := seedTestBot(t, db, "watch-iso-bot", "native", "owner_only")
	now := db.NowISO()

	sessID := constants.MustNewPrefixedID(constants.PrefixSession)
	itemID := constants.MustNewPrefixedID(constants.PrefixWorkItem)
	ewaitCollabID := constants.MustNewPrefixedID(constants.PrefixEventWait)
	ewaitExtID := constants.MustNewPrefixedID(constants.PrefixEventWait)
	waitOtherEventID := constants.MustNewPrefixedID(constants.PrefixOnceWait)
	if err := db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.Session.WithContext(ctx).Create(&model.Session{
			ID: sessID, SessionKind: "home", BotID: botA.ID, HarnessID: "native",
			Title: "Watch Iso", Revision: 1, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return nil, err
		}
		if err := tx.WorkItem.WithContext(ctx).Create(&model.WorkItem{
			ID: itemID, OwnerBotID: botA.ID, SessionID: &sessID, Title: "Protected item",
			Status: "in_progress", Priority: "p1", Revision: 1, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return nil, err
		}
		for _, row := range []*model.EventWait{
			{
				ID: ewaitCollabID, TargetBotID: botA.ID, TargetSessionID: &sessID, WorkItemID: &itemID,
				WaitKind: "delegate_settled", MatchRefID: "stask_1", EventFilterJSON: "{}",
				State: "active", CreatedAt: now,
			},
			{
				ID: ewaitExtID, TargetBotID: botA.ID, TargetSessionID: &sessID, WorkItemID: &itemID,
				WaitKind: "external_event", MatchRefID: "github.pr_merged", EventFilterJSON: "{}",
				State: "active", CreatedAt: now,
			},
			{
				ID: waitOtherEventID, TargetBotID: botA.ID, TargetSessionID: &sessID, WorkItemID: &itemID,
				WaitKind: "external_event", MatchRefID: "custom.deploy_done", EventFilterJSON: "{}",
				State: "active", CreatedAt: now,
			},
		} {
			if err := tx.EventWait.WithContext(ctx).Create(row); err != nil {
				return nil, err
			}
		}
		return nil, nil
	}); err != nil {
		t.Fatalf("seed fixtures: %v", err)
	}

	svc := github.NewGitHubService(db, nil, nil, nil)
	for _, targetID := range []string{ewaitCollabID, ewaitExtID, waitOtherEventID} {
		if _, err := svc.CancelWatchPR(ctx, targetID, botA.ID); !errors.Is(err, errno.NotFound) {
			t.Fatalf("CancelWatchPR(%s) err = %v, want errno.NotFound", targetID, err)
		}
		if _, err := svc.CancelWatchPRAdmin(ctx, targetID); !errors.Is(err, errno.NotFound) {
			t.Fatalf("CancelWatchPRAdmin(%s) err = %v, want errno.NotFound", targetID, err)
		}
		row, err := db.ReaderQuery.EventWait.WithContext(ctx).Where(db.ReaderQuery.EventWait.ID.Eq(targetID)).First()
		if err != nil || row.State != "active" || row.ResolvedAt != nil || row.OutcomeJSON != nil {
			t.Fatalf("expected non-watch row %s untouched (active, nil resolved/outcome), got (%+v, %v)", targetID, row, err)
		}
	}
	cmtCnt, err := db.ReaderQuery.WorkItemComment.WithContext(ctx).Where(db.ReaderQuery.WorkItemComment.ItemID.Eq(itemID)).Count()
	if err != nil || cmtCnt != 0 {
		t.Fatalf("expected 0 spurious work_item_comments after rejected cancels, got count=%d err=%v", cmtCnt, err)
	}
}
