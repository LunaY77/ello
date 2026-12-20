package terminal

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/pkg/eventbus"
)

func TestFormatTailOutputBoundsANSIAndSecretRedaction(t *testing.T) {
	reg := eventbus.NewInMemorySecretRegistry(0, 0, "sk-term-secret-999888777")
	redactor := eventbus.NewSecretRedactor(eventbus.WithRegistry(reg))

	var b strings.Builder
	for i := 1; i <= 2500; i++ {
		if i == 2499 {
			fmt.Fprintf(&b, "\x1b[32mline-%d token=sk-term-secret-999888777\x1b[0m\r\n", i)
		} else {
			fmt.Fprintf(&b, "\x1b[36mline-%d\x1b[0m\n", i)
		}
	}
	raw := []byte(b.String())

	// Default <= 0 returns last 100 lines.
	defOut := FormatTailOutput(raw, 0, redactor)
	defLines := strings.Split(defOut, "\n")
	if len(defLines) != DefaultReadTailLines {
		t.Fatalf("default FormatTailOutput line count = %d, want %d", len(defLines), DefaultReadTailLines)
	}
	if defLines[0] != "line-2401" || defLines[len(defLines)-1] != "line-2500" {
		t.Fatalf("unexpected default tail window: first=%q last=%q", defLines[0], defLines[len(defLines)-1])
	}
	if strings.Contains(defOut, "sk-term-secret-999888777") || strings.Contains(defOut, "\x1b[") {
		t.Fatalf("secret or ANSI escape leaked in redacted tail output: %q", defOut)
	}

	// Excessively large maxLines is clamped to MaxReadTailLines (2000).
	clampedOut := FormatTailOutput(raw, 99999, redactor)
	clampedLines := strings.Split(clampedOut, "\n")
	if len(clampedLines) != MaxReadTailLines {
		t.Fatalf("clamped FormatTailOutput line count = %d, want %d", len(clampedLines), MaxReadTailLines)
	}
	if clampedLines[0] != "line-501" {
		t.Fatalf("expected clamped first line line-501, got %q", clampedLines[0])
	}
}

func TestServiceReadTailOutputExitHookAndKillTerminal(t *testing.T) {
	ctx := context.Background()
	wtDir := t.TempDir()
	svc := NewService(ServiceConfig{})
	defer func() { _ = svc.Close() }()

	exitedCh := make(chan string, 4)
	svc.AddExitHook(func(termID string) {
		exitedCh <- termID
	})

	resolvedShell, err := ResolveShell("", svc.DefaultShell())
	if err != nil {
		t.Fatalf("ResolveShell: %v", err)
	}

	// 1. One-shot command triggers exit hook and retains redacted tail output.
	shellLower := strings.ToLower(shellBasename(resolvedShell))
	oneShotCmd := "echo LINE_ONE && echo SECRET_tok_abc123456789"
	sleepCmd := "sleep 30"
	switch shellLower {
	case "pwsh.exe", "powershell.exe", "pwsh", "powershell":
		oneShotCmd = "Write-Output 'LINE_ONE'; Write-Output 'SECRET_tok_abc123456789'"
		sleepCmd = "Start-Sleep -Seconds 30"
	case "cmd.exe", "cmd":
		oneShotCmd = "echo LINE_ONE & echo SECRET_tok_abc123456789"
		sleepCmd = "ping -n 30 127.0.0.1 >nul"
	}
	snap1, err := svc.CreateTerminal(ctx, CreateInput{
		WorktreeID:   "wt_ops_1",
		WorktreePath: wtDir,
		Shell:        resolvedShell,
		Args:         BuildShellCommandArgs(resolvedShell, oneShotCmd),
		Command:      oneShotCmd,
		Title:        "oneshot",
	})
	if err != nil {
		t.Fatalf("CreateTerminal(oneshot): %v", err)
	}
	select {
	case gotID := <-exitedCh:
		if gotID != snap1.ID {
			t.Fatalf("exit hook terminalID = %q, want %q", gotID, snap1.ID)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for exit hook for %s", snap1.ID)
	}

	reg := eventbus.NewInMemorySecretRegistry(0, 0, "tok_abc123456789")
	redactor := eventbus.NewSecretRedactor(eventbus.WithRegistry(reg))
	tail, err := svc.ReadTailOutput(snap1.ID, 50, redactor)
	if err != nil {
		t.Fatalf("ReadTailOutput: %v", err)
	}
	if !strings.Contains(tail, "LINE_ONE") || strings.Contains(tail, "tok_abc123456789") {
		t.Fatalf("unexpected ReadTailOutput: %q", tail)
	}

	// 2. KillTerminal gracefully terminates a long-running process group.
	snap2, err := svc.CreateTerminal(ctx, CreateInput{
		WorktreeID:   "wt_ops_1",
		WorktreePath: wtDir,
		Shell:        resolvedShell,
		Args:         BuildShellCommandArgs(resolvedShell, sleepCmd),
		Command:      sleepCmd,
		Title:        "sleeper",
	})
	if err != nil {
		t.Fatalf("CreateTerminal(sleeper): %v", err)
	}
	killedSnap, err := svc.KillTerminal(ctx, snap2.ID, 300*time.Millisecond)
	if err != nil {
		t.Fatalf("KillTerminal: %v", err)
	}
	if killedSnap.Status != "exited" {
		t.Fatalf("expected killed terminal status=exited, got %+v", killedSnap)
	}
	if _, err := svc.GetManagedTerminal(snap2.ID); err == nil {
		t.Fatalf("expected killed terminal %s to be removed from active map", snap2.ID)
	}
}
