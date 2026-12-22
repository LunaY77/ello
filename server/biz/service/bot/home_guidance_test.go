package bot

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBotHomeGuidanceCreateEnsureAndRenamePreservesSoulAndMemory(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	pair := openTestDBPair(t)
	svc, err := NewService(pair, home, nil, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	customSoul := "# Custom Soul\n\nNever overwrite me.\n"
	created, err := svc.Create(ctx, CreateBotInput{
		Name:        "Alpha Bot",
		Role:        "Systems engineer",
		InitialSoul: &customSoul,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	botDir := filepath.Join(home, "bots", created.ID)
	agentsPath := filepath.Join(botDir, AgentsGuidanceFilename)
	claudePath := filepath.Join(botDir, ClaudeGuidanceFilename)
	soulPath := filepath.Join(botDir, "SOUL.md")
	memPath := filepath.Join(botDir, "MEMORY.md")

	agentsRaw, err := os.ReadFile(agentsPath)
	if err != nil {
		t.Fatalf("read AGENTS.md: %v", err)
	}
	if !strings.Contains(string(agentsRaw), "# Alpha Bot\n\nYou are Alpha Bot, a persistent bot running inside Ello.") {
		t.Fatalf("unexpected AGENTS.md content:\n%s", string(agentsRaw))
	}
	if !strings.Contains(string(agentsRaw), "Ello manages this file (`AGENTS.md`); manual edits to it will be overwritten.") {
		t.Fatalf("AGENTS.md missing managed footer:\n%s", string(agentsRaw))
	}

	claudeRaw, err := os.ReadFile(claudePath)
	if err != nil {
		t.Fatalf("read CLAUDE.md: %v", err)
	}
	if string(claudeRaw) != ClaudeGuidanceContent {
		t.Fatalf("CLAUDE.md = %q, want %q", string(claudeRaw), ClaudeGuidanceContent)
	}

	// Write custom MEMORY.md and tamper with AGENTS.md, then call EnsureBotHome and Rename.
	customMem := "- 2026-12-19 Keep this memory intact.\n"
	if err := os.WriteFile(memPath, []byte(customMem), 0o600); err != nil {
		t.Fatalf("write custom MEMORY.md: %v", err)
	}
	if err := os.WriteFile(agentsPath, []byte("manual tamper"), 0o600); err != nil {
		t.Fatalf("tamper AGENTS.md: %v", err)
	}

	if err := svc.EnsureBotHome(ctx, created.ID, created.Name, created.Role); err != nil {
		t.Fatalf("EnsureBotHome: %v", err)
	}
	agentsAfterEnsure, err := os.ReadFile(agentsPath)
	if err != nil {
		t.Fatalf("read AGENTS.md after ensure: %v", err)
	}
	if !strings.Contains(string(agentsAfterEnsure), "# Alpha Bot") {
		t.Fatalf("EnsureBotHome did not refresh AGENTS.md:\n%s", string(agentsAfterEnsure))
	}

	newName := "Beta Bot"
	updated, err := svc.Update(ctx, created.ID, UpdateBotInput{
		Name:             &newName,
		ExpectedRevision: created.Revision,
	})
	if err != nil {
		t.Fatalf("Update rename: %v", err)
	}
	if updated.Name != newName {
		t.Fatalf("updated.Name = %q, want %q", updated.Name, newName)
	}

	agentsRenamed, err := os.ReadFile(agentsPath)
	if err != nil {
		t.Fatalf("read AGENTS.md after rename: %v", err)
	}
	if !strings.Contains(string(agentsRenamed), "# Beta Bot\n\nYou are Beta Bot, a persistent bot running inside Ello.") {
		t.Fatalf("AGENTS.md not updated on rename:\n%s", string(agentsRenamed))
	}

	// Verify SOUL.md and MEMORY.md were never overwritten.
	soulAfter, err := os.ReadFile(soulPath)
	if err != nil {
		t.Fatalf("read SOUL.md: %v", err)
	}
	if string(soulAfter) != customSoul {
		t.Fatalf("SOUL.md was overwritten: got %q, want %q", string(soulAfter), customSoul)
	}
	memAfter, err := os.ReadFile(memPath)
	if err != nil {
		t.Fatalf("read MEMORY.md: %v", err)
	}
	if string(memAfter) != customMem {
		t.Fatalf("MEMORY.md was overwritten: got %q, want %q", string(memAfter), customMem)
	}
}
