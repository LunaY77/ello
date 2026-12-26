package github_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/connector/github"
)

type stubCmdRunner struct{}

func (stubCmdRunner) Run(_ context.Context, _ []string, _ []string, _ time.Duration) (github.CommandResult, error) {
	return github.CommandResult{Stdout: "gho_test_token\n", ExitCode: 0}, nil
}

type roundTripFunc func(req *http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestViewPRCacheHitDoesNotIncrementRateLimitUsed(t *testing.T) {
	ctx := context.Background()
	pair, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = pair.Close() })

	var apiUsed atomic.Int32
	apiUsed.Store(10)
	var checkRunsRevision atomic.Int32
	checkRunsRevision.Store(1)

	makeHeaders := func(etag string, spend bool) http.Header {
		if spend {
			apiUsed.Add(1)
		}
		used := int(apiUsed.Load())
		h := make(http.Header)
		h.Set("Content-Type", "application/json")
		h.Set("X-RateLimit-Limit", "5000")
		h.Set("X-RateLimit-Used", strconv.Itoa(used))
		h.Set("X-RateLimit-Remaining", strconv.Itoa(5000-used))
		h.Set("X-RateLimit-Reset", "1900000000")
		if etag != "" {
			h.Set("ETag", etag)
		}
		return h
	}

	httpClient := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch req.URL.Path {
			case "/repos/LunaY77/ello/pulls/99":
				if req.Header.Get("If-None-Match") == `"etag-pr-99"` {
					return &http.Response{StatusCode: http.StatusNotModified, Header: makeHeaders(`"etag-pr-99"`, false), Body: io.NopCloser(bytes.NewReader(nil))}, nil
				}
				body := `{"number":99,"title":"Cache Test","html_url":"https://github.com/LunaY77/ello/pull/99","state":"open","mergeable":true,"head":{"sha":"abc123"},"base":{"ref":"dev"}}`
				return &http.Response{StatusCode: http.StatusOK, Header: makeHeaders(`"etag-pr-99"`, true), Body: io.NopCloser(bytes.NewBufferString(body))}, nil
			case "/repos/LunaY77/ello/commits/abc123/check-runs":
				curETag := `"etag-chk-v` + strconv.Itoa(int(checkRunsRevision.Load())) + `"`
				if req.Header.Get("If-None-Match") == curETag {
					return &http.Response{StatusCode: http.StatusNotModified, Header: makeHeaders(curETag, false), Body: io.NopCloser(bytes.NewReader(nil))}, nil
				}
				body := `{"check_runs":[{"status":"completed","conclusion":"success"}]}`
				return &http.Response{StatusCode: http.StatusOK, Header: makeHeaders(curETag, true), Body: io.NopCloser(bytes.NewBufferString(body))}, nil
			case "/repos/LunaY77/ello/pulls/99/reviews":
				if req.Header.Get("If-None-Match") == `"etag-rev-99"` {
					return &http.Response{StatusCode: http.StatusNotModified, Header: makeHeaders(`"etag-rev-99"`, false), Body: io.NopCloser(bytes.NewReader(nil))}, nil
				}
				return &http.Response{StatusCode: http.StatusOK, Header: makeHeaders(`"etag-rev-99"`, true), Body: io.NopCloser(bytes.NewBufferString(`[]`))}, nil
			default:
				return &http.Response{StatusCode: http.StatusNotFound, Header: http.Header{}, Body: io.NopCloser(bytes.NewBufferString(`{}`))}, nil
			}
		}),
	}

	authSvc := github.NewGhAuthService(stubCmdRunner{}, httpClient, pair.Now)
	ghClient := github.NewGitHubHTTPClient(httpClient, github.NewGitHubRateLimitTracker(50, pair.Now), nil)
	svc := github.NewGitHubService(pair, authSvc, ghClient, nil)

	// 1. Cold fetch: 3 upstream GETs -> spend=3, not_modified=false, used=13.
	var changeEvents atomic.Int32
	pair.SetOnCommittedChange(func(ev *model.ChangeEvent) {
		if ev != nil && ev.Entity == "github_snapshot" {
			changeEvents.Add(1)
		}
	})

	res1, err := svc.ViewPR(ctx, "LunaY77/ello#99", "github.com", false)
	if err != nil {
		t.Fatalf("ViewPR #1: %v", err)
	}
	if res1.NotModified || res1.Spend != 3 || res1.RateLimit.Used != 13 {
		t.Fatalf("ViewPR #1 = not_modified=%v spend=%d used=%d, want false/3/13", res1.NotModified, res1.Spend, res1.RateLimit.Used)
	}
	if got := changeEvents.Load(); got != 1 {
		t.Fatalf("changeEvents after cold fetch = %d, want 1", got)
	}
	snap1, err := pair.ReaderQuery.GitHubObjectSnapshot.WithContext(ctx).First()
	if err != nil {
		t.Fatalf("read snapshot #1: %v", err)
	}

	// 2. Full 3-way ETag hit: 0 upstream quota spent AND 0 DB writes / 0 change_events.
	res2, err := svc.ViewPR(ctx, "LunaY77/ello#99", "github.com", false)
	if err != nil {
		t.Fatalf("ViewPR #2: %v", err)
	}
	if !res2.NotModified || res2.Spend != 0 || res2.RateLimit.Used != 13 {
		t.Fatalf("ViewPR #2 = not_modified=%v spend=%d used=%d, want true/0/13", res2.NotModified, res2.Spend, res2.RateLimit.Used)
	}
	if got := changeEvents.Load(); got != 1 {
		t.Fatalf("changeEvents after 3-way 304 = %d, want 1 (zero DB write/broadcast on 304)", got)
	}
	snap2, err := pair.ReaderQuery.GitHubObjectSnapshot.WithContext(ctx).First()
	if err != nil {
		t.Fatalf("read snapshot #2: %v", err)
	}
	if snap2.UpdatedAt != snap1.UpdatedAt || snap2.SyncedAt != snap1.SyncedAt {
		t.Fatalf("3-way 304 unexpectedly rewrote snapshot timestamps: before=(%s,%s) after=(%s,%s)",
			snap1.UpdatedAt, snap1.SyncedAt, snap2.UpdatedAt, snap2.SyncedAt)
	}

	// 3. Partial 200 (only check-runs changed): spend=1, not_modified=false, used=14, triggers 1 DB update.
	checkRunsRevision.Store(2)
	res3, err := svc.ViewPR(ctx, "LunaY77/ello#99", "github.com", false)
	if err != nil {
		t.Fatalf("ViewPR #3: %v", err)
	}
	if res3.NotModified || res3.Spend != 1 || res3.RateLimit.Used != 14 {
		t.Fatalf("ViewPR #3 = not_modified=%v spend=%d used=%d, want false/1/14", res3.NotModified, res3.Spend, res3.RateLimit.Used)
	}
	if got := changeEvents.Load(); got != 2 {
		t.Fatalf("changeEvents after partial 200 update = %d, want 2", got)
	}
}
