package workspacert_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/workspacert"
	"github.com/LunaY77/ello/server/pkg/errno"
)

func openTestDB(t *testing.T) *dal.DBPair {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	pair, err := dal.Open(context.Background(), dal.Options{Path: dbPath})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = pair.Close() })
	return pair
}

type recordedGlobalEvent struct {
	eventName string
	entity    string
	entityID  string
	op        string
	payload   map[string]any
	scope     map[string]string
}

type fakeGlobalBus struct {
	events []recordedGlobalEvent
	onPub  func(ev recordedGlobalEvent)
}

func (f *fakeGlobalBus) PublishNamed(
	eventName, entity, entityID, op string,
	_ *int64,
	payload any,
	scope map[string]string,
	_ int64,
) {
	ev := recordedGlobalEvent{
		eventName: eventName,
		entity:    entity,
		entityID:  entityID,
		op:        op,
		payload:   payloadToMap(payload),
		scope:     scope,
	}
	f.events = append(f.events, ev)
	if f.onPub != nil {
		f.onPub(ev)
	}
}

func payloadToMap(payload any) map[string]any {
	if payload == nil {
		return nil
	}
	if m, ok := payload.(map[string]any); ok {
		return m
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil
	}
	return out
}

func seedWorktreeAndSession(t *testing.T, db *dal.DBPair, rootPath string) (projectID, worktreeID, botID, sessionID string) {
	t.Helper()
	ctx := context.Background()
	now := db.NowISO()
	projectID = "proj_test_01"
	worktreeID = "wt_test_01"
	botID = "bot_test_01"
	sessionID = "sess_test_01"

	if err := db.WriterQuery.Bot.WithContext(ctx).Create(&model.Bot{
		ID:                    botID,
		Name:                  "TestBot",
		NameKey:               "testbot",
		Role:                  "developer",
		Icon:                  "code",
		Color:                 "indigo",
		Enabled:               1,
		DefaultHarnessID:      "native",
		DefaultEffort:         "medium",
		DefaultPermissionMode: "inherit",
		ComputerTarget:        "local",
		WhoCanAsk:             "owner_only",
		ToolsConfigJSON:       "{}",
		AllowedSkillsJSON:     "[]",
		PatrolConfigJSON:      "{}",
		MemTidyConfigJSON:     "{}",
		NotifyPrefsJSON:       "{}",
		Revision:              1,
		CreatedAt:             now,
		UpdatedAt:             now,
	}); err != nil {
		t.Fatalf("seed bot: %v", err)
	}
	if err := db.WriterQuery.Project.WithContext(ctx).Create(&model.Project{
		ID:              projectID,
		Name:            "TestProj",
		RootPath:        rootPath,
		HostID:          "local",
		IsGitRepo:       1,
		NestedReposJSON: "[]",
		Revision:        1,
		CreatedAt:       now,
		UpdatedAt:       now,
	}); err != nil {
		t.Fatalf("seed project: %v", err)
	}
	if err := db.WriterQuery.Worktree.WithContext(ctx).Create(&model.Worktree{
		ID:             worktreeID,
		ProjectID:      projectID,
		RepoRelPath:    "",
		Path:           rootPath,
		Branch:         "main",
		IsPrimary:      1,
		OwnerBotID:     &botID,
		KanbanStatus:   "in_progress",
		SleepState:     "active",
		LinkedRefsJSON: "[]",
		Revision:       1,
		CreatedAt:      now,
		UpdatedAt:      now,
	}); err != nil {
		t.Fatalf("seed worktree: %v", err)
	}
	if err := db.WriterQuery.Session.WithContext(ctx).Create(&model.Session{
		ID:          sessionID,
		BotID:       botID,
		ProjectID:   &projectID,
		WorktreeID:  &worktreeID,
		SessionKind: "project",
		Title:       "Test Session",
		HarnessID:   "native",
		Revision:    1,
		CreatedAt:   now,
		UpdatedAt:   now,
	}); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	return projectID, worktreeID, botID, sessionID
}

