//go:build windows

package session_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/biz/service/session/visuals"
)

func TestVisualsRejectsWindowsNTFSJunctionAndDanglingJunction(t *testing.T) {
	ctx := context.Background()
	fx := newTestFixture(t, nil, nil)

	sess, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID: fx.botA, HarnessID: harnessPtr(sse.HarnessClaude),
	}, "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	visSvc := visuals.NewVisualScratchService(fx.tmpDir)
	scratchDir, err := visSvc.ScratchDirFor(sess.ID)
	if err != nil {
		t.Fatalf("ScratchDirFor: %v", err)
	}
	if err := os.MkdirAll(scratchDir, 0o755); err != nil {
		t.Fatalf("MkdirAll scratch: %v", err)
	}

	// 1. Valid NTFS Directory Junction pointing to an outside directory containing a PNG.
	outsideDir := filepath.Join(t.TempDir(), "outside-secret")
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatalf("MkdirAll outside: %v", err)
	}
	if err := os.WriteFile(filepath.Join(outsideDir, "leak.png"), minimalValidPNG, 0o644); err != nil {
		t.Fatalf("write leak.png: %v", err)
	}
	junctionDir := filepath.Join(scratchDir, "junc-valid")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", junctionDir, outsideDir).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J valid failed: %v (%s)", err, string(out))
	}
	t.Cleanup(func() { _ = os.Remove(junctionDir) })

	if _, err := fx.svc.GetSessionVisualImage(ctx, sess.ID, filepath.Join("junc-valid", "leak.png")); err == nil {
		t.Fatalf("expected Windows NTFS Junction image read to be rejected")
	}

	// 2. Dangling NTFS Directory Junction (target removed after creation).
	danglingTarget := filepath.Join(t.TempDir(), "ephemeral-target")
	if err := os.MkdirAll(danglingTarget, 0o755); err != nil {
		t.Fatalf("MkdirAll danglingTarget: %v", err)
	}
	danglingJunction := filepath.Join(scratchDir, "junc-dangling")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", danglingJunction, danglingTarget).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J dangling failed: %v (%s)", err, string(out))
	}
	t.Cleanup(func() { _ = os.Remove(danglingJunction) })
	if err := os.Remove(danglingTarget); err != nil {
		t.Fatalf("remove dangling target: %v", err)
	}

	if _, err := fx.svc.GetSessionVisualImage(ctx, sess.ID, filepath.Join("junc-dangling", "leak.png")); err == nil {
		t.Fatalf("expected dangling Windows NTFS Junction image read to be rejected")
	}

	// 3. Ancestor scratch directory itself replaced by a Junction -> HTML read must also fail!
	sess2, err := fx.svc.CreateSession(ctx, session.CreateRequest{
		BotID: fx.botA, HarnessID: harnessPtr(sse.HarnessClaude),
	}, "")
	if err != nil {
		t.Fatalf("CreateSession sess2: %v", err)
	}
	scratch2, err := visSvc.ScratchDirFor(sess2.ID)
	if err != nil {
		t.Fatalf("ScratchDirFor sess2: %v", err)
	}
	if err := os.RemoveAll(scratch2); err != nil {
		t.Fatalf("remove pre-created scratch2: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(scratch2), 0o755); err != nil {
		t.Fatalf("MkdirAll parent: %v", err)
	}
	if err := os.WriteFile(filepath.Join(outsideDir, "escape.html"), []byte("<html>leak</html>"), 0o644); err != nil {
		t.Fatalf("write escape.html: %v", err)
	}
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", scratch2, outsideDir).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J scratch2 failed: %v (%s)", err, string(out))
	}
	t.Cleanup(func() { _ = os.Remove(scratch2) })

	if _, err := fx.svc.GetSessionVisual(ctx, sess2.ID, "escape.html"); err == nil {
		t.Fatalf("expected HTML read through NTFS Junction scratch dir to be rejected")
	}
}
