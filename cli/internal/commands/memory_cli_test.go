package commands

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type recordedMemoryReq struct {
	method string
	path   string
	query  string
	body   map[string]any
}

func TestMemorySubcommandsPatchArchiveRestoreTidyRebuildAndSearchFlags(t *testing.T) {
	var (
		mu       sync.Mutex
		requests []recordedMemoryReq
	)
	record := func(r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		requests = append(requests, recordedMemoryReq{
			method: r.Method,
			path:   r.URL.Path,
			query:  r.URL.RawQuery,
			body:   body,
		})
		mu.Unlock()
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		record(r)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/bots":
			_, _ = w.Write([]byte(`{"items":[{"id":"bot_dev","name":"developer","role":"dev","icon":"bot","color":"#000","enabled":true,"default_harness_id":"native","default_effort":"medium","default_permission_mode":"inherit","computer_target":"local","who_can_ask":"owner_only","allowed_skills":[],"project_ids":["proj_ello"],"projects":[{"project_id":"proj_ello","access_role":"member"}],"folder_position":0,"soul_revision":"s1","revision":1,"created_at":"2026-12-27T00:00:00Z","updated_at":"2026-12-27T00:00:00Z"}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/projects":
			_, _ = w.Write([]byte(`{"items":[{"id":"proj_ello","name":"ello","root_path":"/tmp/ello","host_id":"local","is_git_repo":true,"revision":1,"created_at":"2026-12-27T00:00:00Z","updated_at":"2026-12-27T00:00:00Z"}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/bots/bot_dev/memory":
			_, _ = w.Write([]byte(`{"bot_id":"bot_dev","items":[{"uri":"ello://bots/bot_dev/memory/arch","name":"arch","description":"Arch notes","type":"reference","maintenance":"auto","revision":"rev1","updated_at":"2026-12-27T00:00:00Z","status":"archived","source":"owner","code_refs":[]}],"problems":[]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/memory/search":
			_, _ = w.Write([]byte(`{"ok":true,"scope":"bot","items":[{"topic":"arch","description":"Arch notes","type":"reference","revision":"rev1","uri":"ello://bots/bot_dev/memory/arch","scope":"bot","status":"archived","source":"owner","l0_summary":"FTS5 summary","l1_outline":"# Arch","kind":"memory"}],"hits":[{"path":"ello://bots/bot_dev/memory/arch","snippet":"FTS5 hit","score":1.5,"status":"archived","source":"owner","l0_summary":"FTS5 summary","l1_outline":"# Arch","kind":"memory"}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/bots/bot_dev/memory/arch/patch":
			_, _ = w.Write([]byte(`{"uri":"ello://bots/bot_dev/memory/arch","name":"arch","description":"Arch notes","type":"reference","maintenance":"auto","revision":"rev2","updated_at":"2026-12-27T00:00:00Z","body":"Verified text","status":"active","source":"owner","code_refs":[]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/projects/proj_ello/memory/shared/archive":
			_, _ = w.Write([]byte(`{"uri":"ello://projects/proj_ello/memory/shared","name":"shared","description":"Shared","type":"project","maintenance":"auto","revision":"rev3","updated_at":"2026-12-27T00:00:00Z","body":"Old body","status":"superseded","superseded_by":"shared-current","source":"owner","code_refs":[]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/bots/bot_dev/memory/arch/restore":
			_, _ = w.Write([]byte(`{"uri":"ello://bots/bot_dev/memory/arch","name":"arch","description":"Arch notes","type":"reference","maintenance":"auto","revision":"rev4","updated_at":"2026-12-27T00:00:00Z","body":"Restored","status":"active","source":"owner","code_refs":[]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/bots/bot_dev/memory/tidy":
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"tidy_run_id":"mtr_1","bot_id":"bot_dev","status":"running","snapshot_dir":"bots/bot_dev/snapshots/tidy-mtr_1","created_at":"2026-12-27T00:00:00Z"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/bots/bot_dev/memory/rebuild":
			_, _ = w.Write([]byte(`{"ok":true,"scope":"bot","bot_id":"bot_dev","topics_indexed":3,"journals_indexed":1,"sessions_indexed":2,"chunks_indexed":9}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/projects/proj_ello/memory/rebuild":
			_, _ = w.Write([]byte(`{"ok":true,"scope":"project","project_id":"proj_ello","topics_indexed":2,"chunks_indexed":4}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"type":"about:blank","title":"Not Found","status":404,"detail":"unhandled","code":"common.not_found"}`))
		}
	}))
	defer srv.Close()

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("ELLO_URL", srv.URL)
	t.Setenv("ELLO_TOKEN", "etk_host_test")

	run := func(args ...string) string {
		t.Helper()
		out, errOut, err := runCLI(args, nil)
		if err != nil {
			t.Fatalf("ello %s failed: %v (stderr=%s)", strings.Join(args, " "), err, errOut)
		}
		return out
	}

	// 1. list --include-archived
	out := run("memory", "list", "--bot", "developer", "--include-archived")
	if !strings.Contains(out, `"status":"archived"`) {
		t.Fatalf("expected archived topic in list output, got: %s", out)
	}

	// 2. search --include-archive --include-sessions
	out = run("memory", "search", "FTS5", "--bot", "developer", "--include-archive", "--include-sessions")
	if !strings.Contains(out, `"l0_summary":"FTS5 summary"`) {
		t.Fatalf("expected l0_summary in search output, got: %s", out)
	}

	// 3. patch using --old-text-file and --new-text
	oldFile := filepath.Join(home, "old.txt")
	if err := os.WriteFile(oldFile, []byte("Draft text"), 0o600); err != nil {
		t.Fatalf("write oldFile: %v", err)
	}
	out = run("memory", "patch", "arch", "--bot", "developer", "--old-text-file", oldFile, "--new-text", "Verified text", "--expected-revision", "rev1")
	if !strings.Contains(out, `"revision":"rev2"`) {
		t.Fatalf("expected patched revision in output, got: %s", out)
	}

	// 4. archive project topic with --superseded-by and --reason
	out = run("memory", "archive", "shared", "--scope", "project", "--project", "ello", "--superseded-by", "shared-current", "--reason", "Consolidated")
	if !strings.Contains(out, `"superseded_by":"shared-current"`) {
		t.Fatalf("expected superseded_by in archive output, got: %s", out)
	}

	// 5. restore bot topic
	out = run("memory", "restore", "arch", "--bot", "developer")
	if !strings.Contains(out, `"status":"active"`) {
		t.Fatalf("expected active status after restore, got: %s", out)
	}

	// 6. tidy
	out = run("memory", "tidy", "--bot", "developer", "--session", "sess_1")
	if !strings.Contains(out, `"tidy_run_id":"mtr_1"`) {
		t.Fatalf("expected tidy_run_id in tidy output, got: %s", out)
	}

	// 7. rebuild bot & project
	out = run("memory", "rebuild", "--scope", "bot", "--bot", "developer")
	if !strings.Contains(out, `"topics_indexed":3`) {
		t.Fatalf("expected topics_indexed=3 in bot rebuild output, got: %s", out)
	}
	out = run("memory", "rebuild", "--scope", "project", "--project", "ello")
	if !strings.Contains(out, `"topics_indexed":2`) {
		t.Fatalf("expected topics_indexed=2 in project rebuild output, got: %s", out)
	}

	// 8. --dry-run produces plan without hitting server
	mu.Lock()
	beforeDryCount := len(requests)
	mu.Unlock()
	dryOut := run("memory", "patch", "arch", "--bot", "developer", "--old-text", "A", "--new-text", "B", "--dry-run")
	if !strings.Contains(dryOut, `/v1/bots/developer/memory/arch/patch`) {
		t.Fatalf("unexpected dry-run output: %s", dryOut)
	}
	mu.Lock()
	afterDryCount := len(requests)
	mu.Unlock()
	if afterDryCount != beforeDryCount {
		t.Fatalf("dry-run sent unexpected HTTP requests: before=%d after=%d", beforeDryCount, afterDryCount)
	}

	// 9. Validation errors reject missing --old-text and bad --scope.
	if _, _, err := runCLI([]string{"memory", "patch", "arch", "--bot", "developer", "--new-text", "x"}, nil); err == nil {
		t.Fatal("expected validation error when --old-text is missing")
	}
	if _, _, err := runCLI([]string{"memory", "rebuild", "--scope", "personal"}, nil); err == nil {
		t.Fatal("expected validation error for unsupported rebuild scope")
	}

	// Verify recorded HTTP request payloads.
	mu.Lock()
	defer mu.Unlock()
	var sawIncludeArchived, sawSearchFlags, sawPatchBody, sawArchiveBody, sawTidyBody bool
	for _, rq := range requests {
		switch {
		case rq.method == http.MethodGet && rq.path == "/v1/bots/bot_dev/memory" && strings.Contains(rq.query, "include_archived=true"):
			sawIncludeArchived = true
		case rq.method == http.MethodPost && rq.path == "/v1/memory/search":
			if rq.body["include_archive"] == true && rq.body["include_sessions"] == true {
				sawSearchFlags = true
			}
		case rq.method == http.MethodPost && rq.path == "/v1/bots/bot_dev/memory/arch/patch":
			if rq.body["old_text"] == "Draft text" && rq.body["new_text"] == "Verified text" && rq.body["expected_revision"] == "rev1" {
				sawPatchBody = true
			}
		case rq.method == http.MethodPost && rq.path == "/v1/projects/proj_ello/memory/shared/archive":
			if rq.body["superseded_by"] == "shared-current" && rq.body["reason"] == "Consolidated" {
				sawArchiveBody = true
			}
		case rq.method == http.MethodPost && rq.path == "/v1/bots/bot_dev/memory/tidy":
			if rq.body["session_id"] == "sess_1" {
				sawTidyBody = true
			}
		}
	}
	if !sawIncludeArchived || !sawSearchFlags || !sawPatchBody || !sawArchiveBody || !sawTidyBody {
		t.Fatalf("missing expected HTTP payloads: archived=%v search=%v patch=%v archive=%v tidy=%v",
			sawIncludeArchived, sawSearchFlags, sawPatchBody, sawArchiveBody, sawTidyBody)
	}
}

func TestMemoryWriteMetadataFlagsAndFrontmatterPreservation(t *testing.T) {
	var (
		mu       sync.Mutex
		requests []recordedMemoryReq
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		requests = append(requests, recordedMemoryReq{
			method: r.Method,
			path:   r.URL.Path,
			query:  r.URL.RawQuery,
			body:   body,
		})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/bots":
			_, _ = w.Write([]byte(`{"items":[{"id":"bot_dev","name":"developer","role":"dev","icon":"bot","color":"#000","enabled":true,"default_harness_id":"native","default_effort":"medium","default_permission_mode":"inherit","computer_target":"local","who_can_ask":"owner_only","allowed_skills":[],"project_ids":["proj_ello"],"projects":[{"project_id":"proj_ello","access_role":"member"}],"folder_position":0,"soul_revision":"s1","revision":1,"created_at":"2026-12-27T00:00:00Z","updated_at":"2026-12-27T00:00:00Z"}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/projects":
			_, _ = w.Write([]byte(`{"items":[{"id":"proj_ello","name":"ello","root_path":"/tmp/ello","host_id":"local","is_git_repo":true,"revision":1,"created_at":"2026-12-27T00:00:00Z","updated_at":"2026-12-27T00:00:00Z"}]}`))
		case r.Method == http.MethodPut && r.URL.Path == "/v1/bots/bot_dev/memory/conventions":
			_, _ = w.Write([]byte(`{"uri":"ello://bots/bot_dev/memory/conventions","name":"conventions","description":"Commit rules","type":"feedback","maintenance":"manual","revision":"rev1","updated_at":"2026-12-27T00:00:00Z","body":"# Rules","status":"active","source":"owner","code_refs":[]}`))
		case r.Method == http.MethodPut && r.URL.Path == "/v1/bots/bot_dev/memory/frontmatter-note":
			_, _ = w.Write([]byte(`{"uri":"ello://bots/bot_dev/memory/frontmatter-note","name":"frontmatter-note","description":"From FM","type":"user","maintenance":"manual","revision":"rev2","updated_at":"2026-12-27T00:00:00Z","body":"Body text","status":"active","source":"owner","code_refs":[]}`))
		case r.Method == http.MethodPut && r.URL.Path == "/v1/projects/proj_ello/memory/shared-ops":
			_, _ = w.Write([]byte(`{"uri":"ello://projects/proj_ello/memory/shared-ops","name":"shared-ops","description":"Shared ops","type":"project","maintenance":"auto","revision":"rev3","updated_at":"2026-12-27T00:00:00Z","body":"Runbook","status":"active","source":"owner","code_refs":[]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("ELLO_URL", srv.URL)
	t.Setenv("ELLO_TOKEN", "etk_host_test")

	// 1. Explicit --type + --description + --maintenance uses structured PUT payload.
	out, errOut, err := runCLI([]string{
		"memory", "write", "conventions",
		"--bot", "developer",
		"--type", "feedback",
		"--description", "Commit rules",
		"--maintenance", "manual",
		"--content", "# Rules\nUse Conventional Commits.",
	}, nil)
	if err != nil {
		t.Fatalf("memory write with metadata flags failed: %v (stderr=%s)", err, errOut)
	}
	if !strings.Contains(out, `"maintenance":"manual"`) {
		t.Fatalf("expected maintenance=manual in output, got: %s", out)
	}

	// 2. Without --description, content with YAML frontmatter is sent verbatim + optional --type/--maintenance overrides.
	fmContent := "---\ntype: user\ndescription: From FM\nmaintenance: manual\n---\nBody text"
	if _, errOut, err := runCLI([]string{
		"memory", "write", "frontmatter-note",
		"--bot", "developer",
		"--type", "user",
		"--maintenance", "manual",
		"--content", fmContent,
	}, nil); err != nil {
		t.Fatalf("memory write with YAML frontmatter failed: %v (stderr=%s)", err, errOut)
	}

	// 3. Project scope with --description (and omitted --type defaults to "project").
	if _, errOut, err := runCLI([]string{
		"memory", "write", "shared-ops",
		"--scope", "project",
		"--project", "ello",
		"--description", "Shared ops",
		"--content", "Runbook",
	}, nil); err != nil {
		t.Fatalf("project memory write with --description failed: %v (stderr=%s)", err, errOut)
	}

	// 4. Local validation rejects invalid --type, invalid --maintenance, and >120 rune --description.
	for _, badArgs := range [][]string{
		{"memory", "write", "x", "--bot", "developer", "--content", "ok", "--type", "invalid"},
		{"memory", "write", "x", "--bot", "developer", "--content", "ok", "--maintenance", "locked"},
		{"memory", "write", "x", "--bot", "developer", "--content", "ok", "--description", strings.Repeat("a", 121)},
	} {
		if _, _, err := runCLI(badArgs, nil); err == nil {
			t.Fatalf("expected validation error for %v", badArgs)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	var sawStructured, sawFrontmatter, sawProjectDefaultType bool
	for _, rq := range requests {
		switch {
		case rq.method == http.MethodPut && rq.path == "/v1/bots/bot_dev/memory/conventions":
			if rq.body["description"] == "Commit rules" &&
				rq.body["type"] == "feedback" &&
				rq.body["maintenance"] == "manual" &&
				rq.body["body"] == "# Rules\nUse Conventional Commits." &&
				rq.body["content"] == nil {
				sawStructured = true
			}
		case rq.method == http.MethodPut && rq.path == "/v1/bots/bot_dev/memory/frontmatter-note":
			if rq.body["content"] == fmContent &&
				rq.body["type"] == "user" &&
				rq.body["maintenance"] == "manual" &&
				rq.body["description"] == nil {
				sawFrontmatter = true
			}
		case rq.method == http.MethodPut && rq.path == "/v1/projects/proj_ello/memory/shared-ops":
			if rq.body["description"] == "Shared ops" &&
				rq.body["type"] == "project" &&
				rq.body["body"] == "Runbook" {
				sawProjectDefaultType = true
			}
		}
	}
	if !sawStructured || !sawFrontmatter || !sawProjectDefaultType {
		t.Fatalf("missing expected memory write payloads: structured=%v frontmatter=%v projectDefaultType=%v",
			sawStructured, sawFrontmatter, sawProjectDefaultType)
	}
}
