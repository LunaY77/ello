package app

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	"github.com/LunaY77/ello/server/biz/service/bot/memory"
)

func TestReconcileNestedBotStorageAndConflictProtection(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	// 1. Seed nested bot_move and nested project_move plus a conflicting bot_conflict.
	nestedMoveBot := filepath.Join(tmp, "bots", "bots", "bot_01MOVE")
	nestedMoveProj := filepath.Join(tmp, "bots", "projects", "proj_01MOVE", "memory")
	nestedConflictBot := filepath.Join(tmp, "bots", "bots", "bot_01CONFLICT")
	canonicalConflictBot := filepath.Join(tmp, "bots", "bot_01CONFLICT")

	for _, dir := range []string{nestedMoveBot, nestedMoveProj, nestedConflictBot, canonicalConflictBot} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	if err := os.WriteFile(filepath.Join(nestedMoveBot, "SOUL.md"), []byte("# Moved Soul\n"), 0o600); err != nil {
		t.Fatalf("write moved soul: %v", err)
	}
	if err := os.WriteFile(filepath.Join(nestedMoveProj, "arch.md"), []byte("Project note"), 0o600); err != nil {
		t.Fatalf("write moved proj mem: %v", err)
	}
	if err := os.WriteFile(filepath.Join(nestedConflictBot, "SOUL.md"), []byte("nested-conflict-soul"), 0o600); err != nil {
		t.Fatalf("write nested conflict soul: %v", err)
	}
	if err := os.WriteFile(filepath.Join(canonicalConflictBot, "SOUL.md"), []byte("canonical-soul"), 0o600); err != nil {
		t.Fatalf("write canonical conflict soul: %v", err)
	}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))
	reconcileNestedBotStorage(ctx, tmp, logger)

	// Verify bot_01MOVE promoted cleanly.
	movedSoul, err := os.ReadFile(filepath.Join(tmp, "bots", "bot_01MOVE", "SOUL.md"))
	if err != nil || string(movedSoul) != "# Moved Soul\n" {
		t.Fatalf("promoted bot SOUL.md = %q (err=%v)", string(movedSoul), err)
	}
	// Verify proj_01MOVE promoted cleanly and empty bots/projects removed.
	movedProj, err := os.ReadFile(filepath.Join(tmp, "projects", "proj_01MOVE", "memory", "arch.md"))
	if err != nil || string(movedProj) != "Project note" {
		t.Fatalf("promoted project memory = %q (err=%v)", string(movedProj), err)
	}
	if _, err := os.Stat(filepath.Join(tmp, "bots", "projects")); !os.IsNotExist(err) {
		t.Fatalf("expected empty bots/projects container to be removed, stat err=%v", err)
	}

	// Verify conflict preserved BOTH directories without silently overwriting or deleting.
	canonicalAfter, err := os.ReadFile(filepath.Join(canonicalConflictBot, "SOUL.md"))
	if err != nil || string(canonicalAfter) != "canonical-soul" {
		t.Fatalf("canonical conflict SOUL.md was overwritten: %q (err=%v)", string(canonicalAfter), err)
	}
	nestedAfter, err := os.ReadFile(filepath.Join(nestedConflictBot, "SOUL.md"))
	if err != nil || string(nestedAfter) != "nested-conflict-soul" {
		t.Fatalf("nested conflict SOUL.md was deleted or modified: %q (err=%v)", string(nestedAfter), err)
	}
	if !strings.Contains(logBuf.String(), "preserving both directories") {
		t.Fatalf("expected conflict warning in slog output, got:\n%s", logBuf.String())
	}
}

func TestBackfillBotHomeGuidancePreservesExistingSoulAndMemory(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	pair, err := dal.Open(ctx, dal.Options{Path: filepath.Join(tmp, "ello.sqlite")})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	defer func() { _ = pair.Close() }()

	botID := "bot_01EXISTING"
	botDir := filepath.Join(tmp, "bots", botID)
	if err := os.MkdirAll(botDir, 0o700); err != nil {
		t.Fatalf("mkdir botDir: %v", err)
	}
	customSoul := "# Pre-existing Custom Soul\n"
	customMem := "- 2026-12-19 Pre-existing durable memory.\n"
	if err := os.WriteFile(filepath.Join(botDir, "SOUL.md"), []byte(customSoul), 0o600); err != nil {
		t.Fatalf("write SOUL.md: %v", err)
	}
	if err := os.WriteFile(filepath.Join(botDir, "MEMORY.md"), []byte(customMem), 0o600); err != nil {
		t.Fatalf("write MEMORY.md: %v", err)
	}

	now := pair.NowISO()
	if err := pair.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		return nil, tx.Bot.WithContext(ctx).Create(&model.Bot{
			ID:        botID,
			Name:      "Existing Active Bot",
			NameKey:   "existing active bot",
			Role:      "Existing specialist",
			CreatedAt: now,
			UpdatedAt: now,
		})
	}); err != nil {
		t.Fatalf("seed bot: %v", err)
	}

	memSvc, err := memory.NewService(pair, tmp, nil)
	if err != nil {
		t.Fatalf("memory.NewService: %v", err)
	}
	botSvc, err := botsvc.NewService(pair, tmp, memSvc, nil)
	if err != nil {
		t.Fatalf("botsvc.NewService: %v", err)
	}

	backfillBotHomeGuidance(ctx, pair, botSvc, nil)

	agentsRaw, err := os.ReadFile(filepath.Join(botDir, botsvc.AgentsGuidanceFilename))
	if err != nil || !strings.Contains(string(agentsRaw), "# Existing Active Bot") {
		t.Fatalf("backfilled AGENTS.md unexpected: %q (err=%v)", string(agentsRaw), err)
	}
	claudeRaw, err := os.ReadFile(filepath.Join(botDir, botsvc.ClaudeGuidanceFilename))
	if err != nil || string(claudeRaw) != botsvc.ClaudeGuidanceContent {
		t.Fatalf("backfilled CLAUDE.md = %q (err=%v)", string(claudeRaw), err)
	}
	soulAfter, _ := os.ReadFile(filepath.Join(botDir, "SOUL.md"))
	memAfter, _ := os.ReadFile(filepath.Join(botDir, "MEMORY.md"))
	if string(soulAfter) != customSoul || string(memAfter) != customMem {
		t.Fatalf("backfill overwrote user SOUL.md or MEMORY.md!")
	}
}
