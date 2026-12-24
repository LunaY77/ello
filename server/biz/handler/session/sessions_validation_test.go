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

func TestCreateAndPatchSessionRejectInvalidPermissionModeOverrideWith422(t *testing.T) {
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
	const botID = "bot_sess_perm_1"
	if err := db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		return nil, tx.Bot.WithContext(ctx).Create(&model.Bot{
			ID:               botID,
			Name:             "PermCheckBot",
			NameKey:          "permcheckbot",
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

	doJSON := func(method, path string, payload map[string]any) *ut.ResponseRecorder {
		raw, _ := json.Marshal(payload)
		return ut.PerformRequest(srv.Engine, method, path,
			&ut.Body{Body: bytes.NewReader(raw), Len: len(raw)},
			ut.Header{Key: "Content-Type", Value: "application/json"},
		)
	}

	// 1. POST /v1/sessions rejects invalid permission_mode_override (e.g. "default") with 422 VALIDATION_ERROR.
	recBadCreate := doJSON(http.MethodPost, "/v1/sessions", map[string]any{
		"bot_id":                   botID,
		"session_kind":             "btw",
		"title":                    "Invalid perm mode",
		"permission_mode_override": "default",
	})
	if recBadCreate.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid create permission_mode_override status = %d, want 422 (body=%s)", recBadCreate.Code, recBadCreate.Body.String())
	}
	badCreateBody := recBadCreate.Body.String()
	for _, want := range []string{"VALIDATION_ERROR", "permission_mode_override", "ask", "accept_edits", "smart_auto", "full_access"} {
		if !strings.Contains(badCreateBody, want) {
			t.Fatalf("422 create response missing %q: %s", want, badCreateBody)
		}
	}

	// 2. POST /v1/sessions accepts valid concrete mode and "inherit" (normalized to nil).
	recGoodCreate := doJSON(http.MethodPost, "/v1/sessions", map[string]any{
		"bot_id":                   botID,
		"session_kind":             "btw",
		"title":                    "Valid perm mode",
		"permission_mode_override": "smart_auto",
	})
	if recGoodCreate.Code != http.StatusCreated {
		t.Fatalf("valid create permission_mode_override status = %d, want 201 (body=%s)", recGoodCreate.Code, recGoodCreate.Body.String())
	}
	var created struct {
		ID       string `json:"id"`
		Revision int64  `json:"revision"`
	}
	if err := json.Unmarshal(recGoodCreate.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal created session: %v", err)
	}

	recInheritCreate := doJSON(http.MethodPost, "/v1/sessions", map[string]any{
		"bot_id":                   botID,
		"session_kind":             "btw",
		"title":                    "Inherit perm mode",
		"permission_mode_override": "inherit",
	})
	if recInheritCreate.Code != http.StatusCreated {
		t.Fatalf("inherit create permission_mode_override status = %d, want 201 (body=%s)", recInheritCreate.Code, recInheritCreate.Body.String())
	}

	// 3. PATCH /v1/sessions/:sid also rejects invalid permission_mode_override with 422 VALIDATION_ERROR.
	recBadPatch := doJSON(http.MethodPatch, "/v1/sessions/"+created.ID, map[string]any{
		"expected_revision":        created.Revision,
		"permission_mode_override": "default",
	})
	if recBadPatch.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid patch permission_mode_override status = %d, want 422 (body=%s)", recBadPatch.Code, recBadPatch.Body.String())
	}
	if !strings.Contains(recBadPatch.Body.String(), "VALIDATION_ERROR") {
		t.Fatalf("422 patch response missing VALIDATION_ERROR: %s", recBadPatch.Body.String())
	}

	// 4. PATCH /v1/sessions/:sid accepts valid override update.
	recGoodPatch := doJSON(http.MethodPatch, "/v1/sessions/"+created.ID, map[string]any{
		"expected_revision":        created.Revision,
		"permission_mode_override": "full_access",
	})
	if recGoodPatch.Code != http.StatusOK {
		t.Fatalf("valid patch permission_mode_override status = %d, want 200 (body=%s)", recGoodPatch.Code, recGoodPatch.Body.String())
	}
}

func TestHTTPPreviewSideChatMergeEndpointAndValidation(t *testing.T) {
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
	const botID = "bot_btw_preview_1"
	if err := db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		return nil, tx.Bot.WithContext(ctx).Create(&model.Bot{
			ID:               botID,
			Name:             "PreviewBot",
			NameKey:          "previewbot",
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
	defer func() {
		svc.Close()
		svc.Bus().Close()
	}()

	parent, err := svc.CreateSession(ctx, sessionsvc.CreateRequest{
		BotID: botID,
		Title: "Parent HTTP Preview",
	}, "")
	if err != nil {
		t.Fatalf("CreateSession parent: %v", err)
	}
	btw, err := svc.ForkSession(ctx, parent.ID, sessionsvc.ForkRequest{
		Mode: sessionsvc.ForkModeBtw,
	})
	if err != nil {
		t.Fatalf("ForkSession btw: %v", err)
	}

	srv := server.New(server.WithCustomBinder(pack.NewStrictBinder()))
	sessionrouter.Register(srv, sessionhandler.NewHandler(svc))

	previewPath := "/v1/sessions/" + parent.ID + "/side-chats/" + btw.Session.ID + "/merge-preview"

	// 1. Default body returns 200 OK with distilled_by="heuristic".
	recOK := ut.PerformRequest(srv.Engine, http.MethodPost, previewPath,
		&ut.Body{Body: bytes.NewReader([]byte(`{}`)), Len: 2},
		ut.Header{Key: "Content-Type", Value: "application/json"},
	)
	if recOK.Code != http.StatusOK {
		t.Fatalf("merge-preview status = %d, want 200 (body=%s)", recOK.Code, recOK.Body.String())
	}
	var previewResp struct {
		MainSessionID string `json:"main_session_id"`
		SideChatID    string `json:"side_chat_id"`
		DistilledBy   string `json:"distilled_by"`
	}
	if err := json.Unmarshal(recOK.Body.Bytes(), &previewResp); err != nil {
		t.Fatalf("unmarshal preview response: %v", err)
	}
	if previewResp.MainSessionID != parent.ID || previewResp.SideChatID != btw.Session.ID || previewResp.DistilledBy != "heuristic" {
		t.Fatalf("unexpected preview response: %+v", previewResp)
	}

	// 2. Invalid mode returns 422 VALIDATION_ERROR.
	badBody := []byte(`{"mode":"bogus_mode"}`)
	recBad := ut.PerformRequest(srv.Engine, http.MethodPost, previewPath,
		&ut.Body{Body: bytes.NewReader(badBody), Len: len(badBody)},
		ut.Header{Key: "Content-Type", Value: "application/json"},
	)
	if recBad.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid mode status = %d, want 422 (body=%s)", recBad.Code, recBad.Body.String())
	}
}
