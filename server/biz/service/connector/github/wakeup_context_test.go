package github_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/connector/core"
	gh "github.com/LunaY77/ello/server/biz/service/connector/github"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

func TestWebhookWakeupEnrichmentMatrixTruncationReviewsConflictAndFailOpen(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openGHTestDB(t)

	vault, err := core.NewAESGCMVault(db, []byte("gh-wakeup-master-key-01"))
	if err != nil {
		t.Fatalf("NewAESGCMVault: %v", err)
	}
	secrets, err := core.NewPluggableSecretStore(vault)
	if err != nil {
		t.Fatalf("NewPluggableSecretStore: %v", err)
	}
	patRef, _ := secrets.Put(ctx, "gh_wakeup:pat", "ghp_wakeup_secret_pat_token_999")
	whRef, _ := secrets.Put(ctx, "gh_wakeup:wh", "whsec_wakeup_secret_999")

	reg := eventbus.NewInMemorySecretRegistry(128, 4, "INTERNAL_CI_SECRET_XYZ")
	redactor := eventbus.NewSecretRedactor(eventbus.WithRegistry(reg))

	var failAPICalls atomic.Bool
	var useRESTCommentsFallback atomic.Bool

	apiHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failAPICalls.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"message":"upstream temporary error"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-RateLimit-Limit", "5000")
		w.Header().Set("X-RateLimit-Remaining", "4990")
		w.Header().Set("X-RateLimit-Used", "10")

		switch r.URL.Path {
		case "/repos/LunaY77/ello/pulls/412":
			_, _ = w.Write([]byte(`{
				"number": 412,
				"title": "Harden connector pipeline",
				"html_url": "https://github.com/LunaY77/ello/pull/412",
				"state": "open",
				"mergeable": false,
				"mergeable_state": "dirty",
				"head": {"sha": "deadbeef412cafe"},
				"base": {"ref": "dev"}
			}`))
		case "/repos/LunaY77/ello/commits/deadbeef412cafe/check-runs":
			runs := make([]map[string]any, 0, 13)
			runs = append(runs, map[string]any{
				"name":       "build-passed",
				"status":     "completed",
				"conclusion": "success",
				"html_url":   "https://github.com/LunaY77/ello/runs/100",
			})
			for i := 1; i <= 12; i++ {
				conc := "failure"
				if i == 2 {
					conc = "timed_out"
				}
				runs = append(runs, map[string]any{
					"name":        fmt.Sprintf("matrix-job-%02d", i),
					"status":      "completed",
					"conclusion":  conc,
					"details_url": fmt.Sprintf("https://github.com/LunaY77/ello/actions/runs/900/job/%d", i),
					"output": map[string]any{
						"title": fmt.Sprintf("Job %d failed with token INTERNAL_CI_SECRET_XYZ", i),
					},
				})
			}
			raw, _ := json.Marshal(map[string]any{"check_runs": runs})
			_, _ = w.Write(raw)
		case "/repos/LunaY77/ello/commits/deadbeef412cafe/status":
			_, _ = w.Write([]byte(`{
				"statuses": [
					{"state": "failure", "context": "ci/external-smoke", "description": "Smoke assertions failed", "target_url": "https://ci.example.test/builds/412"},
					{"state": "success", "context": "ci/cla", "description": "CLA signed", "target_url": "https://ci.example.test/cla"}
				]
			}`))
		case "/repos/LunaY77/ello/pulls/412/reviews":
			_, _ = w.Write([]byte(`[
				{"id": 1, "state": "CHANGES_REQUESTED", "body": "Old request superseded later", "html_url": "https://github.com/LunaY77/ello/pull/412#pullrequestreview-1", "user": {"id": 10, "login": "alice"}},
				{"id": 2, "state": "APPROVED", "body": "LGTM now", "html_url": "https://github.com/LunaY77/ello/pull/412#pullrequestreview-2", "user": {"id": 10, "login": "alice"}},
				{"id": 3, "state": "CHANGES_REQUESTED", "body": "Please guard nil pointer before dereferencing secret INTERNAL_CI_SECRET_XYZ.", "html_url": "https://github.com/LunaY77/ello/pull/412#pullrequestreview-3", "user": {"id": 20, "login": "reviewer-bob"}}
			]`))
		case "/graphql":
			if useRESTCommentsFallback.Load() {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			longBody := strings.Repeat("Check concurrency boundary carefully. ", 15)
			nodes := make([]map[string]any, 0, 10)
			// 1 resolved thread that MUST be filtered out.
			nodes = append(nodes, map[string]any{
				"isResolved": true,
				"path":       "server/resolved.go",
				"line":       12,
				"comments": map[string]any{
					"nodes": []map[string]any{{
						"author": map[string]any{"login": "resolved-user"},
						"body":   "Already fixed",
						"url":    "https://github.com/LunaY77/ello/pull/412#discussion_r_resolved",
					}},
				},
			})
			// 9 unresolved threads to verify MaxWakeupReviewDigests (8) truncation.
			for i := 1; i <= 9; i++ {
				nodes = append(nodes, map[string]any{
					"isResolved": false,
					"path":       fmt.Sprintf("server/pkg/file_%d.go", i),
					"line":       40 + i,
					"comments": map[string]any{
						"nodes": []map[string]any{{
							"author": map[string]any{"login": fmt.Sprintf("thread-reviewer-%d", i)},
							"body":   fmt.Sprintf("Thread %d: %s", i, longBody),
							"url":    fmt.Sprintf("https://github.com/LunaY77/ello/pull/412#discussion_r%d", 100+i),
						}},
					},
				})
			}
			raw, _ := json.Marshal(map[string]any{
				"data": map[string]any{
					"repository": map[string]any{
						"pullRequest": map[string]any{
							"reviewThreads": map[string]any{"nodes": nodes},
						},
					},
				},
			})
			_, _ = w.Write(raw)
		case "/repos/LunaY77/ello/pulls/412/comments":
			_, _ = w.Write([]byte(`[
				{"id": 501, "path": "server/biz/app/serve.go", "line": 88, "body": "Ensure bgWG waits before Shutdown.", "html_url": "https://github.com/LunaY77/ello/pull/412#discussion_r501", "user": {"login": "rest-reviewer"}}
			]`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	ghHTTP := gh.NewGitHubHTTPClient(&http.Client{
		Transport: rtFunc(func(req *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			apiHandler.ServeHTTP(rec, req)
			return rec.Result(), nil
		}),
	}, nil, nil)
	ghSvc := gh.NewGitHubService(db, nil, ghHTTP, redactor)

	cfgBytes, _ := json.Marshal(map[string]any{
		"auth_mode":             "pat",
		"host":                  "github.com",
		core.EncryptKeyRefField: whRef,
	})
	var (
		evMu     sync.Mutex
		captured []gh.NormalizedEvent
	)
	adapter, err := gh.NewGitHubAdapter(core.RuntimeConfig{
		ConnectorID: "con_gh_wakeup",
		Kind:        gh.KindGitHub,
		Name:        "GitHub Wakeup",
		Enabled:     true,
		SecretRef:   &patRef,
		ConfigJSON:  cfgBytes,
	}, secrets, ghSvc, func(_ context.Context, ev gh.NormalizedEvent) error {
		evMu.Lock()
		captured = append(captured, ev)
		evMu.Unlock()
		return nil
	})
	if err != nil {
		t.Fatalf("NewGitHubAdapter: %v", err)
	}

	// 1. Failing check_run webhook triggers enrichment across PR snapshot, 13 total
	// failed checks (12 check-runs + 1 commit status) truncated to 10, and 10
	// actionable reviews (1 CHANGES_REQUESTED + 9 unresolved GraphQL threads;
	// resolved thread excluded) truncated to 8.
	checkWebhook := []byte(`{
		"action": "completed",
		"repository": {"full_name": "LunaY77/ello", "html_url": "https://github.com/LunaY77/ello"},
		"check_run": {
			"name": "matrix-job-01",
			"status": "completed",
			"conclusion": "failure",
			"head_sha": "deadbeef412cafe",
			"details_url": "https://github.com/LunaY77/ello/actions/runs/900/job/1",
			"pull_requests": [{"number": 412}]
		}
	}`)
	sig1 := gh.ComputeGitHubSignature256("whsec_wakeup_secret_999", checkWebhook)
	if _, err := adapter.HandleWebhook(ctx, checkWebhook, "check_run", "deliv-ci-412", sig1, nil); err != nil {
		t.Fatalf("HandleWebhook(check_run): %v", err)
	}

	evMu.Lock()
	if len(captured) != 2 {
		evMu.Unlock()
		t.Fatalf("expected 2 events (ci_failed + ci_finished), got %d", len(captured))
	}
	ciFailedEv := captured[0]
	ciFinishedEv := captured[1]
	captured = nil
	evMu.Unlock()

	for _, ev := range []gh.NormalizedEvent{ciFailedEv, ciFinishedEv} {
		if ev.Wakeup == nil {
			t.Fatalf("expected Wakeup context on %s", ev.EventType)
		}
		if ev.Wakeup.PR.HeadSHA != "deadbeef412cafe" || ev.Wakeup.PR.Mergeable != "conflicted" || ev.Wakeup.PR.State != "open" {
			t.Fatalf("unexpected PR snapshot on %s: %+v", ev.EventType, ev.Wakeup.PR)
		}
		if len(ev.Wakeup.FailedChecks) != gh.MaxWakeupFailedChecks || ev.Wakeup.TotalFailedChecks != 13 || ev.Wakeup.FailedChecksOmitted != 3 {
			t.Fatalf("unexpected failed checks truncation on %s: len=%d total=%d omitted=%d",
				ev.EventType, len(ev.Wakeup.FailedChecks), ev.Wakeup.TotalFailedChecks, ev.Wakeup.FailedChecksOmitted)
		}
		if strings.Contains(ev.Wakeup.FailedChecks[0].Summary, "INTERNAL_CI_SECRET_XYZ") {
			t.Fatalf("expected secret redaction in check summary, got %q", ev.Wakeup.FailedChecks[0].Summary)
		}
		if len(ev.Wakeup.Reviews) != gh.MaxWakeupReviewDigests || ev.Wakeup.TotalReviews != 10 || ev.Wakeup.ReviewsOmitted != 2 {
			t.Fatalf("unexpected review truncation on %s: len=%d total=%d omitted=%d",
				ev.EventType, len(ev.Wakeup.Reviews), ev.Wakeup.TotalReviews, ev.Wakeup.ReviewsOmitted)
		}
		for _, rev := range ev.Wakeup.Reviews {
			if rev.Author == "resolved-user" || rev.Author == "alice" {
				t.Fatalf("resolved thread or superseded review must not appear in actionable reviews: %+v", rev)
			}
			if utf8.RuneCountInString(rev.Body) > gh.MaxWakeupReviewBodyRunes {
				t.Fatalf("review body exceeded rune cap %d: %d", gh.MaxWakeupReviewBodyRunes, utf8.RuneCountInString(rev.Body))
			}
			if strings.Contains(rev.Body, "INTERNAL_CI_SECRET_XYZ") {
				t.Fatalf("expected secret redaction in review body, got %q", rev.Body)
			}
		}
	}

	// 2. REST comments fallback when GraphQL returns 404 on pull_request_review_comment.
	useRESTCommentsFallback.Store(true)
	revCommentWebhook := []byte(`{
		"action": "created",
		"repository": {"full_name": "LunaY77/ello", "html_url": "https://github.com/LunaY77/ello"},
		"sender": {"id": 88, "login": "inline-author"},
		"pull_request": {
			"number": 412,
			"title": "Harden connector pipeline",
			"html_url": "https://github.com/LunaY77/ello/pull/412",
			"state": "open",
			"head": {"sha": "deadbeef412cafe"},
			"base": {"ref": "dev"}
		},
		"comment": {
			"id": 777,
			"path": "server/biz/app/connector_needs_you.go",
			"line": 142,
			"body": "Check whitelist before routing.",
			"html_url": "https://github.com/LunaY77/ello/pull/412#discussion_r777"
		}
	}`)
	sig2 := gh.ComputeGitHubSignature256("whsec_wakeup_secret_999", revCommentWebhook)
	if _, err := adapter.HandleWebhook(ctx, revCommentWebhook, "pull_request_review_comment", "deliv-rc-412", sig2, nil); err != nil {
		t.Fatalf("HandleWebhook(pull_request_review_comment): %v", err)
	}
	evMu.Lock()
	rcEv := captured[0]
	captured = nil
	evMu.Unlock()
	if rcEv.Wakeup == nil || len(rcEv.Wakeup.Reviews) == 0 {
		t.Fatalf("expected review digests on review_comment event, got %+v", rcEv.Wakeup)
	}
	foundTriggerLoc := false
	foundRESTLoc := false
	for _, rev := range rcEv.Wakeup.Reviews {
		if rev.Location == "server/biz/app/connector_needs_you.go:142" {
			foundTriggerLoc = true
		}
		if rev.Location == "server/biz/app/serve.go:88" {
			foundRESTLoc = true
		}
	}
	if !foundTriggerLoc || !foundRESTLoc {
		t.Fatalf("expected both triggering path:line and REST fallback path:line in reviews: %+v", rcEv.Wakeup.Reviews)
	}

	// 3. Fail-open degradation when GitHub API returns 500 on PR issue_comment:
	// event still dispatches with PartialDegraded=true, persisted snapshot HEAD SHA,
	// and the triggering comment body intact.
	failAPICalls.Store(true)
	issueCommentWebhook := []byte(`{
		"action": "created",
		"repository": {"full_name": "LunaY77/ello", "html_url": "https://github.com/LunaY77/ello"},
		"sender": {"id": 99, "login": "lead-reviewer"},
		"issue": {
			"number": 412,
			"title": "Harden connector pipeline",
			"html_url": "https://github.com/LunaY77/ello/pull/412",
			"pull_request": {"url": "https://api.github.com/repos/LunaY77/ello/pulls/412"}
		},
		"comment": {
			"id": 901,
			"body": "Please rebase onto latest dev.",
			"html_url": "https://github.com/LunaY77/ello/pull/412#issuecomment-901"
		}
	}`)
	sig3 := gh.ComputeGitHubSignature256("whsec_wakeup_secret_999", issueCommentWebhook)
	if _, err := adapter.HandleWebhook(ctx, issueCommentWebhook, "issue_comment", "deliv-ic-412", sig3, nil); err != nil {
		t.Fatalf("HandleWebhook(issue_comment fail-open) must not fail: %v", err)
	}
	evMu.Lock()
	icEv := captured[0]
	captured = nil
	evMu.Unlock()
	if icEv.Wakeup == nil || !icEv.Wakeup.PartialDegraded {
		t.Fatalf("expected PartialDegraded=true on API 500 fail-open, got %+v", icEv.Wakeup)
	}
	if icEv.Wakeup.PR.HeadSHA != "deadbeef412cafe" {
		t.Fatalf("expected fail-open fallback to recover HeadSHA from snapshot, got %+v", icEv.Wakeup.PR)
	}
	if len(icEv.Wakeup.Reviews) != 1 || icEv.Wakeup.Reviews[0].Author != "lead-reviewer" {
		t.Fatalf("expected triggering PR comment preserved under fail-open, got %+v", icEv.Wakeup.Reviews)
	}
}

func TestWatchPollerIdleETag304ZeroExtraCallsAndFailureEnrichment(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openGHTestDB(t)

	now := time.Date(2026, 12, 27, 1, 0, 0, 0, time.UTC)
	var clockMu sync.Mutex
	curNow := now
	clock := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return curNow
	}
	advanceClock := func(d time.Duration) {
		clockMu.Lock()
		curNow = curNow.Add(d)
		clockMu.Unlock()
	}

	nowISO := dal.FormatISO(now)
	if err := db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.Bot.WithContext(ctx).Create(&model.Bot{
			ID:               "bot_poll_412",
			Name:             "PollWatcher",
			NameKey:          "pollwatcher",
			DefaultHarnessID: "native",
			Enabled:          1,
			Revision:         1,
			CreatedAt:        nowISO,
			UpdatedAt:        nowISO,
		}); err != nil {
			return nil, err
		}
		return nil, tx.Session.WithContext(ctx).Create(&model.Session{
			ID:          "sess_poll_412",
			BotID:       "bot_poll_412",
			SessionKind: "home",
			Title:       "Poll Watch",
			HarnessID:   "native",
			Revision:    1,
			CreatedAt:   nowISO,
			UpdatedAt:   nowISO,
		})
	}); err != nil {
		t.Fatalf("seed bot/session: %v", err)
	}

	vault, _ := core.NewAESGCMVault(db, []byte("gh-poll-412-master-key"))
	secrets, _ := core.NewPluggableSecretStore(vault)
	patRef, _ := secrets.Put(ctx, "poll:pat", "ghp_poll_token_412")

	var (
		supplementalCalls atomic.Int32
		ciFailedMode      atomic.Bool
	)
	transport := rtFunc(func(req *http.Request) (*http.Response, error) {
		headers := make(http.Header)
		headers.Set("Content-Type", "application/json")
		headers.Set("X-RateLimit-Limit", "5000")
		headers.Set("X-RateLimit-Remaining", "4995")

		switch req.URL.Path {
		case "/repos/LunaY77/ello/pulls/412":
			const etag = `"pr-412-open"`
			if req.Header.Get("If-None-Match") == etag {
				return &http.Response{StatusCode: http.StatusNotModified, Header: headers, Body: io.NopCloser(bytes.NewReader(nil))}, nil
			}
			headers.Set("ETag", etag)
			body := `{"number":412,"title":"Watch PR Test","html_url":"https://github.com/LunaY77/ello/pull/412","state":"open","mergeable":true,"head":{"sha":"sha412"},"base":{"ref":"dev"}}`
			return &http.Response{StatusCode: http.StatusOK, Header: headers, Body: io.NopCloser(bytes.NewBufferString(body))}, nil

		case "/repos/LunaY77/ello/commits/sha412/check-runs":
			etag := `"ci-412-pending"`
			body := `{"check_runs":[{"name":"unit-tests","status":"in_progress","conclusion":""}]}`
			if ciFailedMode.Load() {
				etag = `"ci-412-failed"`
				body = `{"check_runs":[{"name":"unit-tests","status":"completed","conclusion":"failure","details_url":"https://github.com/LunaY77/ello/actions/runs/412/job/1","output":{"title":"Race detected in handler"}}]}`
			}
			if req.Header.Get("If-None-Match") == etag {
				return &http.Response{StatusCode: http.StatusNotModified, Header: headers, Body: io.NopCloser(bytes.NewReader(nil))}, nil
			}
			headers.Set("ETag", etag)
			return &http.Response{StatusCode: http.StatusOK, Header: headers, Body: io.NopCloser(bytes.NewBufferString(body))}, nil

		case "/repos/LunaY77/ello/pulls/412/reviews":
			const etag = `"rev-412-empty"`
			if req.Header.Get("If-None-Match") == etag {
				return &http.Response{StatusCode: http.StatusNotModified, Header: headers, Body: io.NopCloser(bytes.NewReader(nil))}, nil
			}
			headers.Set("ETag", etag)
			return &http.Response{StatusCode: http.StatusOK, Header: headers, Body: io.NopCloser(bytes.NewBufferString(`[]`))}, nil

		case "/repos/LunaY77/ello/commits/sha412/status":
			supplementalCalls.Add(1)
			return &http.Response{StatusCode: http.StatusOK, Header: headers, Body: io.NopCloser(bytes.NewBufferString(`{"statuses":[]}`))}, nil

		case "/graphql":
			supplementalCalls.Add(1)
			return &http.Response{StatusCode: http.StatusOK, Header: headers, Body: io.NopCloser(bytes.NewBufferString(`{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[]}}}}}`))}, nil

		default:
			supplementalCalls.Add(1)
			return &http.Response{StatusCode: http.StatusNotFound, Header: headers, Body: io.NopCloser(bytes.NewBufferString(`{}`))}, nil
		}
	})

	ghClient := gh.NewGitHubHTTPClient(&http.Client{Transport: transport}, gh.NewGitHubRateLimitTracker(50, clock), nil)
	ghSvc := gh.NewGitHubService(db, nil, ghClient, nil)

	sessID := "sess_poll_412"
	if _, err := ghSvc.WatchPR(ctx, gh.WatchPRInput{
		Subject:        "LunaY77/ello#412",
		BotID:          "PollWatcher",
		SessionID:      &sessID,
		TimeoutSeconds: 3600,
		FixAttempt:     1,
		MaxFix:         2,
	}); err != nil {
		t.Fatalf("WatchPR: %v", err)
	}

	var gotEvents []gh.NormalizedEvent
	poller := gh.NewWatchPoller(ghSvc, gh.WatchPollerConfig{
		Host:              "github.com",
		AuthMode:          gh.GitHubAuthPAT,
		Secrets:           secrets,
		SecretRef:         &patRef,
		MinInterval:       15 * time.Second,
		MaxInterval:       60 * time.Second,
		IdleCheckInterval: 5 * time.Second,
		Clock:             clock,
		OnEvent: func(_ context.Context, ev gh.NormalizedEvent) error {
			gotEvents = append(gotEvents, ev)
			return nil
		},
	})

	// Initial poll (CI in_progress -> 0 events) and idle ETag 304 poll MUST perform
	// zero supplemental enrichment requests.
	poller.PollOnce(ctx)
	advanceClock(15 * time.Second)
	poller.PollOnce(ctx)
	if got := supplementalCalls.Load(); got != 0 {
		t.Fatalf("expected 0 supplemental calls during idle ETag 304 polls, got %d", got)
	}
	if len(gotEvents) != 0 {
		t.Fatalf("expected 0 events during idle polls, got %+v", gotEvents)
	}

	// Transition CI to failed -> emits enriched github.ci_failed with exact HeadSHA,
	// mergeable, and failing check details_url.
	ciFailedMode.Store(true)
	advanceClock(30 * time.Second)
	poller.PollOnce(ctx)
	if len(gotEvents) != 1 || gotEvents[0].EventType != "github.ci_failed" {
		t.Fatalf("expected 1 github.ci_failed event, got %+v", gotEvents)
	}
	wake := gotEvents[0].Wakeup
	if wake == nil || wake.PR.HeadSHA != "sha412" || wake.PR.Mergeable != "mergeable" {
		t.Fatalf("expected populated PR snapshot on polled ci_failed wakeup, got %+v", wake)
	}
	if len(wake.FailedChecks) != 1 || wake.FailedChecks[0].Name != "unit-tests" ||
		wake.FailedChecks[0].DetailsURL != "https://github.com/LunaY77/ello/actions/runs/412/job/1" {
		t.Fatalf("expected failing check details in polled wakeup, got %+v", wake.FailedChecks)
	}
}

func TestEnrichEventsForWakeupGHESGraphQLPerPage100AndDegradedFlags(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openGHTestDB(t)
	vault, err := core.NewAESGCMVault(db, []byte("gh-ghes-test-key"))
	if err != nil {
		t.Fatalf("NewAESGCMVault: %v", err)
	}
	secrets, err := core.NewPluggableSecretStore(vault)
	if err != nil {
		t.Fatalf("NewPluggableSecretStore: %v", err)
	}
	patRef, err := secrets.Put(ctx, "gh:ghes:pat", "ghp_ghes_token_999")
	if err != nil {
		t.Fatalf("secrets.Put: %v", err)
	}

	// 1. GHES host ("ghe.corp.internal") uses /api/v3 for REST and /api/graphql for GraphQL,
	// and check-runs requests include per_page=100.
	var (
		sawCheckRunsPerPage100 atomic.Bool
		sawAPIGraphQL          atomic.Bool
		sawBadV3GraphQL        atomic.Bool
		statusFailMode         atomic.Bool
		reviewThreadsFailMode  atomic.Bool
	)
	transport := rtFunc(func(req *http.Request) (*http.Response, error) {
		headers := make(http.Header)
		headers.Set("Content-Type", "application/json")
		headers.Set("X-RateLimit-Limit", "5000")
		headers.Set("X-RateLimit-Remaining", "4990")

		switch req.URL.Path {
		case "/api/v3/repos/corp/app/pulls/77":
			body := `{"number":77,"title":"GHES PR","html_url":"https://ghe.corp.internal/corp/app/pull/77","state":"open","mergeable":true,"head":{"sha":"ghes77sha"},"base":{"ref":"dev"}}`
			return &http.Response{StatusCode: http.StatusOK, Header: headers, Body: io.NopCloser(bytes.NewBufferString(body))}, nil

		case "/api/v3/repos/corp/app/commits/ghes77sha/check-runs":
			if req.URL.Query().Get("per_page") == "100" {
				sawCheckRunsPerPage100.Store(true)
			}
			return &http.Response{StatusCode: http.StatusOK, Header: headers, Body: io.NopCloser(bytes.NewBufferString(`{"check_runs":[]}`))}, nil

		case "/api/v3/repos/corp/app/commits/ghes77sha/status":
			if statusFailMode.Load() {
				return &http.Response{StatusCode: http.StatusInternalServerError, Header: headers, Body: io.NopCloser(bytes.NewBufferString(`{"message":"err"}`))}, nil
			}
			return &http.Response{StatusCode: http.StatusOK, Header: headers, Body: io.NopCloser(bytes.NewBufferString(`{"statuses":[]}`))}, nil

		case "/api/v3/repos/corp/app/pulls/77/reviews":
			return &http.Response{StatusCode: http.StatusOK, Header: headers, Body: io.NopCloser(bytes.NewBufferString(`[]`))}, nil

		case "/api/v3/graphql":
			sawBadV3GraphQL.Store(true)
			return &http.Response{StatusCode: http.StatusNotFound, Header: headers, Body: io.NopCloser(bytes.NewBufferString(`{}`))}, nil

		case "/api/graphql":
			sawAPIGraphQL.Store(true)
			if reviewThreadsFailMode.Load() {
				return &http.Response{StatusCode: http.StatusInternalServerError, Header: headers, Body: io.NopCloser(bytes.NewBufferString(`{"errors":[{"message":"boom"}]}`))}, nil
			}
			body := `{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[{"isResolved":false,"path":"pkg/ghes.go","line":42,"comments":{"nodes":[{"author":{"login":"ghes-reviewer"},"body":"Handle GHES timeout","url":"https://ghe.corp.internal/corp/app/pull/77#discussion_r1"}]}}]}}}}}`
			return &http.Response{StatusCode: http.StatusOK, Header: headers, Body: io.NopCloser(bytes.NewBufferString(body))}, nil

		case "/api/v3/repos/corp/app/pulls/77/comments":
			if reviewThreadsFailMode.Load() {
				return &http.Response{StatusCode: http.StatusInternalServerError, Header: headers, Body: io.NopCloser(bytes.NewBufferString(`{"message":"err"}`))}, nil
			}
			return &http.Response{StatusCode: http.StatusOK, Header: headers, Body: io.NopCloser(bytes.NewBufferString(`[]`))}, nil

		default:
			return &http.Response{StatusCode: http.StatusNotFound, Header: headers, Body: io.NopCloser(bytes.NewBufferString(`{}`))}, nil
		}
	})

	ghClient := gh.NewGitHubHTTPClient(&http.Client{Transport: transport}, nil, nil)
	svc := gh.NewGitHubService(db, nil, ghClient, nil)

	sha77 := "ghes77sha"
	ev := gh.NormalizedEvent{
		EventType: "github.pr_review_submitted",
		Host:      "ghe.corp.internal",
		Owner:     "corp",
		Repo:      "app",
		Number:    77,
		Subject:   "corp/app#77",
		HeadSHA:   &sha77,
		Extra:     map[string]string{"review_state": "changes_requested"},
	}
	enriched := svc.EnrichEventsForWakeup(ctx, []gh.NormalizedEvent{ev}, gh.EnrichWakeupOptions{
		AuthMode:  gh.GitHubAuthPAT,
		Secrets:   secrets,
		SecretRef: &patRef,
	})
	if !sawCheckRunsPerPage100.Load() {
		t.Fatalf("expected /commits/{sha}/check-runs to pass per_page=100")
	}
	if !sawAPIGraphQL.Load() || sawBadV3GraphQL.Load() {
		t.Fatalf("expected GHES GraphQL to hit /api/graphql (not /api/v3/graphql); api=%v v3=%v",
			sawAPIGraphQL.Load(), sawBadV3GraphQL.Load())
	}
	if enriched[0].Wakeup == nil || enriched[0].Wakeup.PartialDegraded {
		t.Fatalf("expected clean non-degraded GHES wakeup, got %+v", enriched[0].Wakeup)
	}
	if len(enriched[0].Wakeup.Reviews) != 1 || enriched[0].Wakeup.Reviews[0].Location != "pkg/ghes.go:42" {
		t.Fatalf("expected GHES GraphQL unresolved thread at pkg/ghes.go:42, got %+v", enriched[0].Wakeup.Reviews)
	}

	// 2. Commit /status failure marks PartialDegraded=true.
	statusFailMode.Store(true)
	degradedStatus := svc.EnrichEventsForWakeup(ctx, []gh.NormalizedEvent{ev}, gh.EnrichWakeupOptions{
		AuthMode:  gh.GitHubAuthPAT,
		Secrets:   secrets,
		SecretRef: &patRef,
	})
	if degradedStatus[0].Wakeup == nil || !degradedStatus[0].Wakeup.PartialDegraded {
		t.Fatalf("expected /status failure to set PartialDegraded=true, got %+v", degradedStatus[0].Wakeup)
	}

	// 3. GraphQL + REST review comments double failure marks PartialDegraded=true.
	statusFailMode.Store(false)
	reviewThreadsFailMode.Store(true)
	degradedThreads := svc.EnrichEventsForWakeup(ctx, []gh.NormalizedEvent{ev}, gh.EnrichWakeupOptions{
		AuthMode:  gh.GitHubAuthPAT,
		Secrets:   secrets,
		SecretRef: &patRef,
	})
	if degradedThreads[0].Wakeup == nil || !degradedThreads[0].Wakeup.PartialDegraded {
		t.Fatalf("expected GraphQL + REST review comments double failure to set PartialDegraded=true, got %+v", degradedThreads[0].Wakeup)
	}
}

func TestEnrichEventsForWakeupPaginationETagReuseAndForcePushStaleSHA(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openGHTestDB(t)
	vault, err := core.NewAESGCMVault(db, []byte("gh-page-stale-key"))
	if err != nil {
		t.Fatalf("NewAESGCMVault: %v", err)
	}
	secrets, err := core.NewPluggableSecretStore(vault)
	if err != nil {
		t.Fatalf("NewPluggableSecretStore: %v", err)
	}
	patRef, err := secrets.Put(ctx, "gh:page:pat", "ghp_page_token_888")
	if err != nil {
		t.Fatalf("secrets.Put: %v", err)
	}

	// --- Subtest 1: >100 check-runs, >100 reviews (page 2 CHANGES_REQUESTED),
	//     >100 GraphQL threads (page 1 all resolved, page 2 unresolved), AND ETag 304 reuse ---
	var (
		sawPage2Checks       atomic.Bool
		sawPage2Reviews      atomic.Bool
		sawGraphQLCursor     atomic.Bool
		checksPage1NotMod    atomic.Int32
		reviewsPage1NotMod   atomic.Int32
		truncateOverflowMode atomic.Bool
		sawChecksPage6       atomic.Bool
		forcePushNewSHAMode  atomic.Bool
	)

	makePassChecks := func(n int, prefix string) []map[string]any {
		out := make([]map[string]any, n)
		for i := range n {
			out[i] = map[string]any{
				"name":       fmt.Sprintf("%s-%03d", prefix, i+1),
				"status":     "completed",
				"conclusion": "success",
			}
		}
		return out
	}

	transport := rtFunc(func(req *http.Request) (*http.Response, error) {
		headers := make(http.Header)
		headers.Set("Content-Type", "application/json")
		headers.Set("X-RateLimit-Limit", "5000")
		headers.Set("X-RateLimit-Remaining", "4990")
		page := req.URL.Query().Get("page")

		switch req.URL.Path {
		case "/repos/LunaY77/ello/pulls/88":
			sha := "sha_page_100"
			if forcePushNewSHAMode.Load() {
				sha = "sha_new_222"
			}
			body := fmt.Sprintf(`{"number":88,"title":"Paginated PR","html_url":"https://github.com/LunaY77/ello/pull/88","state":"open","mergeable":true,"head":{"sha":%q},"base":{"ref":"dev"}}`, sha)
			return &http.Response{StatusCode: http.StatusOK, Header: headers, Body: io.NopCloser(bytes.NewBufferString(body))}, nil

		case "/repos/LunaY77/ello/commits/sha_page_100/check-runs":
			if truncateOverflowMode.Load() {
				if page == "6" {
					sawChecksPage6.Store(true)
				}
				headers.Set("Link", `<https://api.github.com/next>; rel="next"`)
				body, _ := json.Marshal(map[string]any{
					"total_count": 600,
					"check_runs":  makePassChecks(100, "huge"),
				})
				return &http.Response{StatusCode: http.StatusOK, Header: headers, Body: io.NopCloser(bytes.NewReader(body))}, nil
			}
			if page == "" || page == "1" {
				const etag = `"checks-88-p1"`
				headers.Set("ETag", etag)
				headers.Set("Link", `<https://api.github.com/next>; rel="next"`)
				if req.Header.Get("If-None-Match") == etag {
					checksPage1NotMod.Add(1)
					return &http.Response{StatusCode: http.StatusNotModified, Header: headers, Body: io.NopCloser(bytes.NewReader(nil))}, nil
				}
				body, _ := json.Marshal(map[string]any{
					"total_count": 102,
					"check_runs":  makePassChecks(100, "p1-pass"),
				})
				return &http.Response{StatusCode: http.StatusOK, Header: headers, Body: io.NopCloser(bytes.NewReader(body))}, nil
			}
			if page == "2" {
				sawPage2Checks.Store(true)
				body, _ := json.Marshal(map[string]any{
					"total_count": 102,
					"check_runs": []map[string]any{
						{"name": "p2-pass", "status": "completed", "conclusion": "success"},
						{
							"name":        "page2-race-test",
							"status":      "completed",
							"conclusion":  "failure",
							"details_url": "https://github.com/LunaY77/ello/actions/runs/88/job/102",
							"output":      map[string]any{"title": "Race detected on page 2"},
						},
					},
				})
				return &http.Response{StatusCode: http.StatusOK, Header: headers, Body: io.NopCloser(bytes.NewReader(body))}, nil
			}
			return &http.Response{StatusCode: http.StatusOK, Header: headers, Body: io.NopCloser(bytes.NewBufferString(`{"total_count":102,"check_runs":[]}`))}, nil

		case "/repos/LunaY77/ello/commits/sha_new_222/check-runs":
			body := `{"total_count":1,"check_runs":[{"name":"unit-test","status":"completed","conclusion":"success"}]}`
			return &http.Response{StatusCode: http.StatusOK, Header: headers, Body: io.NopCloser(bytes.NewBufferString(body))}, nil

		case "/repos/LunaY77/ello/commits/sha_page_100/status",
			"/repos/LunaY77/ello/commits/sha_new_222/status":
			return &http.Response{StatusCode: http.StatusOK, Header: headers, Body: io.NopCloser(bytes.NewBufferString(`{"total_count":0,"statuses":[]}`))}, nil

		case "/repos/LunaY77/ello/pulls/88/reviews":
			if page == "" || page == "1" {
				const etag = `"reviews-88-p1"`
				headers.Set("ETag", etag)
				headers.Set("Link", `<https://api.github.com/next>; rel="next"`)
				if req.Header.Get("If-None-Match") == etag {
					reviewsPage1NotMod.Add(1)
					return &http.Response{StatusCode: http.StatusNotModified, Header: headers, Body: io.NopCloser(bytes.NewReader(nil))}, nil
				}
				revs := make([]map[string]any, 100)
				for i := range 100 {
					revs[i] = map[string]any{
						"id":    i + 1,
						"state": "COMMENTED",
						"body":  "comment",
						"user":  map[string]any{"id": i + 1, "login": fmt.Sprintf("user-%d", i+1)},
					}
				}
				body, _ := json.Marshal(revs)
				return &http.Response{StatusCode: http.StatusOK, Header: headers, Body: io.NopCloser(bytes.NewReader(body))}, nil
			}
			if page == "2" {
				sawPage2Reviews.Store(true)
				body := `[{"id":101,"state":"CHANGES_REQUESTED","body":"Fix page-2 lock ordering","html_url":"https://github.com/LunaY77/ello/pull/88#pullrequestreview-101","user":{"id":500,"login":"page2-reviewer"}}]`
				return &http.Response{StatusCode: http.StatusOK, Header: headers, Body: io.NopCloser(bytes.NewBufferString(body))}, nil
			}
			return &http.Response{StatusCode: http.StatusOK, Header: headers, Body: io.NopCloser(bytes.NewBufferString(`[]`))}, nil

		case "/graphql":
			rawReq, _ := io.ReadAll(req.Body)
			var gqlReq struct {
				Variables map[string]any `json:"variables"`
			}
			_ = json.Unmarshal(rawReq, &gqlReq)
			cur, _ := gqlReq.Variables["cursor"].(string)
			if cur == "" {
				resolvedNodes := make([]map[string]any, 100)
				for i := range 100 {
					resolvedNodes[i] = map[string]any{
						"isResolved": true,
						"path":       fmt.Sprintf("old_%d.go", i),
						"line":       1,
						"comments":   map[string]any{"nodes": []map[string]any{{"author": map[string]any{"login": "old"}, "body": "done", "url": "https://github.com/LunaY77/ello/pull/88#discussion_r1"}}},
					}
				}
				body, _ := json.Marshal(map[string]any{
					"data": map[string]any{
						"repository": map[string]any{
							"pullRequest": map[string]any{
								"reviewThreads": map[string]any{
									"pageInfo": map[string]any{"hasNextPage": true, "endCursor": "cur_p2"},
									"nodes":    resolvedNodes,
								},
							},
						},
					},
				})
				return &http.Response{StatusCode: http.StatusOK, Header: headers, Body: io.NopCloser(bytes.NewReader(body))}, nil
			}
			if cur == "cur_p2" {
				sawGraphQLCursor.Store(true)
				body := `{"data":{"repository":{"pullRequest":{"reviewThreads":{"pageInfo":{"hasNextPage":false,"endCursor":null},"nodes":[{"isResolved":false,"path":"pkg/page2.go","line":88,"comments":{"nodes":[{"author":{"login":"thread-reviewer"},"body":"Unresolved on page 2","url":"https://github.com/LunaY77/ello/pull/88#discussion_r8802"}]}}]}}}}}`
				return &http.Response{StatusCode: http.StatusOK, Header: headers, Body: io.NopCloser(bytes.NewBufferString(body))}, nil
			}
			return &http.Response{StatusCode: http.StatusOK, Header: headers, Body: io.NopCloser(bytes.NewBufferString(`{"data":{"repository":{"pullRequest":{"reviewThreads":{"pageInfo":{"hasNextPage":false},"nodes":[]}}}}}`))}, nil

		default:
			return &http.Response{StatusCode: http.StatusNotFound, Header: headers, Body: io.NopCloser(bytes.NewBufferString(`{}`))}, nil
		}
	})

	ghClient := gh.NewGitHubHTTPClient(&http.Client{Transport: transport}, nil, nil)
	svc := gh.NewGitHubService(db, nil, ghClient, nil)

	// 1a. Prime ETag cache through ViewPRWithOptions (exactly like WatchPoller does)
	// before calling EnrichEventsForWakeup -> page-1 check-runs and reviews MUST hit 304!
	if _, err := svc.ViewPRWithOptions(ctx, gh.ViewPROptions{
		Ref:         "LunaY77/ello#88",
		DefaultHost: "github.com",
		AuthMode:    gh.GitHubAuthPAT,
		Secrets:     secrets,
		SecretRef:   &patRef,
	}); err != nil {
		t.Fatalf("ViewPRWithOptions: %v", err)
	}

	sha100 := "sha_page_100"
	ev := gh.NormalizedEvent{
		EventType: "github.ci_failed",
		Host:      "github.com",
		Owner:     "LunaY77",
		Repo:      "ello",
		Number:    88,
		Subject:   "LunaY77/ello#88",
		HeadSHA:   &sha100,
	}
	res := svc.EnrichEventsForWakeup(ctx, []gh.NormalizedEvent{ev}, gh.EnrichWakeupOptions{
		AuthMode:  gh.GitHubAuthPAT,
		Secrets:   secrets,
		SecretRef: &patRef,
	})
	w := res[0].Wakeup
	if w == nil {
		t.Fatalf("expected non-nil WakeupContext")
	}
	if !sawPage2Checks.Load() || !sawPage2Reviews.Load() || !sawGraphQLCursor.Load() {
		t.Fatalf("expected bounded pagination across all 3 APIs: checksP2=%v reviewsP2=%v gqlCursor=%v",
			sawPage2Checks.Load(), sawPage2Reviews.Load(), sawGraphQLCursor.Load())
	}
	if checksPage1NotMod.Load() < 1 || reviewsPage1NotMod.Load() < 1 {
		t.Fatalf("expected ETag 304 cache reuse between ViewPRWithOptions and EnrichEventsForWakeup: checks304=%d reviews304=%d",
			checksPage1NotMod.Load(), reviewsPage1NotMod.Load())
	}
	if w.PartialDegraded {
		t.Fatalf("expected PartialDegraded=false when all pages fit within cap, got true")
	}
	if len(w.FailedChecks) != 1 || w.FailedChecks[0].Name != "page2-race-test" {
		t.Fatalf("expected page-2 failing check 'page2-race-test', got %+v", w.FailedChecks)
	}
	foundPage2Review, foundPage2Thread := false, false
	for _, r := range w.Reviews {
		if r.Author == "page2-reviewer" && r.State == "CHANGES_REQUESTED" {
			foundPage2Review = true
		}
		if r.Location == "pkg/page2.go:88" && r.State == "UNRESOLVED_THREAD" {
			foundPage2Thread = true
		}
	}
	if !foundPage2Review || !foundPage2Thread {
		t.Fatalf("expected both page-2 CHANGES_REQUESTED review and page-2 GraphQL thread, got %+v", w.Reviews)
	}

	// 1b. Reaching maxWakeupPages (5) with more pages remaining stops at page 5 and sets PartialDegraded=true.
	truncateOverflowMode.Store(true)
	ghClient2 := gh.NewGitHubHTTPClient(&http.Client{Transport: transport}, nil, nil)
	svc2 := gh.NewGitHubService(db, nil, ghClient2, nil)
	resTrunc := svc2.EnrichEventsForWakeup(ctx, []gh.NormalizedEvent{ev}, gh.EnrichWakeupOptions{
		AuthMode:  gh.GitHubAuthPAT,
		Secrets:   secrets,
		SecretRef: &patRef,
	})
	if sawChecksPage6.Load() {
		t.Fatalf("pagination must stop at maxWakeupPages=5 and never fetch page 6")
	}
	if resTrunc[0].Wakeup == nil || !resTrunc[0].Wakeup.PartialDegraded {
		t.Fatalf("expected PartialDegraded=true when hitting maxWakeupPages with remaining pages, got %+v", resTrunc[0].Wakeup)
	}

	// 2. P1-7: Force-push stale-SHA isolation. Old failing check on sha_old_111 arrives after
	// PR already force-pushed to green sha_new_222 -> old failure must NOT pollute sha_new_222!
	truncateOverflowMode.Store(false)
	forcePushNewSHAMode.Store(true)
	shaOld := "sha_old_111"
	staleEv := gh.NormalizedEvent{
		EventType: "github.ci_failed",
		Host:      "github.com",
		Owner:     "LunaY77",
		Repo:      "ello",
		Number:    88,
		Subject:   "LunaY77/ello#88",
		HeadSHA:   &shaOld,
		URL:       "https://github.com/LunaY77/ello/actions/runs/77/job/1",
		Extra: map[string]string{
			"check_name": "unit-test",
			"conclusion": "failure",
		},
	}
	resStale := svc2.EnrichEventsForWakeup(ctx, []gh.NormalizedEvent{staleEv}, gh.EnrichWakeupOptions{
		AuthMode:  gh.GitHubAuthPAT,
		Secrets:   secrets,
		SecretRef: &patRef,
	})
	sw := resStale[0].Wakeup
	if sw == nil || sw.PR.HeadSHA != "sha_new_222" {
		t.Fatalf("expected authoritative PR.HeadSHA=sha_new_222, got %+v", sw)
	}
	if !sw.StaleEventSHA || sw.EventHeadSHA != "sha_old_111" {
		t.Fatalf("expected StaleEventSHA=true and EventHeadSHA=sha_old_111, got %+v", sw)
	}
	if len(sw.FailedChecks) != 0 {
		t.Fatalf("stale sha_old_111 failure must NOT be mixed into green sha_new_222 FailedChecks, got %+v", sw.FailedChecks)
	}
}
