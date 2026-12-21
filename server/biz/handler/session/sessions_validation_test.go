package session_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	sessionhandler "github.com/LunaY77/ello/server/biz/handler/session"
	"github.com/LunaY77/ello/server/biz/pack"
	sessionrouter "github.com/LunaY77/ello/server/biz/router/session"
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
)

func TestCreateSessionRejectsInvalidSessionKindWith422(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("USERPROFILE", tmpDir)

	db, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	store, err := journal.NewStore(journal.Options{BaseDir: filepath.Join(tmpDir, "sessions")})
	if err != nil {
		t.Fatalf("journal.NewStore: %v", err)
	}

	now := db.NowISO()
	const botID = "bot_sess_kind_1"
	if err := db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		return nil, tx.Bot.WithContext(ctx).Create(&model.Bot{
			ID:               botID,
			Name:             "KindCheckBot",
			NameKey:          "kindcheckbot",
			Enabled:          1,
			DefaultHarnessID: "native",
			Revision:         1,
			CreatedAt:        now,
			UpdatedAt:        now,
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
	defer svc.Bus().Close()

	srv := server.New(server.WithCustomBinder(pack.NewStrictBinder()))
	sessionrouter.Register(srv, sessionhandler.NewHandler(svc))

	postCreate := func(payload map[string]any) *ut.ResponseRecorder {
		raw, _ := json.Marshal(payload)
		return ut.PerformRequest(srv.Engine, http.MethodPost, "/v1/sessions",
			&ut.Body{Body: bytes.NewReader(raw), Len: len(raw)},
			ut.Header{Key: "Content-Type", Value: "application/json"},
		)
	}

	// 1. Invalid session_kind must return HTTP 422 VALIDATION_ERROR listing allowed values (never SQLite 500).
	recBad := postCreate(map[string]any{
		"bot_id":       botID,
		"session_kind": "totally_invalid",
		"title":        "Bad kind",
	})
	if recBad.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid session_kind status = %d, want 422 (body=%s)", recBad.Code, recBad.Body.String())
	}
	bodyStr := recBad.Body.String()
	for _, want := range []string{"VALIDATION_ERROR", "home", "project", "btw", "delegation", "workflow"} {
		if !strings.Contains(bodyStr, want) {
			t.Fatalf("422 response missing %q: %s", want, bodyStr)
		}
	}

	// 2. Valid session_kind succeeds with HTTP 201 Created.
	recGood := postCreate(map[string]any{
		"bot_id":       botID,
		"session_kind": "btw",
		"title":        "Valid btw session",
	})
	if recGood.Code != http.StatusCreated {
		t.Fatalf("valid session_kind status = %d, want 201 (body=%s)", recGood.Code, recGood.Body.String())
	}
}