// TestFileServiceTreeCRUDAndETag covers HTTP-192..197 and HTTP-199 via Go 1.25 os.Root.
func TestFileServiceTreeCRUDAndETag(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	db := openTestDB(t)
	_, wtID, _, _ := seedWorktreeAndSession(t, db, root)

	// Seed files including .gitignore and a hidden .git folder (must be excluded).
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte("ignored.log\nbuild/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "ignored.log"), []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "build"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "build", "out.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "src", "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "src", "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "src", "nested", "deep.txt"), []byte("deep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "bin.dat"), []byte{0x00, 0x01, 0x02, 0xff}, 0o644); err != nil {
		t.Fatal(err)
	}

	svc := workspacert.NewFileService(db, workspacert.FileServiceConfig{
		MaxFileBytes: 1024,
		PreviewBytes: 32,
	})

	// 1. HTTP-199 GET tree: respects .gitignore, hides .git, sets has_children at depth=1.
	tree, err := svc.GetTree(ctx, wtID, workspacert.GetTreeInput{Depth: 1, IncludeIgnored: false})
	if err != nil {
		t.Fatalf("GetTree: %v", err)
	}
	if tree.WorktreeID == nil || *tree.WorktreeID != wtID {
		t.Fatalf("unexpected worktree_id: %v", tree.WorktreeID)
	}
	names := make(map[string]*workspacert.TreeNode)
	for _, n := range tree.Entries {
		names[n.Name] = n
	}
	if _, hasGit := names[".git"]; hasGit {
		t.Fatal(".git directory must never appear in tree")
	}
	if _, hasIgn := names["ignored.log"]; hasIgn {
		t.Fatal("ignored.log must be hidden when include_ignored=false")
	}
	if srcNode := names["src"]; srcNode == nil || !srcNode.HasChildren || srcNode.Children == nil || len(srcNode.Children) != 0 {
		t.Fatalf("expected src dir with has_children=true and lazy non-nil empty children=[], got %+v", srcNode)
	}

	// IncludeIgnored=true reveals ignored entries marked ignored=true.
	treeAll, err := svc.GetTree(ctx, wtID, workspacert.GetTreeInput{Depth: 2, IncludeIgnored: true})
	if err != nil {
		t.Fatalf("GetTree include_ignored: %v", err)
	}
	foundIgnored := false
	for _, n := range treeAll.Entries {
		if n.Name == "ignored.log" && n.Ignored {
			foundIgnored = true
		}
	}
	if !foundIgnored {
		t.Fatal("expected ignored.log to appear with ignored=true")
	}

	// 2. HTTP-195 GET files/content: text, binary, and large file 413 vs allow_truncated.
	readRes, err := svc.ReadFile(ctx, wtID, workspacert.ReadFileInput{Path: "src/main.go"})
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if readRes.Language != "go" || readRes.IsBinary || readRes.Content == nil || *readRes.Content != "package main\n" || len(readRes.ETag) != 16 {
		t.Fatalf("unexpected read result: %+v", readRes)
	}

	binRes, err := svc.ReadFile(ctx, wtID, workspacert.ReadFileInput{Path: "bin.dat"})
	if err != nil {
		t.Fatalf("ReadFile binary: %v", err)
	}
	if !binRes.IsBinary || binRes.Language != "binary" || binRes.Content != nil {
		t.Fatalf("expected binary file metadata without content, got %+v", binRes)
	}

	largePayload := strings.Repeat("a", 2048)
	if err := os.WriteFile(filepath.Join(root, "large.txt"), []byte(largePayload), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ReadFile(ctx, wtID, workspacert.ReadFileInput{Path: "large.txt"}); !errors.Is(err, errno.FileTooLarge) {
		t.Fatalf("expected FileTooLarge for oversized file, got %v", err)
	}
	truncRes, err := svc.ReadFile(ctx, wtID, workspacert.ReadFileInput{Path: "large.txt", AllowTruncated: true})
	if err != nil || !truncRes.Truncated || truncRes.ETag != "" || truncRes.Content == nil || len(*truncRes.Content) != 32 {
		t.Fatalf("expected 32-byte truncated preview, got (%+v, %v)", truncRes, err)
	}

	// 3. HTTP-196 PUT files/content: ETag CAS + conflict 409.
	if _, err := svc.WriteFile(ctx, wtID, workspacert.WriteFileInput{
		Path:         "src/main.go",
		Content:      "package main\n// updated\n",
		ExpectedETag: "0000000000000000",
	}); !errors.Is(err, errno.EtagConflict) {
		t.Fatalf("expected EtagConflict on stale ETag, got %v", err)
	}
	writeRes, err := svc.WriteFile(ctx, wtID, workspacert.WriteFileInput{
		Path:         "src/main.go",
		Content:      "package main\n// updated\n",
		ExpectedETag: readRes.ETag,
	})
	if err != nil || writeRes.ETag == readRes.ETag {
		t.Fatalf("WriteFile failed: (%+v, %v)", writeRes, err)
	}

	// 4. HTTP-194 POST files + HTTP-192 POST dirs + conflict 409.
	dirRes, err := svc.CreateDir(ctx, wtID, workspacert.CreateDirInput{Path: "pkg/sub", Parents: true})
	if err != nil || dirRes.Kind != "dir" || dirRes.Path != "pkg/sub" {
		t.Fatalf("CreateDir failed: (%+v, %v)", dirRes, err)
	}
	if _, err := svc.CreateDir(ctx, wtID, workspacert.CreateDirInput{Path: "pkg/sub", Parents: true}); !errors.Is(err, errno.Conflict) {
		t.Fatalf("expected Conflict on duplicate dir, got %v", err)
	}
	createdFile, err := svc.CreateFile(ctx, wtID, workspacert.CreateFileInput{
		Path:          "pkg/sub/hello.ts",
		Content:       "export const x = 1;\n",
		CreateParents: false,
	})
	if err != nil || createdFile.Language != "typescript" {
		t.Fatalf("CreateFile failed: (%+v, %v)", createdFile, err)
	}
	if _, err := svc.CreateFile(ctx, wtID, workspacert.CreateFileInput{Path: "pkg/sub/hello.ts"}); !errors.Is(err, errno.Conflict) {
		t.Fatalf("expected Conflict on duplicate file, got %v", err)
	}

	// 5. HTTP-197 POST files/rename.
	renRes, err := svc.RenamePath(ctx, wtID, workspacert.RenamePathInput{
		SrcPath: "pkg/sub/hello.ts",
		DstPath: "pkg/sub/renamed.ts",
	})
	if err != nil || renRes.Kind != "file" || renRes.DstPath != "pkg/sub/renamed.ts" {
		t.Fatalf("RenamePath failed: (%+v, %v)", renRes, err)
	}
	if _, err := svc.RenamePath(ctx, wtID, workspacert.RenamePathInput{
		SrcPath: "pkg",
		DstPath: "pkg/inside",
	}); !errors.Is(err, errno.InvalidWorkspacePath) {
		t.Fatalf("expected InvalidWorkspacePath moving dir into itself, got %v", err)
	}

	// 6. HTTP-193 DELETE files: requires ETag on file, recursive on non-empty dir.
	if err := svc.DeletePath(ctx, wtID, workspacert.DeletePathInput{Path: "pkg/sub/renamed.ts"}); !errors.Is(err, errno.InvalidRequest) {
		t.Fatalf("expected InvalidRequest when deleting file without expected_etag, got %v", err)
	}
	badETag := "deadbeefdeadbeef"
	if err := svc.DeletePath(ctx, wtID, workspacert.DeletePathInput{
		Path:         "pkg/sub/renamed.ts",
		ExpectedETag: &badETag,
	}); !errors.Is(err, errno.EtagConflict) {
		t.Fatalf("expected EtagConflict on delete ETag mismatch, got %v", err)
	}
	if err := svc.DeletePath(ctx, wtID, workspacert.DeletePathInput{
		Path:      "pkg",
		Recursive: false,
	}); !errors.Is(err, errno.Conflict) {
		t.Fatalf("expected Conflict deleting non-empty dir without recursive=true, got %v", err)
	}
	if err := svc.DeletePath(ctx, wtID, workspacert.DeletePathInput{
		Path:         "pkg/sub/renamed.ts",
		ExpectedETag: &createdFile.ETag,
	}); err != nil {
		t.Fatalf("DeletePath file with valid ETag: %v", err)
	}
	if err := svc.DeletePath(ctx, wtID, workspacert.DeletePathInput{
		Path:      "pkg",
		Recursive: true,
	}); err != nil {
		t.Fatalf("DeletePath recursive dir: %v", err)
	}
}

// TestFileServicePathSandboxSecurity verifies SEC-001 and SEC-002 path guards.
func TestFileServicePathSandboxSecurity(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	svc := workspacert.NewFileService(nil, workspacert.FileServiceConfig{})

	badPaths := []string{
		"../outside.txt",
		"sub/../../escape.txt",
		"/etc/passwd",
		`\\?\C:\Windows\win.ini`,
		`\\.\PhysicalDrive0`,
		`\??\C:\Windows\win.ini`,
		`//?/C:/Windows/win.ini`,
		`\\server\share\file.txt`,
		`C:relative.txt`,
		"foo.txt::$DATA",
		"foo.txt:stream",
		"key.pem.",
		"key.pem ",
		"CON",
		"CON .txt",
		"NUL.log",
		"COM1.json",
		"LPT9",
		".git/config",
		"sub/.GIT/HEAD",
		".hg/dirstate",
		"bad\x00name.txt",
	}
	for _, p := range badPaths {
		if _, err := svc.ReadFileAt(ctx, root, workspacert.ReadFileInput{Path: p}); err == nil {
			t.Errorf("ReadFileAt(%q) unexpectedly succeeded", p)
		}
		if _, err := svc.CreateFileAt(ctx, root, workspacert.CreateFileInput{Path: p, Content: "x"}); err == nil {
			t.Errorf("CreateFileAt(%q) unexpectedly succeeded", p)
		}
	}
}

// TestSearchServiceNamesContentsRGAndGoFallback covers HTTP-198 (both rg and Go fallback).
func TestSearchServiceNamesContentsRGAndGoFallback(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	db := openTestDB(t)
	_, wtID, _, _ := seedWorktreeAndSession(t, db, root)

	if err := os.MkdirAll(filepath.Join(root, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "src", "alpha.go"), []byte("package src\n// -e flag literal\nconst Greeting = \"你好 ElloRT\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "src", "beta.txt"), []byte("hello world\nHelloWorld\nuse --flag=1 and --flagx and a--flag\ncall foo() and xfoo() and foo()bar\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, disableRG := range []bool{false, true} {
		svc := workspacert.NewSearchService(db, workspacert.SearchServiceConfig{DisableRG: disableRG})

		// Flag injection safety: query "-e" must be searched literally after `--`.
		flagRes, err := svc.Search(ctx, wtID, workspacert.SearchInput{
			Mode:  workspacert.SearchModeContents,
			Query: "-e",
		})
		if err != nil {
			t.Fatalf("Search(-e, disableRG=%v): %v", disableRG, err)
		}
		if len(flagRes.Items) != 1 || flagRes.Items[0].Path != "src/alpha.go" {
			t.Fatalf("Search(-e, disableRG=%v) items=%+v", disableRG, flagRes.Items)
		}
		if disableRG && (flagRes.Engine != workspacert.SearchEnginePython || string(flagRes.Engine) != "python") {
			t.Fatalf("expected OpenAPI-compatible fallback engine 'python', got %q", flagRes.Engine)
		}

		// UTF-8 rune submatch offsets.
		utf8Res, err := svc.Search(ctx, wtID, workspacert.SearchInput{
			Mode:  workspacert.SearchModeContents,
			Query: "ElloRT",
		})
		if err != nil || len(utf8Res.Items) != 1 || len(utf8Res.Items[0].Submatches) != 1 {
			t.Fatalf("Search(ElloRT, disableRG=%v): (%+v, %v)", disableRG, utf8Res, err)
		}
		sm := utf8Res.Items[0].Submatches[0]
		runes := []rune(*utf8Res.Items[0].LineText)
		if string(runes[sm.Start:sm.End]) != "ElloRT" {
			t.Fatalf("expected rune span to slice 'ElloRT', got %q (span %d..%d)", string(runes[sm.Start:sm.End]), sm.Start, sm.End)
		}

		// Whole-word case-sensitive search.
		wwRes, err := svc.Search(ctx, wtID, workspacert.SearchInput{
			Mode:          workspacert.SearchModeContents,
			Query:         "hello",
			CaseSensitive: true,
			WholeWord:     true,
		})
		if err != nil || len(wwRes.Items) != 1 || *wwRes.Items[0].LineNumber != 1 {
			t.Fatalf("whole-word search failed (disableRG=%v): (%+v, %v)", disableRG, wwRes, err)
		}

		// Whole-word queries starting/ending with punctuation ("--flag", "foo()")
		// must match identically under both ripgrep and Go fallback (not 0 hits).
		for _, tc := range []struct {
			query string
			line  int
		}{
			{query: "--flag", line: 3},
			{query: "foo()", line: 4},
		} {
			pRes, pErr := svc.Search(ctx, wtID, workspacert.SearchInput{
				Mode:      workspacert.SearchModeContents,
				Query:     tc.query,
				WholeWord: true,
			})
			if pErr != nil || len(pRes.Items) != 1 || *pRes.Items[0].LineNumber != tc.line || len(pRes.Items[0].Submatches) != 1 {
				t.Fatalf("punctuation whole-word %q (disableRG=%v): (%+v, %v)", tc.query, disableRG, pRes, pErr)
			}
			if pRes.Items[0].Submatches[0].Text != tc.query {
				t.Fatalf("punctuation whole-word %q matched %q", tc.query, pRes.Items[0].Submatches[0].Text)
			}
		}

		// Names mode ranking.
		nameRes, err := svc.Search(ctx, wtID, workspacert.SearchInput{
			Mode:  workspacert.SearchModeNames,
			Query: "alpha",
		})
		if err != nil || len(nameRes.Items) != 1 || nameRes.Items[0].Path != "src/alpha.go" {
			t.Fatalf("names search failed (disableRG=%v): (%+v, %v)", disableRG, nameRes, err)
		}
	}

	// Verify rg argv always places `--` before query.
	argv := workspacert.BuildRGContentArgs(200, "--pre=evil", false, false)
	dashIdx := -1
	for i, a := range argv {
		if a == "--" {
			dashIdx = i
			break
		}
	}
	if dashIdx < 0 || dashIdx+1 >= len(argv) || argv[dashIdx+1] != "--pre=evil" {
		t.Fatalf("BuildRGContentArgs missing '--' before query: %v", argv)
	}

	// Verify rg stdout MaxOutputBytes guard bounds oversized single-line output cleanly.
	hugeLine := strings.Repeat("a", 8192) + "HUGE_NEEDLE" + strings.Repeat("b", 8192) + "\n"
	if err := os.WriteFile(filepath.Join(root, "src", "huge.txt"), []byte(hugeLine), 0o644); err != nil {
		t.Fatal(err)
	}
	cappedSvc := workspacert.NewSearchService(db, workspacert.SearchServiceConfig{
		MaxOutputBytes: 256,
	})
	cappedRes, err := cappedSvc.Search(ctx, wtID, workspacert.SearchInput{
		Mode:  workspacert.SearchModeContents,
		Query: "HUGE_NEEDLE",
	})
	if err != nil {
		t.Fatalf("capped rg Search failed: %v", err)
	}
	if cappedRes.Engine == workspacert.SearchEngineRG && !cappedRes.Truncated {
		t.Fatalf("expected rg search with oversized single line (>MaxOutputBytes) to truncate cleanly, got %+v", cappedRes)
	}
}

// TestCodeCommentServiceCRUDAndBatchSend covers HTTP-046..051 and change_events Outbox.
func TestCodeCommentServiceCRUDAndBatchSend(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "app.go"), []byte("package app\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	db := openTestDB(t)
	projID, wtID, _, sessID := seedWorktreeAndSession(t, db, root)
	bus := &fakeGlobalBus{}
	var outboxCount int
	svc := workspacert.NewCodeCommentService(workspacert.CodeCommentServiceConfig{
		DB:        db,
		GlobalBus: bus,
		OnChangeEvent: func(ev *model.ChangeEvent) {
			if ev.Entity == "code_comment" {
				outboxCount++
			}
		},
	})

	// Reject traversal & invalid line range.
	if _, err := svc.CreateComment(ctx, workspacert.CreateCodeCommentInput{
		SessionID:  sessID,
		WorktreeID: wtID,
		FilePath:   "../escape.go",
		StartLine:  1,
		EndLine:    1,
		Body:       "bad path",
	}); !errors.Is(err, errno.HardBlockedL3) {
		t.Fatalf("expected HardBlockedL3 for traversal file_path, got %v", err)
	}
	if _, err := svc.CreateComment(ctx, workspacert.CreateCodeCommentInput{
		SessionID:  sessID,
		WorktreeID: wtID,
		FilePath:   "app.go",
		StartLine:  10,
		EndLine:    5,
		Body:       "bad range",
	}); !errors.Is(err, errno.InvalidCodeComment) {
		t.Fatalf("expected InvalidCodeComment for end_line < start_line, got %v", err)
	}

	// HTTP-047 POST /v1/code-comments.
	c1, err := svc.CreateComment(ctx, workspacert.CreateCodeCommentInput{
		SessionID:  sessID,
		WorktreeID: wtID,
		FilePath:   "app.go",
		StartLine:  1,
		EndLine:    3,
		Side:       "new",
		Body:       "Check error return",
	})
	if err != nil {
		t.Fatalf("CreateComment c1: %v", err)
	}
	wantURI := "ello://projects/" + projID + "/files/app.go#L1-L3"
	if c1.Anchor.Kind != "code_line" || c1.Anchor.URI != wantURI {
		t.Fatalf("unexpected anchor: %+v (want %s)", c1.Anchor, wantURI)
	}
	c2, err := svc.CreateComment(ctx, workspacert.CreateCodeCommentInput{
		SessionID:  sessID,
		WorktreeID: wtID,
		FilePath:   "app.go",
		StartLine:  5,
		EndLine:    5,
		Body:       "Add doc comment",
	})
	if err != nil {
		t.Fatalf("CreateComment c2: %v", err)
	}

	// HTTP-049 GET /v1/code-comments/{id}.
	got, err := svc.GetComment(ctx, c1.ID)
	if err != nil || got.Body != c1.Body {
		t.Fatalf("GetComment: (%+v, %v)", got, err)
	}

	// HTTP-046 GET /v1/code-comments with cursor pagination.
	page1, err := svc.ListComments(ctx, workspacert.ListCodeCommentsInput{SessionID: &sessID, Limit: 1})
	if err != nil || len(page1.Items) != 1 || !page1.HasMore || page1.NextCursor == nil {
		t.Fatalf("ListComments page1: (%+v, %v)", page1, err)
	}
	page2, err := svc.ListComments(ctx, workspacert.ListCodeCommentsInput{SessionID: &sessID, Cursor: *page1.NextCursor, Limit: 1})
	if err != nil || len(page2.Items) != 1 || page2.HasMore {
		t.Fatalf("ListComments page2: (%+v, %v)", page2, err)
	}

	// HTTP-050 PATCH /v1/code-comments/{id} with optimistic lock.
	newBody := "Updated body"
	resolvedStatus := "resolved"
	if _, err := svc.UpdateComment(ctx, c2.ID, workspacert.UpdateCodeCommentInput{
		ExpectedRevision: 99,
		Body:             &newBody,
	}); !errors.Is(err, errno.RevisionConflict) {
		t.Fatalf("expected RevisionConflict on stale revision, got %v", err)
	}
	c2Updated, err := svc.UpdateComment(ctx, c2.ID, workspacert.UpdateCodeCommentInput{
		ExpectedRevision: c2.Revision,
		Body:             &newBody,
		Status:           &resolvedStatus,
	})
	if err != nil || c2Updated.Revision != 2 || c2Updated.Status != "resolved" {
		t.Fatalf("UpdateComment: (%+v, %v)", c2Updated, err)
	}

	// HTTP-051 POST /v1/code-comments/batch-send: c1 (open -> sent), c2 (resolved -> skipped).
	batchRes, err := svc.BatchSendComments(ctx, workspacert.BatchSendCodeCommentsInput{
		CommentIDs: []string{c1.ID, c1.ID, c2.ID},
		SessionID:  &sessID,
	})
	if err != nil {
		t.Fatalf("BatchSendComments: %v", err)
	}
	if batchRes.UpdatedCount != 1 || len(batchRes.SentIDs) != 1 || batchRes.SentIDs[0] != c1.ID || len(batchRes.SkippedIDs) != 1 || batchRes.SkippedIDs[0] != c2.ID {
		t.Fatalf("unexpected batch-send result: %+v", batchRes)
	}

	// HTTP-048 DELETE /v1/code-comments/{id}.
	if err := svc.DeleteComment(ctx, c2.ID); err != nil {
		t.Fatalf("DeleteComment: %v", err)
	}
	if _, err := svc.GetComment(ctx, c2.ID); !errors.Is(err, errno.ResourceNotFound) {
		t.Fatalf("expected ResourceNotFound after delete, got %v", err)
	}

	// Verify SQLite change_events Outbox captured create(2) + update(1) + batch-send(1) + delete(1) = 5.
	if outboxCount != 5 {
		t.Fatalf("expected 5 change_events for code_comment, got %d", outboxCount)
	}
	var dbEvents []model.ChangeEvent
	if err := db.ReaderDB.Where("entity = ?", "code_comment").Find(&dbEvents).Error; err != nil || len(dbEvents) != 5 {
		t.Fatalf("expected 5 persisted change_events rows, got %d (err=%v)", len(dbEvents), err)
	}
}

// TestFileServiceRenameRejectsSymlinkSourceAndDestination verifies P1-3 on
// POSIX/symlink-capable hosts: RenamePathAt rejects symlink/dangling sources
// and overwrite=true onto symlink destinations.
func TestFileServiceRenameRejectsSymlinkSourceAndDestination(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "safe.txt"), []byte("safe"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "missing_target"), filepath.Join(root, "dangling_link")); err != nil {
		t.Skipf("symlink creation unavailable on host: %v", err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(root, "escape_link")); err != nil {
		t.Skipf("symlink creation unavailable on host: %v", err)
	}

	svc := workspacert.NewFileService(nil, workspacert.FileServiceConfig{})
	if _, err := svc.RenamePathAt(ctx, root, workspacert.RenamePathInput{
		SrcPath: "dangling_link",
		DstPath: "renamed_link",
	}); !errors.Is(err, errno.HardBlockedL3) {
		t.Fatalf("expected HardBlockedL3 renaming dangling symlink, got %v", err)
	}
	if _, err := svc.RenamePathAt(ctx, root, workspacert.RenamePathInput{
		SrcPath:   "safe.txt",
		DstPath:   "escape_link",
		Overwrite: true,
	}); !errors.Is(err, errno.HardBlockedL3) {
		t.Fatalf("expected HardBlockedL3 overwriting symlink destination, got %v", err)
	}
}
