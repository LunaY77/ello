package github_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/connector/core"
	"github.com/LunaY77/ello/server/biz/service/connector/github"
)

func TestWatchPRBotNameDedupeAndOnDemandETagPoller(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	db, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	now := time.Date(2026, 12, 20, 2, 0, 0, 0, time.UTC)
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
		if bErr := tx.Bot.WithContext(ctx).Create(&model.Bot{
			ID:               "bot_watch_1",
			Name:             "LeadWatcher",
			NameKey:          "leadwatcher",
			DefaultHarnessID: "native",
			Enabled:          1,
			Revision:         1,
			CreatedAt:        nowISO,
			UpdatedAt:        nowISO,
		}); bErr != nil {
			return nil, bErr
		}
		return nil, tx.Session.WithContext(ctx).Create(&model.Session{
			ID:          "sess_watch_1",
			BotID:       "bot_watch_1",
			SessionKind: "home",
			Title:       "Watch Session",
			HarnessID:   "native",
			Revision:    1,
			CreatedAt:   nowISO,
			UpdatedAt:   nowISO,
		})
	}); err != nil {
		t.Fatalf("seed bot and session: %v", err)
	}

	var (
		httpCalls    atomic.Int32
		sawETag304   atomic.Bool
		ciConclusion atomic.Value
	)
	ciConclusion.Store("in_progress")

	apiHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		httpCalls.Add(1)
		w.Header().Set("X-RateLimit-Limit", "5000")
		w.Header().Set("X-RateLimit-Remaining", "4999")
		w.Header().Set("X-RateLimit-Used", "1")

		switch r.URL.Path {
		case "/repos/LunaY77/ello/pulls/327":
			const prETag = `"etag-pr-327-v1"`
			if r.Header.Get("If-None-Match") == prETag {
				sawETag304.Store(true)
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("ETag", prETag)
			_, _ = w.Write([]byte(`{"number":327,"title":"Fix orchestrate","html_url":"https://github.com/LunaY77/ello/pull/327","state":"open","mergeable":true,"mergeable_state":"clean","head":{"sha":"sha327"},"base":{"ref":"dev"}}`))
		case "/repos/LunaY77/ello/commits/sha327/check-runs":
			mode, _ := ciConclusion.Load().(string)
			etag := `"etag-ci-` + mode + `"`
			if r.Header.Get("If-None-Match") == etag {
				sawETag304.Store(true)
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("ETag", etag)
			if mode == "success" {
				_, _ = w.Write([]byte(`{"check_runs":[{"status":"completed","conclusion":"success"}]}`))
			} else {
				_, _ = w.Write([]byte(`{"check_runs":[{"status":"in_progress","conclusion":""}]}`))
			}
		case "/repos/LunaY77/ello/pulls/327/reviews":
			const revETag = `"etag-rev-327-v1"`
			if r.Header.Get("If-None-Match") == revETag {
				sawETag304.Store(true)
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("ETag", revETag)
			_, _ = w.Write([]byte(`[]`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	vault, err := core.NewAESGCMVault(db, []byte("gh-poller-test-master-key"))
	if err != nil {
		t.Fatalf("NewAESGCMVault: %v", err)
	}
	secrets, err := core.NewPluggableSecretStore(vault)
	if err != nil {
		t.Fatalf("NewPluggableSecretStore: %v", err)
	}
	patRef, err := secrets.Put(ctx, "gh_poller:pat", "ghp_test_token_123456")
	if err != nil {
		t.Fatalf("secrets.Put: %v", err)
	}

	const hostAddr = "github.com"
	tracker := github.NewGitHubRateLimitTracker(100, clock)
	ghHTTP := github.NewGitHubHTTPClient(&http.Client{
		Transport: rtFunc(func(req *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			apiHandler.ServeHTTP(rec, req)
			return rec.Result(), nil
		}),
	}, tracker, nil)
	ghSvc := github.NewGitHubService(db, nil, ghHTTP, nil)

	var (
		evMu   sync.Mutex
		events []github.NormalizedEvent
	)
	poller := github.NewWatchPoller(ghSvc, github.WatchPollerConfig{
		Host:                 hostAddr,
		AuthMode:             github.GitHubAuthPAT,
		Secrets:              secrets,
		SecretRef:            &patRef,
		MinInterval:          15 * time.Second,
		MaxInterval:          60 * time.Second,
		IdleCheckInterval:    5 * time.Second,
		WebhookFreshDuration: 2 * time.Minute,
		Clock:                clock,
		OnEvent: func(_ context.Context, ev github.NormalizedEvent) error {
			evMu.Lock()
			events = append(events, ev)
			evMu.Unlock()
			return nil
		},
	})

	// 1. Zero armed watches -> ZERO outbound HTTP calls.
	poller.PollOnce(ctx)
	if got := httpCalls.Load(); got != 0 {
		t.Fatalf("expected 0 HTTP calls with no armed watches, got %d", got)
	}

	// 2. WatchPR accepts @BotName and deduplicates identical armed watches.
	sessID := "sess_watch_1"
	w1, err := ghSvc.WatchPR(ctx, github.WatchPRInput{
		Subject:        "LunaY77/ello#327",
		BotID:          "@LeadWatcher",
		SessionID:      &sessID,
		Host:           hostAddr,
		TimeoutSeconds: 3600,
		FixAttempt:     1,
		MaxFix:         2,
	})
	if err != nil {
		t.Fatalf("WatchPR by @BotName: %v", err)
	}
	if w1.OwnerBotID != "bot_watch_1" {
		t.Fatalf("OwnerBotID = %q, want bot_watch_1", w1.OwnerBotID)
	}
	w2, err := ghSvc.WatchPR(ctx, github.WatchPRInput{
		Subject:        "LunaY77/ello#327",
		BotID:          "LeadWatcher",
		SessionID:      &sessID,
		Host:           hostAddr,
		TimeoutSeconds: 7200,
		FixAttempt:     2,
		MaxFix:         2,
	})
	if err != nil {
		t.Fatalf("WatchPR duplicate refresh: %v", err)
	}
	if w2.WaitID != w1.WaitID {
		t.Fatalf("expected idempotent deduplication to reuse wait_id %q, got %q", w1.WaitID, w2.WaitID)
	}

	// 3. Active webhook push suppresses polling completely.
	ghSvc.RecordWebhookDelivery(hostAddr, "LunaY77/ello#327", clock())
	poller.PollOnce(ctx)
	if got := httpCalls.Load(); got != 0 {
		t.Fatalf("expected 0 HTTP calls while recent webhook is active, got %d", got)
	}

	// 4. Advance past webhook freshness window -> first poll populates ETag cache (CI still pending -> 0 events).
	advanceClock(3 * time.Minute)
	delay1 := poller.PollOnce(ctx)
	if httpCalls.Load() == 0 {
		t.Fatal("expected HTTP poll after webhook freshness window elapsed")
	}
	if delay1 != 15*time.Second {
		t.Fatalf("initial poll delay = %s, want 15s", delay1)
	}
	evMu.Lock()
	if len(events) != 0 {
		t.Fatalf("expected 0 events while PR is open+pending, got %+v", events)
	}
	evMu.Unlock()

	// 5. Second poll after 15s hits ETag 304 Not Modified and backs off to 30s.
	advanceClock(15 * time.Second)
	delay2 := poller.PollOnce(ctx)
	if !sawETag304.Load() {
		t.Fatal("expected If-None-Match ETag 304 revalidation on second poll")
	}
	if delay2 != 30*time.Second {
		t.Fatalf("unchanged poll backoff delay = %s, want 30s", delay2)
	}

	// 6. CI transitions to passed -> next poll after 30s synthesizes github.ci_passed!
	ciConclusion.Store("success")
	advanceClock(30 * time.Second)
	delay3 := poller.PollOnce(ctx)
	if delay3 != 15*time.Second {
		t.Fatalf("changed poll delay = %s, want reset to 15s", delay3)
	}
	evMu.Lock()
	gotEvents := append([]github.NormalizedEvent(nil), events...)
	evMu.Unlock()
	if len(gotEvents) != 1 || gotEvents[0].EventType != "github.ci_passed" || gotEvents[0].Subject != "LunaY77/ello#327" || gotEvents[0].Source != "polling" {
		t.Fatalf("expected synthesized github.ci_passed polling event, got %+v", gotEvents)
	}

	// 7. Local fallback poller backs off whenever a non-fallback connector poller
	// is actively running for the same host, preventing duplicate API traffic.
	connPoller := github.NewWatchPoller(ghSvc, github.WatchPollerConfig{
		Host:              hostAddr,
		AuthMode:          github.GitHubAuthPAT,
		Secrets:           secrets,
		SecretRef:         &patRef,
		MinInterval:       10 * time.Minute,
		MaxInterval:       10 * time.Minute,
		IdleCheckInterval: 10 * time.Minute,
		Clock:             clock,
	})
	connPoller.Start(ctx)
	t.Cleanup(connPoller.Stop)
	fallbackPoller := github.NewWatchPoller(ghSvc, github.WatchPollerConfig{
		Host:              hostAddr,
		AuthMode:          github.GitHubAuthPAT,
		Secrets:           secrets,
		SecretRef:         &patRef,
		IsLocalFallback:   true,
		MinInterval:       15 * time.Second,
		MaxInterval:       60 * time.Second,
		IdleCheckInterval: 5 * time.Second,
		Clock:             clock,
	})
	callsBeforeFallback := httpCalls.Load()
	advanceClock(1 * time.Minute)
	fallbackPoller.PollOnce(ctx)
	if got := httpCalls.Load(); got != callsBeforeFallback {
		t.Fatalf("expected local fallback poller to back off while connector poller is active (calls %d -> %d)", callsBeforeFallback, got)
	}
	connPoller.Stop()
	advanceClock(1 * time.Minute)
	fallbackPoller.PollOnce(ctx)
	if got := httpCalls.Load(); got <= callsBeforeFallback {
		t.Fatalf("expected local fallback poller to resume after connector poller stopped (calls %d -> %d)", callsBeforeFallback, got)
	}
}
