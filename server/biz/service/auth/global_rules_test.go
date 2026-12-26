package auth_test

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	authsvc "github.com/LunaY77/ello/server/biz/service/auth"
	"github.com/LunaY77/ello/server/pkg/errno"
)

func TestGlobalRulesLifecycleAndOptimisticLock(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	elloHome := filepath.Join(tmp, "ello-home")
	svc := authsvc.NewSettingsService(nil, nil, authsvc.WithElloHome(elloHome))
	ctx := t.Context()

	// 1. Missing directory / missing RULES.md yields exists=false and deterministic empty ETag.
	emptyDoc, err := svc.GetGlobalRules(ctx)
	if err != nil {
		t.Fatalf("GetGlobalRules (missing) error: %v", err)
	}
	if emptyDoc.GetExists() {
		t.Fatalf("expected exists=false before first write")
	}
	if emptyDoc.GetContent() != "" {
		t.Fatalf("content = %q, want empty", emptyDoc.GetContent())
	}
	wantEmptyETag := authsvc.ComputeDocumentETag(nil)
	if emptyDoc.GetEtag() != wantEmptyETag {
		t.Fatalf("empty etag = %q, want %q", emptyDoc.GetEtag(), wantEmptyETag)
	}

	// 2. Wrong expected_etag on initial create fails with 409 ETAG_CONFLICT.
	if _, err := svc.PutGlobalRules(ctx, "# Global\n", "0000000000000000"); !errors.Is(err, errno.RevisionConflict) {
		t.Fatalf("PutGlobalRules wrong initial etag err = %v, want errno.RevisionConflict", err)
	}

	// 3. First creation succeeds with empty-file ETag.
	firstBody := "# Global Rules\n\nAlways reply concisely.\n"
	created, err := svc.PutGlobalRules(ctx, firstBody, emptyDoc.GetEtag())
	if err != nil {
		t.Fatalf("PutGlobalRules create error: %v", err)
	}
	if !created.GetExists() || created.GetContent() != firstBody || created.GetUpdatedAt() == "" {
		t.Fatalf("unexpected created doc: %+v", created)
	}
	if created.GetEtag() != authsvc.ComputeDocumentETag([]byte(firstBody)) {
		t.Fatalf("created etag = %q, want %q", created.GetEtag(), authsvc.ComputeDocumentETag([]byte(firstBody)))
	}

	// 4. Stale expected_etag fails with 409 and preserves disk content.
	if _, err := svc.PutGlobalRules(ctx, "stale overwrite", emptyDoc.GetEtag()); !errors.Is(err, errno.RevisionConflict) {
		t.Fatalf("PutGlobalRules stale etag err = %v, want errno.RevisionConflict", err)
	}
	got, err := svc.GetGlobalRules(ctx)
	if err != nil {
		t.Fatalf("GetGlobalRules after conflict error: %v", err)
	}
	if !got.GetExists() || got.GetContent() != firstBody || got.GetEtag() != created.GetEtag() {
		t.Fatalf("unexpected doc after conflict: %+v", got)
	}

	// 5. Correct expected_etag updates atomically.
	secondBody := "# Global Rules v2\n\nUse strict types.\n"
	updated, err := svc.PutGlobalRules(ctx, secondBody, created.GetEtag())
	if err != nil {
		t.Fatalf("PutGlobalRules update error: %v", err)
	}
	if updated.GetContent() != secondBody || updated.GetEtag() != authsvc.ComputeDocumentETag([]byte(secondBody)) {
		t.Fatalf("unexpected updated doc: %+v", updated)
	}

	// 6. Clearing content to empty string is allowed and produces deterministic empty ETag.
	cleared, err := svc.PutGlobalRules(ctx, "", updated.GetEtag())
	if err != nil {
		t.Fatalf("PutGlobalRules clear error: %v", err)
	}
	if !cleared.GetExists() || cleared.GetContent() != "" || cleared.GetEtag() != wantEmptyETag {
		t.Fatalf("unexpected cleared doc: %+v", cleared)
	}

	// 7. Oversized payload (>256 KiB) is rejected with 413 PAYLOAD_TOO_LARGE.
	oversized := strings.Repeat("a", authsvc.MaxGlobalRulesBytes+1)
	if _, err := svc.PutGlobalRules(ctx, oversized, cleared.GetEtag()); !errors.Is(err, errno.PayloadTooLarge) {
		t.Fatalf("PutGlobalRules oversized err = %v, want errno.PayloadTooLarge", err)
	}
}

func TestGlobalRulesRejectsSymlinkEscape(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX symlink test; Windows junction defense covered by safefs tests")
	}
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	outside := filepath.Join(tmp, "outside.md")
	if err := os.WriteFile(outside, []byte("secret outside content"), 0o600); err != nil {
		t.Fatalf("write outside: %v", err)
	}
	elloHome := filepath.Join(tmp, "ello-home")
	if err := os.MkdirAll(elloHome, 0o700); err != nil {
		t.Fatalf("mkdir elloHome: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(elloHome, "RULES.md")); err != nil {
		t.Fatalf("symlink RULES.md: %v", err)
	}

	svc := authsvc.NewSettingsService(nil, nil, authsvc.WithElloHome(elloHome))
	ctx := t.Context()

	if _, err := svc.GetGlobalRules(ctx); !errors.Is(err, errno.WorkspaceInvalidPath) {
		t.Fatalf("GetGlobalRules symlink err = %v, want errno.WorkspaceInvalidPath", err)
	}
	if _, err := svc.PutGlobalRules(ctx, "overwrite", authsvc.ComputeDocumentETag(nil)); !errors.Is(err, errno.WorkspaceInvalidPath) {
		t.Fatalf("PutGlobalRules symlink err = %v, want errno.WorkspaceInvalidPath", err)
	}
	rawOutside, err := os.ReadFile(outside)
	if err != nil {
		t.Fatalf("read outside: %v", err)
	}
	if string(rawOutside) != "secret outside content" {
		t.Fatalf("outside file was unexpectedly modified: %q", string(rawOutside))
	}
}

func TestGlobalRulesConcurrentOptimisticLock(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	elloHome := filepath.Join(tmp, "ello-home")
	svc := authsvc.NewSettingsService(nil, nil, authsvc.WithElloHome(elloHome))
	ctx := t.Context()

	initial, err := svc.PutGlobalRules(ctx, "v0", authsvc.ComputeDocumentETag(nil))
	if err != nil {
		t.Fatalf("initial PutGlobalRules: %v", err)
	}

	const workers = 8
	var (
		wg        sync.WaitGroup
		succeeded atomic.Int32
		conflicts atomic.Int32
	)
	wg.Add(workers)
	for i := range workers {
		go func(idx int) {
			defer wg.Done()
			_, pErr := svc.PutGlobalRules(ctx, strings.Repeat("x", idx+1), initial.GetEtag())
			switch {
			case pErr == nil:
				succeeded.Add(1)
			case errors.Is(pErr, errno.RevisionConflict):
				conflicts.Add(1)
			default:
				t.Errorf("worker %d unexpected error: %v", idx, pErr)
			}
		}(i)
	}
	wg.Wait()

	if succeeded.Load() != 1 || conflicts.Load() != workers-1 {
		t.Fatalf("concurrent writes: succeeded=%d conflicts=%d, want 1 and %d", succeeded.Load(), conflicts.Load(), workers-1)
	}
}
