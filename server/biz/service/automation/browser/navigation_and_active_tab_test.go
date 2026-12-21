package browser

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/pkg/errno"
)

func TestValidateNavigationURLFileRefusalIncludesLoopbackHTTPAlternativeHint(t *testing.T) {
	t.Parallel()

	// 1. No workspace roots configured (unbound session).
	errNoRoots := ValidateNavigationURL("file:///tmp/demo.html", nil, false)
	if !errors.Is(errNoRoots, errno.PathAccessDenied) {
		t.Fatalf("expected PathAccessDenied with no roots, got %v", errNoRoots)
	}
	var enoNoRoots errno.ErrNo
	if !errors.As(errNoRoots, &enoNoRoots) {
		t.Fatalf("expected errno.ErrNo, got %T", errNoRoots)
	}
	if !strings.Contains(enoNoRoots.Message, "127.0.0.1") || !strings.Contains(enoNoRoots.Message, "http.server") {
		t.Fatalf("expected 127.0.0.1 HTTP alternative in message, got %q", enoNoRoots.Message)
	}
	if !strings.Contains(enoNoRoots.Details["usage_hint"], "127.0.0.1") || !strings.Contains(enoNoRoots.Details["usage_hint"], "http.server") {
		t.Fatalf("expected 127.0.0.1 HTTP alternative in details.usage_hint, got %+v", enoNoRoots.Details)
	}

	// 2. file:// path outside configured workspace root.
	allowedRoot := t.TempDir()
	outsideRoot := t.TempDir()
	outsideFile := filepath.Join(outsideRoot, "outside.html")
	outsideURI := "file://" + filepath.ToSlash(outsideFile)
	if !strings.HasPrefix(outsideURI, "file:///") {
		outsideURI = "file:///" + strings.TrimPrefix(filepath.ToSlash(outsideFile), "/")
	}
	errOutside := ValidateNavigationURL(outsideURI, []string{allowedRoot}, false)
	if !errors.Is(errOutside, errno.PathAccessDenied) {
		t.Fatalf("expected PathAccessDenied for outside root, got %v", errOutside)
	}
	var enoOutside errno.ErrNo
	if !errors.As(errOutside, &enoOutside) {
		t.Fatalf("expected errno.ErrNo, got %T", errOutside)
	}
	if !strings.Contains(enoOutside.Message, "127.0.0.1") || !strings.Contains(enoOutside.Details["usage_hint"], "127.0.0.1") {
		t.Fatalf("expected 127.0.0.1 HTTP alternative in outside-root error, got msg=%q details=%+v", enoOutside.Message, enoOutside.Details)
	}
}

func TestResolveLatestOpenTabForSession(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	db, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	svc, err := NewBrowserService(ServiceConfig{DB: db})
	if err != nil {
		t.Fatalf("NewBrowserService: %v", err)
	}
	if err := svc.EnsureDefaultProfile(ctx); err != nil {
		t.Fatalf("EnsureDefaultProfile: %v", err)
	}

	// 1. No open tabs for sess_empty -> INVALID_REQUEST with ello browser open hint.
	_, err = svc.ResolveLatestOpenTabForSession(ctx, "sess_empty")
	if !errors.Is(err, errno.InvalidRequest) {
		t.Fatalf("expected InvalidRequest when session has no open tabs, got %v", err)
	}
	var eno errno.ErrNo
	if !errors.As(err, &eno) || !strings.Contains(eno.Details["usage_hint"], "ello browser open --url") {
		t.Fatalf("expected usage_hint mentioning 'ello browser open --url', got %+v", err)
	}

	// 2. Open two tabs in sess_a and one in sess_b; updating tab1 bumps its last_active_at so it becomes latest.
	sessA := "sess_active_a"
	sessB := "sess_active_b"
	now := db.NowISO()
	for _, actor := range []struct {
		botID, name, key, sessID string
	}{
		{"bot_a", "BrowserA", "browsera", sessA},
		{"bot_b", "BrowserB", "browserb", sessB},
	} {
		if err := db.WriterQuery.Bot.WithContext(ctx).Create(&model.Bot{
			ID:                    actor.botID,
			Name:                  actor.name,
			NameKey:               actor.key,
			Role:                  "Tester",
			DefaultHarnessID:      "native",
			DefaultEffort:         "medium",
			DefaultPermissionMode: "full_access",
			ComputerTarget:        "local",
			WhoCanAsk:             "owner_only",
			Enabled:               1,
			Revision:              1,
			CreatedAt:             now,
			UpdatedAt:             now,
		}); err != nil {
			t.Fatalf("seed bot %s: %v", actor.botID, err)
		}
		if err := db.WriterQuery.Session.WithContext(ctx).Create(&model.Session{
			ID:          actor.sessID,
			SessionKind: "home",
			BotID:       actor.botID,
			HarnessID:   "native",
			Title:       actor.name + " Home",
			Revision:    1,
			CreatedAt:   now,
			UpdatedAt:   now,
		}); err != nil {
			t.Fatalf("seed session %s: %v", actor.sessID, err)
		}
	}
	tab1, err := svc.CreateTab(ctx, CreateTabInput{
		ProfileID: DefaultProfileID,
		SessionID: &sessA,
		URL:       "http://127.0.0.1:8081/one",
		OpenedBy:  "bot:bot_a",
	})
	if err != nil {
		t.Fatalf("CreateTab tab1: %v", err)
	}
	tab2, err := svc.CreateTab(ctx, CreateTabInput{
		ProfileID: DefaultProfileID,
		SessionID: &sessA,
		URL:       "http://127.0.0.1:8081/two",
		OpenedBy:  "bot:bot_a",
	})
	if err != nil {
		t.Fatalf("CreateTab tab2: %v", err)
	}
	if _, err := svc.CreateTab(ctx, CreateTabInput{
		ProfileID: DefaultProfileID,
		SessionID: &sessB,
		URL:       "http://127.0.0.1:8081/other",
		OpenedBy:  "bot:bot_b",
	}); err != nil {
		t.Fatalf("CreateTab tabB: %v", err)
	}

	// Force tab2 strictly newer using past UTC timestamps.
	if err := db.WriterDB.Exec("UPDATE browser_tabs SET last_active_at = ? WHERE id = ?", "2025-01-01T10:00:01Z", tab1.BrowserTabID).Error; err != nil {
		t.Fatalf("set tab1 ts: %v", err)
	}
	if err := db.WriterDB.Exec("UPDATE browser_tabs SET last_active_at = ? WHERE id = ?", "2025-01-01T10:00:02Z", tab2.BrowserTabID).Error; err != nil {
		t.Fatalf("set tab2 ts: %v", err)
	}
	got, err := svc.ResolveLatestOpenTabForSession(ctx, sessA)
	if err != nil || got != tab2.BrowserTabID {
		t.Fatalf("ResolveLatestOpenTabForSession = (%q, %v), want %q", got, err, tab2.BrowserTabID)
	}

	// Closing tab2 falls back cleanly to tab1.
	if err := svc.CloseTab(ctx, tab2.BrowserTabID, "bot:bot_a", false); err != nil {
		t.Fatalf("CloseTab tab2: %v", err)
	}
	got, err = svc.ResolveLatestOpenTabForSession(ctx, sessA)
	if err != nil || got != tab1.BrowserTabID {
		t.Fatalf("ResolveLatestOpenTabForSession after closing tab2 = (%q, %v), want %q", got, err, tab1.BrowserTabID)
	}
}
