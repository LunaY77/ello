package session_test

import (
	"bufio"
	"context"
	"net"
	"net/http"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/network/standard"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	sessionhandler "github.com/LunaY77/ello/server/biz/handler/session"
	"github.com/LunaY77/ello/server/biz/middleware"
	"github.com/LunaY77/ello/server/biz/pack"
	sessionrouter "github.com/LunaY77/ello/server/biz/router/session"
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
)

func readSessionSSEFrame(t *testing.T, br *bufio.Reader) (id, event, data string) {
	t.Helper()
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatalf("readSessionSSEFrame: %v", err)
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			if id != "" || event != "" || data != "" {
				return id, event, data
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		if v, ok := strings.CutPrefix(line, "id:"); ok {
			id = strings.TrimSpace(v)
		} else if v, ok := strings.CutPrefix(line, "event:"); ok {
			event = strings.TrimSpace(v)
		} else if v, ok := strings.CutPrefix(line, "data:"); ok {
			data = strings.TrimSpace(v)
		}
	}
}

// TestSessionSSEEmptyStreamImmediateConnectedHeaderAndFirstEvent verifies that
// GET /v1/sessions/:sid/stream on an empty session with the default 15s
// heartbeat flushes HTTP 200 OK headers and ": connected\n\n" promptly
// (well before the 15s heartbeat), never drops an event published right after
// onOpen, and releases its bus subscriber on shutdown.
func TestSessionSSEEmptyStreamImmediateConnectedHeaderAndFirstEvent(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	ensureSessionGoPoolPanicHandler()

	tmpDir := t.TempDir()
	db := dal.OpenMigratedMemoryDB(t)

	noSync := false
	store, err := journal.NewStore(journal.Options{
		BaseDir:     filepath.Join(tmpDir, "sessions"),
		SyncOnWrite: &noSync,
	})
	if err != nil {
		t.Fatalf("journal.NewStore: %v", err)
	}

	now := db.NowISO()
	botID := "bot_sse_fast"
	if err := db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		return nil, tx.Bot.WithContext(ctx).Create(&model.Bot{
			ID:                    botID,
			Name:                  "FastSSEBot",
			NameKey:               "fastssebot",
			Enabled:               1,
			DefaultHarnessID:      string(sse.HarnessClaude),
			DefaultPermissionMode: "accept_edits",
			DefaultEffort:         "medium",
			ComputerTarget:        "local",
			WhoCanAsk:             "owner_only",
			AllowedSkillsJSON:     "[]",
			PatrolConfigJSON:      "{}",
			MemTidyConfigJSON:     "{}",
			NotifyPrefsJSON:       "{}",
			Revision:              1,
			CreatedAt:             now,
			UpdatedAt:             now,
		})
	}); err != nil {
		t.Fatalf("seed bot: %v", err)
	}

	svc, err := sessionsvc.NewService(sessionsvc.Options{
		DB:           db,
		JournalStore: store,
		ElloHome:     tmpDir,
	})
	if err != nil {
		t.Fatalf("session.NewService: %v", err)
	}
	t.Cleanup(func() {
		svc.Close()
		svc.Bus().Close()
	})

	claudeID := sse.HarnessClaude
	sess, err := svc.CreateSession(ctx, sessionsvc.CreateRequest{
		BotID:     botID,
		HarnessID: &claudeID,
		Title:     "Empty Fast SSE Session",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen 127.0.0.1:0: %v", err)
	}
	addr := ln.Addr().String()

	handler := sessionhandler.NewHandler(svc)
	h := server.New(
		server.WithListener(ln),
		server.WithTransport(standard.NewTransporter),
		server.WithCustomBinder(pack.NewStrictBinder()),
		server.WithStreamBody(true),
		server.WithExitWaitTime(500*time.Millisecond),
	)
	h.Use(middleware.Recovery(), middleware.RequestID())
	sessionrouter.Register(h, handler)
	h.OnShutdown = append(h.OnShutdown, func(shutdownCtx context.Context) {
		handler.CancelAllStreams(shutdownCtx)
	})

	go func() {
		_ = h.Run()
	}()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		conn, dialErr := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if dialErr == nil {
			_ = conn.Close()
			break
		}
		runtime.Gosched()
	}
	t.Cleanup(func() {
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer shutCancel()
		_ = h.Shutdown(shutCtx)
	})

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/v1/sessions/"+sess.ID+"/stream", nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	client := &http.Client{}
	start := time.Now()
	resp, err := client.Do(req)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("GET /v1/sessions/:sid/stream: %v", err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if elapsed >= 5*time.Second {
		t.Fatalf("initial session SSE 200 OK header took %v, expected < 5s (well before 15s heartbeat)", elapsed)
	}

	br := bufio.NewReader(resp.Body)
	firstLine, err := br.ReadString('\n')
	if err != nil {
		t.Fatalf("read initial connected comment: %v", err)
	}
	if got := strings.TrimRight(firstLine, "\r\n"); !strings.HasPrefix(got, ":") || strings.TrimSpace(strings.TrimPrefix(got, ":")) != "connected" {
		t.Fatalf("first session SSE line = %q, want ':connected' or ': connected'", got)
	}

	// Publish immediately after receiving ": connected" to verify zero first-event loss.
	if _, err := svc.Bus().Publish(sess.ID, sse.EventTextDelta, sse.HarnessClaude, nil, struct {
		Delta string `json:"delta"`
	}{Delta: "first-token-after-open"}); err != nil {
		t.Fatalf("Publish first event: %v", err)
	}

	id, evType, data := readSessionSSEFrame(t, br)
	if id != "1" || evType != string(sse.EventTextDelta) || !strings.Contains(data, "first-token-after-open") {
		t.Fatalf("unexpected first session SSE frame: id=%q event=%q data=%q", id, evType, data)
	}

	// Cancel streams and verify zero subscriber leak.
	handler.CancelAllStreams(ctx)
	if got := svc.Bus().SubscriberCount(sess.ID); got != 0 {
		t.Fatalf("SubscriberCount = %d after CancelAllStreams, want 0", got)
	}
}
