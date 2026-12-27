package builtin

import (
	"bytes"
	"context"
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/agent/compaction"
	"github.com/LunaY77/ello/server/pkg/agent/skill"
	"github.com/LunaY77/ello/server/pkg/agent/tool"
	"github.com/LunaY77/ello/server/pkg/eventbus"
	"github.com/LunaY77/ello/server/pkg/netguard"
)

func TestReadWriteEditAndFileStateProtection(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	fsState := tool.NewFileState()

	writeT := NewWriteTool(dir, fsState)
	readT := NewReadTool(dir, fsState)
	editT := NewEditTool(dir, fsState)

	// Create new file via write.
	res, err := writeT.Execute(context.Background(), json.RawMessage(`{"file_path":"sub/hello.txt","content":"line1\n  indented()\nline3\n"}`))
	if err != nil {
		t.Fatalf("write new file failed: %v", err)
	}
	if !strings.Contains(res.Content, "Created sub/hello.txt") {
		t.Fatalf("unexpected write output: %s", res.Content)
	}

	// Read file back.
	readRes, err := readT.Execute(context.Background(), json.RawMessage(`{"file_path":"sub/hello.txt"}`))
	if err != nil {
		t.Fatalf("read failed: %v", err)
	}
	if !strings.Contains(readRes.Content, "1\tline1") {
		t.Fatalf("unexpected read content: %s", readRes.Content)
	}

	// Edit with indentation-shifted fallback (level 3) and verify unified diff.
	editRes, err := editT.Execute(context.Background(), json.RawMessage(`{"file_path":"sub/hello.txt","old_string":"indented()","new_string":"updated()"}`))
	if err != nil {
		t.Fatalf("edit failed: %v", err)
	}
	if !strings.Contains(editRes.Content, "updated()") {
		t.Fatalf("unexpected edit output: %s", editRes.Content)
	}
	if diffStr, _ := editRes.Metadata["diff"].(string); !strings.Contains(diffStr, "+  updated()") {
		t.Fatalf("expected unified diff preview, got %q", diffStr)
	}

	// External modification must trigger FileState stale-write guard.
	target := filepath.Join(dir, "sub", "hello.txt")
	if err := os.WriteFile(target, []byte("external change\n"), 0o644); err != nil {
		t.Fatalf("external write: %v", err)
	}
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(target, future, future)

	if _, err := writeT.Execute(context.Background(), json.RawMessage(`{"file_path":"sub/hello.txt","content":"overwrite"}`)); err == nil {
		t.Fatal("expected FileState stale-write rejection after external modification")
	}
}

func TestPathGuardBlocksTraversalADSDeviceNamesAndExtendedPrefixes(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	readT := NewReadTool(dir, tool.NewFileState())
	writeT := NewWriteTool(dir, tool.NewFileState())

	forbidden := []string{
		`../escape.txt`,
		`\\?\C:\Windows\win.ini`,
		`\\.\PhysicalDrive0`,
		`\??\C:\secret.txt`,
		`\\server\share\file.txt`,
		`C:relative.txt`,
		`normal.txt:stream`,
		`normal.txt::$DATA`,
		`key.pem.`,
		`trailing `,
		`CON`,
		`CON .txt`,
		`subdir/NUL.log`,
		`COM1.txt`,
	}
	for _, bad := range forbidden {
		args, _ := json.Marshal(map[string]string{"file_path": bad})
		if _, err := readT.Execute(context.Background(), args); err == nil {
			t.Fatalf("read allowed forbidden path %q", bad)
		}
		wArgs, _ := json.Marshal(map[string]string{"file_path": bad, "content": "x"})
		if _, err := writeT.Execute(context.Background(), wArgs); err == nil {
			t.Fatalf("write allowed forbidden path %q", bad)
		}
	}
}

func TestGlobAndGrepPureGoAndRipgrep(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pkg", "alpha.go"), []byte("package pkg\n// hello Needle\nfunc Alpha() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pkg", "beta.txt"), []byte("nothing here\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	globT := NewGlobTool(dir)
	gRes, err := globT.Execute(context.Background(), json.RawMessage(`{"pattern":"**/*.go"}`))
	if err != nil {
		t.Fatalf("glob failed: %v", err)
	}
	if !strings.Contains(gRes.Content, "pkg/alpha.go") {
		t.Fatalf("unexpected glob output: %s", gRes.Content)
	}

	// Test pure-Go grep fallback across all three output modes.
	pureGrep := NewPureGoGrepTool(dir)
	for _, raw := range []string{
		`{"pattern":"needle","-i":true,"output_mode":"files_with_matches"}`,
		`{"pattern":"Needle","output_mode":"content","-A":1}`,
		`{"pattern":"Needle","output_mode":"count"}`,
	} {
		res, gErr := pureGrep.Execute(context.Background(), json.RawMessage(raw))
		if gErr != nil {
			t.Fatalf("pure-Go grep %s failed: %v", raw, gErr)
		}
		if !strings.Contains(res.Content, "pkg/alpha.go") {
			t.Fatalf("expected pkg/alpha.go in grep %s, got %s", raw, res.Content)
		}
	}

	// Test default grep (with rg --end-of-options if installed, pure-Go otherwise) using a dash-prefixed pattern.
	defaultGrep := NewGrepTool(dir)
	if _, err := defaultGrep.Execute(context.Background(), json.RawMessage(`{"pattern":"-not-a-flag"}`)); err != nil {
		t.Fatalf("dash-prefixed pattern failed (end-of-options check): %v", err)
	}
}

func TestBashToolRedactionAndBackgroundOutput(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	shells := NewShellManager()
	defer func() { _ = shells.Close(context.Background()) }()

	redactor := eventbus.NewSecretRedactor()
	bashT := NewBashTool(dir, shells, redactor)
	outT := NewBashOutputTool(shells, redactor)

	// Foreground secret redaction.
	res, err := bashT.Execute(context.Background(), json.RawMessage(`{"command":"echo token=sk-proj-secretvalue1234567890abcdef"}`))
	if err != nil {
		t.Fatalf("bash foreground failed: %v", err)
	}
	if strings.Contains(res.Content, "sk-proj-secretvalue1234567890abcdef") {
		t.Fatalf("bash output leaked secret: %s", res.Content)
	}
	if !strings.Contains(res.Content, "[REDACTED]") {
		t.Fatalf("expected redacted marker in output: %s", res.Content)
	}

	// Background shell + bash_output.
	bgRes, err := bashT.Execute(context.Background(), json.RawMessage(`{"command":"echo bg-ok","run_in_background":true}`))
	if err != nil {
		t.Fatalf("bash background failed: %v", err)
	}
	taskID, _ := bgRes.Metadata["task_id"].(string)
	if taskID == "" {
		t.Fatalf("expected task_id, got %+v", bgRes.Metadata)
	}
	readArgs, _ := json.Marshal(map[string]any{"task_id": taskID, "timeout": 5})
	outRes, err := outT.Execute(context.Background(), readArgs)
	if err != nil {
		t.Fatalf("bash_output failed: %v", err)
	}
	if !strings.Contains(outRes.Content, "bg-ok") {
		t.Fatalf("expected bg-ok in bash_output, got %s", outRes.Content)
	}
}

type fakeCallbacks struct {
	entries map[string]MemoryEntry
}

type fakeMemoryStoreAdapter struct {
	cb         *fakeCallbacks
	lastSearch MemorySearchInput
}

func (m *fakeMemoryStoreAdapter) Search(_ context.Context, in MemorySearchInput) (MemorySearchResult, error) {
	m.lastSearch = in
	var hits []MemorySearchHit
	needle := strings.ToLower(strings.TrimSpace(in.Query))
	for _, e := range m.cb.entries {
		entryScope := e.Scope
		if entryScope == "" || entryScope == "global" {
			entryScope = MemoryScopeBot
		}
		if entryScope != in.Scope {
			continue
		}
		if strings.Contains(strings.ToLower(e.Name), needle) ||
			strings.Contains(strings.ToLower(e.Description), needle) ||
			strings.Contains(strings.ToLower(e.Body), needle) {
			hits = append(hits, MemorySearchHit{
				Topic:       e.Name,
				Description: e.Description,
				Type:        e.Type,
				Revision:    e.Revision,
				Path:        "ello://" + in.Scope + "/memory/" + e.Name,
				Scope:       in.Scope,
				Snippet:     e.Body,
				Score:       1.0,
			})
		}
		if in.Limit > 0 && len(hits) >= in.Limit {
			break
		}
	}
	return MemorySearchResult{Scope: in.Scope, Hits: hits}, nil
}

func (m *fakeMemoryStoreAdapter) List(ctx context.Context) ([]MemoryEntry, error) {
	return m.cb.List(ctx)
}

func (m *fakeMemoryStoreAdapter) Read(ctx context.Context, name string) (MemoryEntry, error) {
	return m.cb.Read(ctx, name)
}

func (m *fakeMemoryStoreAdapter) Write(ctx context.Context, in MemoryWriteInput) (MemoryWriteResult, error) {
	return m.cb.Write(ctx, in)
}

func (m *fakeMemoryStoreAdapter) Delete(ctx context.Context, name, expectedRev string) (MemoryWriteResult, error) {
	return m.cb.Delete(ctx, name, expectedRev)
}

func (f *fakeCallbacks) List(_ context.Context) ([]MemoryEntry, error) {
	out := make([]MemoryEntry, 0, len(f.entries))
	for _, e := range f.entries {
		out = append(out, e)
	}
	return out, nil
}

func (f *fakeCallbacks) Read(_ context.Context, name string) (MemoryEntry, error) {
	e, ok := f.entries[name]
	if !ok {
		return MemoryEntry{}, agent.NewError(agent.ErrKindTool, "not found")
	}
	return e, nil
}

func (f *fakeCallbacks) Write(_ context.Context, in MemoryWriteInput) (MemoryWriteResult, error) {
	key := in.Name
	if in.Scope == MemoryScopeProject {
		key = "project:" + in.Name
	}
	f.entries[key] = MemoryEntry{
		Name:        in.Name,
		Type:        in.Type,
		Description: in.Description,
		Body:        in.Body,
		Scope:       in.Scope,
		Revision:    "r1",
	}
	return MemoryWriteResult{Name: in.Name, Operation: "created", Revision: "r1"}, nil
}

func (f *fakeCallbacks) Delete(_ context.Context, name, _ string) (MemoryWriteResult, error) {
	delete(f.entries, name)
	return MemoryWriteResult{Name: name, Operation: "deleted"}, nil
}

func (f *fakeCallbacks) RunSubagent(_ context.Context, req SubagentRequest) (SubagentResponse, error) {
	return SubagentResponse{SubagentID: "sub_1", Role: req.Role, Status: "completed", Turns: 1, Summary: "ok"}, nil
}

func (f *fakeCallbacks) Status(_ context.Context, id string) (TaskInfo, error) {
	return TaskInfo{TaskID: id, Status: "running"}, nil
}

func (f *fakeCallbacks) Wait(_ context.Context, id string) (TaskInfo, error) {
	return TaskInfo{TaskID: id, Status: "completed", Content: "done"}, nil
}

func (f *fakeCallbacks) Cancel(_ context.Context, id string) (TaskInfo, error) {
	return TaskInfo{TaskID: id, Status: "cancelled"}, nil
}

func (f *fakeCallbacks) Search(_ context.Context, req WebSearchRequest) (WebSearchResponse, error) {
	return WebSearchResponse{
		Summary:  "Found docs for " + req.Query,
		Provider: "fake",
		Sources: []WebSearchSource{
			{Title: "Good", URL: "https://go.dev/doc"},
			{Title: "Bad", URL: "file:///etc/passwd"},
		},
	}, nil
}

func TestRegisterAllAndCallbackToolsIncludingSSRFGuard(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	skillDir := filepath.Join(dir, "skills")
	_ = os.MkdirAll(filepath.Join(skillDir, "demo"), 0o755)
	_ = os.WriteFile(filepath.Join(skillDir, "demo", skill.SkillFileName), []byte("---\nname: demo\ndescription: Demo skill\n---\nSteps here"), 0o644)

	cb := &fakeCallbacks{entries: make(map[string]MemoryEntry)}
	memStore := &fakeMemoryStoreAdapter{cb: cb}
	ledger := compaction.NewWorkingLedger(nil, nil)
	reg, err := tool.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	err = RegisterAll(reg, Dependencies{
		WorkDir:        dir,
		Memory:         memStore,
		Plan:           ledger,
		Skills:         skill.NewLoader([]skill.SourceDir{{Level: skill.LevelProject, Dir: skillDir}}, nil),
		SubagentRunner: cb,
		Tasks:          cb,
		WebSearcher:    cb,
	})
	if err != nil {
		t.Fatalf("RegisterAll failed: %v", err)
	}
	if len(reg.Names()) != 18 {
		t.Fatalf("expected 18 registered builtin tools when all deps set, got %d: %v", len(reg.Names()), reg.Names())
	}

	// Verify nil optional capabilities (SubagentRunner, Tasks, WebSearcher) are omitted.
	minimalReg, err := tool.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	if err := RegisterAll(minimalReg, Dependencies{WorkDir: dir}); err != nil {
		t.Fatalf("RegisterAll minimal failed: %v", err)
	}
	if len(minimalReg.Names()) != 13 {
		t.Fatalf("expected 13 core builtin tools without optional deps, got %d: %v", len(minimalReg.Names()), minimalReg.Names())
	}
	for _, omitted := range []string{"spawn_subagent", "task_status", "task_wait", "task_cancel", "web_search"} {
		if _, ok := minimalReg.Get(omitted); ok {
			t.Fatalf("unconfigured optional tool %q should not be registered", omitted)
		}
	}

	// Memory round-trip (bot + project scopes, memory_search, and global -> bot alias).
	mw, _ := reg.Get("memory_write")
	if _, err := mw.Execute(context.Background(), json.RawMessage(`{"name":"rule","description":"d","type":"feedback","body":"prefer synctest"}`)); err != nil {
		t.Fatalf("memory_write default bot scope failed: %v", err)
	}
	if _, err := mw.Execute(context.Background(), json.RawMessage(`{"name":"global_alias","description":"d2","type":"user","body":"mapped to bot","scope":"global"}`)); err != nil {
		t.Fatalf("memory_write global->bot alias failed: %v", err)
	}
	if cb.entries["global_alias"].Scope != "bot" {
		t.Fatalf("expected global scope to map to bot, got %q", cb.entries["global_alias"].Scope)
	}
	if _, err := mw.Execute(context.Background(), json.RawMessage(`{"name":"arch","description":"proj arch","type":"project","body":"dual pool sqlite","scope":"project"}`)); err != nil {
		t.Fatalf("memory_write project scope failed: %v", err)
	}
	mr, _ := reg.Get("memory_read")
	if res, err := mr.Execute(context.Background(), json.RawMessage(`{"name":"rule"}`)); err != nil || !strings.Contains(res.Content, "rev r1") {
		t.Fatalf("memory_read bot scope failed: %v %s", err, res.Content)
	}
	if res, err := mr.Execute(context.Background(), json.RawMessage(`{"name":"arch","scope":"project"}`)); err != nil || !strings.Contains(res.Content, "dual pool sqlite") {
		t.Fatalf("memory_read project scope failed: %v %s", err, res.Content)
	}
	ms, ok := reg.Get("memory_search")
	if !ok {
		t.Fatal("expected memory_search tool to be registered")
	}
	for _, toolName := range []string{"memory_search", "memory_read", "memory_write", "memory_delete"} {
		tl, exists := reg.Get(toolName)
		if !exists {
			t.Fatalf("missing tool %s", toolName)
		}
		schemaStr := string(tl.Schema())
		if !strings.Contains(schemaStr, `["bot", "project"]`) && !strings.Contains(schemaStr, `["bot","project"]`) {
			t.Fatalf("tool %s schema must advertise [\"bot\", \"project\"] enum: %s", toolName, schemaStr)
		}
		if strings.Contains(schemaStr, `"global"`) {
			t.Fatalf("tool %s schema must not advertise non-canonical \"global\" enum: %s", toolName, schemaStr)
		}
	}
	searchRes, err := ms.Execute(context.Background(), json.RawMessage(`{"query":"synctest","scope":"bot","limit":5,"include_archive":true,"include_sessions":true}`))
	if err != nil || !strings.Contains(searchRes.Content, "rule") {
		t.Fatalf("memory_search bot scope failed: err=%v content=%q", err, searchRes.Content)
	}
	if !memStore.lastSearch.IncludeArchive || !memStore.lastSearch.IncludeSessions || memStore.lastSearch.Limit != 5 || memStore.lastSearch.Scope != "bot" {
		t.Fatalf("memory_search options not forwarded: %+v", memStore.lastSearch)
	}
	projSearchRes, err := ms.Execute(context.Background(), json.RawMessage(`{"query":"sqlite","scope":"project"}`))
	if err != nil || !strings.Contains(projSearchRes.Content, "arch") {
		t.Fatalf("memory_search project scope failed: err=%v content=%q", err, projSearchRes.Content)
	}
	md, _ := reg.Get("memory_delete")
	if _, err := md.Execute(context.Background(), json.RawMessage(`{"name":"arch","expected_revision":"r1","scope":"project"}`)); err != nil {
		t.Fatalf("memory_delete project scope failed: %v", err)
	}
	if _, stillThere := cb.entries["project:arch"]; stillThere {
		t.Fatal("expected project:arch to be deleted")
	}

	// Plan update writes to WorkingLedger.
	pu, _ := reg.Get("plan_update")
	if _, err := pu.Execute(context.Background(), json.RawMessage(`{"steps":[{"title":"Step 1","status":"done"}]}`)); err != nil {
		t.Fatalf("plan_update failed: %v", err)
	}
	if len(ledger.Plan()) != 1 {
		t.Fatalf("expected ledger plan updated, got %+v", ledger.Plan())
	}

	// Skill tool loads demo skill.
	sk, _ := reg.Get("skill")
	if res, err := sk.Execute(context.Background(), json.RawMessage(`{"skill":"demo"}`)); err != nil || !strings.Contains(res.Content, "Steps here") {
		t.Fatalf("skill tool failed: %v %s", err, res.Content)
	}

	// Subagent depth limit enforcement.
	nested := NewSpawnSubagentTool(cb, MaxSubagentDepth)
	if _, err := nested.Execute(context.Background(), json.RawMessage(`{"prompt":"nested"}`)); err == nil {
		t.Fatal("expected nested subagent to be rejected")
	}

	// Web search blocks SSRF endpoint and strips file:// source URLs.
	ws, _ := reg.Get("web_search")
	if _, err := ws.Execute(context.Background(), json.RawMessage(`{"query":"go","endpoint":"http://169.254.169.254/latest/meta-data"}`)); !agent.IsKind(err, agent.ErrKindSecurity) {
		t.Fatalf("expected SSRF endpoint blocked with ErrKindSecurity, got %v", err)
	}
	wsRes, err := ws.Execute(context.Background(), json.RawMessage(`{"query":"golang"}`))
	if err != nil {
		t.Fatalf("web_search valid query failed: %v", err)
	}
	if !strings.Contains(wsRes.Content, "https://go.dev/doc") || strings.Contains(wsRes.Content, "file:///etc/passwd") {
		t.Fatalf("unexpected web_search output: %s", wsRes.Content)
	}
}

func TestBashToolStripsSensitiveHostEnv(t *testing.T) {
	secrets := map[string]string{
		"ELLO_API_TOKEN":        "secret-ello-api-token-probe",
		"ELLO_MASTER_KEY":       "secret-ello-master-key-probe",
		"ELLO_SECRET_SIGNING":   "secret-ello-signing-probe",
		"OPENAI_API_KEY":        "sk-openai-env-probe-123456",
		"ANTHROPIC_API_KEY":     "sk-ant-env-probe-123456",
		"GEMINI_API_KEY":        "AIzaSyGeminiEnvProbe123456",
		"GOOGLE_API_KEY":        "AIzaSyGoogleEnvProbe123456",
		"AWS_SECRET_ACCESS_KEY": "aws-secret-probe-123456",
		"GITHUB_TOKEN":          "ghp_probe1234567890",
		"CUSTOM_SERVICE_TOKEN":  "custom-token-probe",
	}
	for k, v := range secrets {
		t.Setenv(k, v)
	}
	t.Setenv("ELLO_SAFE_NONSECRET_VAR", "visible-value")

	cmd := buildShellCommand(context.Background(), t.TempDir(), "echo ok", nil, nil)
	if cmd.Env == nil {
		t.Fatal("cmd.Env must never be nil")
	}
	joined := strings.Join(cmd.Env, "\n")
	for k, v := range secrets {
		if strings.Contains(joined, k+"=") || strings.Contains(joined, v) {
			t.Fatalf("sanitized shell cmd.Env leaked %s", k)
		}
	}
	if !strings.Contains(joined, "ELLO_SAFE_NONSECRET_VAR=visible-value") {
		t.Fatal("expected non-secret env var to remain visible")
	}

	bashT := NewBashTool(t.TempDir(), nil, nil)
	var shellCmd string
	if runtime.GOOS == "windows" {
		shellCmd = `Write-Output "$env:ELLO_API_TOKEN|$env:ELLO_MASTER_KEY|$env:OPENAI_API_KEY|$env:ANTHROPIC_API_KEY|$env:GITHUB_TOKEN|$env:ELLO_SAFE_NONSECRET_VAR"`
	} else {
		shellCmd = `printf '%s|%s|%s|%s|%s|%s\n' "$ELLO_API_TOKEN" "$ELLO_MASTER_KEY" "$OPENAI_API_KEY" "$ANTHROPIC_API_KEY" "$GITHUB_TOKEN" "$ELLO_SAFE_NONSECRET_VAR"`
	}
	raw, _ := json.Marshal(map[string]any{"command": shellCmd})
	res, err := bashT.Execute(context.Background(), raw)
	if err != nil {
		t.Fatalf("bash execute failed: %v", err)
	}
	for k, v := range secrets {
		if strings.Contains(res.Content, v) {
			t.Fatalf("subprocess leaked host secret %s in output: %q", k, res.Content)
		}
	}
	if !strings.Contains(res.Content, "|||||visible-value") {
		t.Fatalf("expected stripped secrets and preserved non-secret var, got %q", res.Content)
	}
}

type countingSearcher struct {
	calls atomic.Int32
}

func (c *countingSearcher) Search(_ context.Context, req WebSearchRequest) (WebSearchResponse, error) {
	c.calls.Add(1)
	return WebSearchResponse{
		Summary:  "ok:" + req.Query,
		Provider: "stub",
		Sources: []WebSearchSource{
			{Title: "Public", URL: "https://pkg.go.dev/net/http"},
			{Title: "Loopback", URL: "http://127.0.0.1:8080/admin"},
			{Title: "Metadata", URL: "https://169.254.169.254/latest/meta-data/"},
		},
	}, nil
}

type stubResolver struct {
	ips []netip.Addr
}

func (r stubResolver) LookupNetIP(_ context.Context, _, _ string) ([]netip.Addr, error) {
	return r.ips, nil
}

func TestWebSearchBlocksAllSSRFEndpointsAndSafeHTTPClient(t *testing.T) {
	t.Parallel()
	searcher := &countingSearcher{}
	ws := NewWebSearchTool(searcher, &netguard.OutboundPolicy{
		HasCredentials:     false,
		AllowCleartextMode: netguard.BindModePublic,
		AllowQuery:         true,
	})

	blockedEndpoints := []string{
		"http://127.0.0.1:8080/internal/admin",
		"http://localhost:8080/api/v1/secrets",
		"https://169.254.169.254/latest/meta-data/",
		"https://10.0.0.1/internal",
		"https://172.16.0.5/internal",
		"https://192.168.1.1/router",
		"https://100.64.0.1/tailscale",
		"https://[::1]/admin",
		"https://[fc00::1]/ula",
		"https://0.0.0.0/unspec",
		"https://224.0.0.1/multicast",
		"http://2130706433/decimal-loopback",
		"https://metadata.google.internal/computeMetadata/v1/",
	}
	for _, ep := range blockedEndpoints {
		raw, _ := json.Marshal(map[string]any{"query": "test", "endpoint": ep})
		_, err := ws.Execute(context.Background(), raw)
		if !agent.IsKind(err, agent.ErrKindSecurity) {
			t.Fatalf("expected SSRF endpoint %q blocked with ErrKindSecurity, got %v", ep, err)
		}
	}
	if searcher.calls.Load() != 0 {
		t.Fatalf("expected 0 searcher calls for blocked endpoints, got %d", searcher.calls.Load())
	}

	// Default policy (HasCredentials=true) blocks cleartext http even to public hosts.
	strictWS := NewWebSearchTool(searcher, nil)
	rawHTTP, _ := json.Marshal(map[string]any{"query": "test", "endpoint": "http://api.example.com/search"})
	if _, err := strictWS.Execute(context.Background(), rawHTTP); !agent.IsKind(err, agent.ErrKindSecurity) {
		t.Fatalf("expected cleartext http endpoint blocked with credentials, got %v", err)
	}

	// Valid public HTTPS endpoint passes and filters non-public source URLs.
	rawOK, _ := json.Marshal(map[string]any{"query": "go", "endpoint": "https://api.example.com/search"})
	res, err := strictWS.Execute(context.Background(), rawOK)
	if err != nil {
		t.Fatalf("expected public HTTPS endpoint to succeed, got %v", err)
	}
	if !strings.Contains(res.Content, "https://pkg.go.dev/net/http") ||
		strings.Contains(res.Content, "127.0.0.1") ||
		strings.Contains(res.Content, "169.254.169.254") {
		t.Fatalf("unexpected filtered sources: %s", res.Content)
	}

	// Safe HTTP client helper blocks DNS rebinding to private/loopback IPs.
	client := NewSafeWebSearchHTTPClient(5*time.Second, true)
	if client == nil || client.CheckRedirect == nil {
		t.Fatal("expected non-nil SSRF-safe HTTP client with CheckRedirect")
	}
	dialFn := netguard.NewPublicSSRFDialContext(nil, stubResolver{ips: []netip.Addr{netip.MustParseAddr("127.0.0.1")}})
	if _, dErr := dialFn(context.Background(), "tcp", "rebind.example.com:443"); dErr == nil {
		t.Fatal("expected DialContext to reject DNS resolution to 127.0.0.1")
	}
}

func TestWindowsShellSelectionRejectsWSLStubs(t *testing.T) {
	t.Parallel()
	wslPaths := []string{
		`C:\Windows\System32\bash.exe`,
		`c:\windows\system32\bash.exe`,
		`C:\Windows\SysWOW64\bash.exe`,
		`C:\Users\me\AppData\Local\Microsoft\WindowsApps\bash.exe`,
	}
	for _, p := range wslPaths {
		if err := ValidateWindowsShellPath(p); err == nil {
			t.Fatalf("expected WSL stub %q to be rejected", p)
		}
	}
	if err := ValidateWindowsShellPath(`C:\Program Files\Git\bin\bash.exe`); err != nil {
		t.Fatalf("expected explicit Git Bash path to be allowed, got %v", err)
	}
	if runtime.GOOS != "windows" {
		return
	}
	bin, _ := resolveShellBinary("Write-Output ok")
	if isForbiddenWindowsWSLStub(bin) {
		t.Fatalf("Windows default shell resolved to forbidden WSL stub: %q", bin)
	}
	if strings.EqualFold(filepath.Base(bin), "bash.exe") {
		t.Fatalf("Windows default shell must not resolve to bash.exe, got %q", bin)
	}
}

type staticMemoryStore struct {
	res MemoryWriteResult
}

func (s staticMemoryStore) Search(context.Context, MemorySearchInput) (MemorySearchResult, error) {
	return MemorySearchResult{}, nil
}
func (s staticMemoryStore) List(context.Context) ([]MemoryEntry, error) { return nil, nil }
func (s staticMemoryStore) Read(context.Context, string) (MemoryEntry, error) {
	return MemoryEntry{}, nil
}

func (s staticMemoryStore) Write(context.Context, MemoryWriteInput) (MemoryWriteResult, error) {
	return s.res, nil
}

func (s staticMemoryStore) Delete(context.Context, string, string) (MemoryWriteResult, error) {
	return s.res, nil
}

func TestMemoryWriteEmptyOperationNoPanic(t *testing.T) {
	t.Parallel()
	cases := []MemoryWriteResult{
		{Name: "rule", Revision: "r1", Unchanged: true, Operation: ""},
		{Name: "rule", Revision: "r2", Unchanged: false, Operation: ""},
	}
	for _, tc := range cases {
		mw := NewMemoryWriteTool(staticMemoryStore{res: tc})
		res, err := mw.Execute(context.Background(), json.RawMessage(`{"name":"rule","description":"d","type":"feedback","body":"b"}`))
		if err != nil {
			t.Fatalf("MemoryWriteTool failed for %+v: %v", tc, err)
		}
		if res.Content == "" {
			t.Fatalf("expected non-empty content for %+v", tc)
		}
	}
}

func TestShellStreamingHeadTailCaptureUTF8SafeAndBackgroundReclaim(t *testing.T) {
	t.Parallel()
	capBuf := newHeadTailCapture(100, 100)
	unit := []byte("中文🚀ABC")
	// Write ~200 KB of multi-byte UTF-8 text in small chunks.
	chunk := bytes.Repeat(unit, 100)
	for range 200 {
		if _, err := capBuf.Write(chunk); err != nil {
			t.Fatalf("Write failed: %v", err)
		}
	}
	if len(capBuf.head) > 100 || len(capBuf.tail) > 100 {
		t.Fatalf("headTailCapture exceeded memory bounds: head=%d tail=%d", len(capBuf.head), len(capBuf.tail))
	}
	rendered := capBuf.String()
	if !utf8.ValidString(rendered) {
		t.Fatalf("headTailCapture split UTF-8 rune: %q", rendered)
	}
	if !strings.Contains(rendered, "bytes omitted") {
		t.Fatalf("expected omitted marker, got %q", rendered)
	}

	// Verify backgroundShell compacts and reclaims unread buffer after consumeUnread.
	bg := &backgroundShell{}
	for range 30 {
		bg.appendUnreadLocked(bytes.Repeat([]byte("你好世界🔥"), 256))
	}
	if len(bg.unread) > maxBackgroundUnreadBytes {
		t.Fatalf("backgroundShell unread exceeded cap: %d > %d", len(bg.unread), maxBackgroundUnreadBytes)
	}
	out, _, err := bg.consumeUnread()
	if err != nil {
		t.Fatalf("consumeUnread failed: %v", err)
	}
	if !utf8.ValidString(out) {
		t.Fatalf("backgroundShell output split UTF-8 rune")
	}
	if !strings.Contains(out, "leading bytes omitted") {
		t.Fatalf("expected leading bytes omitted marker, got len=%d", len(out))
	}
	if bg.unread != nil || bg.droppedBytes != 0 {
		t.Fatalf("expected unread buffer reclaimed after consumeUnread, got len=%d dropped=%d", len(bg.unread), bg.droppedBytes)
	}
}

func TestGrepRGJSONHyphenColonPureGoMultilineAndNegatedGlob(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	hyphenDir := filepath.Join(dir, "my-app")
	if err := os.MkdirAll(hyphenDir, 0o755); err != nil {
		t.Fatal(err)
	}
	hyphenFile := filepath.Join(hyphenDir, "foo-bar.go")
	if err := os.WriteFile(hyphenFile, []byte("line1\nhost:8080:path\nMATCH_TARGET\nafter-ctx\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	multiFile := filepath.Join(dir, "multi.txt")
	if err := os.WriteFile(multiFile, []byte("header\nalpha\nbeta\nfooter\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	skipFile := filepath.Join(dir, "skip_me.go")
	if err := os.WriteFile(skipFile, []byte("MATCH_TARGET\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Verify buildRGArgs uses --glob=<g> and --json for content mode.
	rgArgs := buildRGArgs(grepArgs{Pattern: "foo", Glob: "*.go,!-weird.go", OutputMode: "content", Before: 1, After: 1}, ".")
	joinedArgs := strings.Join(rgArgs, " ")
	if !strings.Contains(joinedArgs, "--glob=*.go") || !strings.Contains(joinedArgs, "--glob=!-weird.go") {
		t.Fatalf("expected --glob=<g> format in rgArgs, got %v", rgArgs)
	}
	if !strings.Contains(joinedArgs, "--json") {
		t.Fatalf("expected --json in rgArgs for content mode, got %v", rgArgs)
	}

	// Verify rg --json parser accurately parses hyphenated paths and colons in context lines.
	jsonLines := []string{
		`{"type":"context","data":{"path":{"text":"my-app/foo-bar.go"},"lines":{"text":"host:8080:path\n"},"line_number":2}}`,
		`{"type":"match","data":{"path":{"text":"my-app/foo-bar.go"},"lines":{"text":"MATCH_TARGET\n"},"line_number":3}}`,
		`{"type":"context","data":{"path":{"text":"my-app/foo-bar.go"},"lines":{"text":"after-ctx\n"},"line_number":4}}`,
	}
	parsed := parseRGJSONLines(nil, jsonLines)
	if len(parsed) != 3 {
		t.Fatalf("expected 3 parsed lines, got %+v", parsed)
	}
	if parsed[0].Path != "my-app/foo-bar.go" || parsed[0].Line != 2 || parsed[0].IsMatch || parsed[0].Text != "host:8080:path" {
		t.Fatalf("mis-parsed context line with hyphen path and colons: %+v", parsed[0])
	}
	if parsed[1].Path != "my-app/foo-bar.go" || parsed[1].Line != 3 || !parsed[1].IsMatch {
		t.Fatalf("mis-parsed match line: %+v", parsed[1])
	}

	// Verify pure-Go multiline: true matches across lines with accurate line numbers.
	pureGrep := NewPureGoGrepTool(dir)
	mRes, err := pureGrep.Execute(context.Background(), json.RawMessage(`{"pattern":"alpha\\nbeta","multiline":true,"output_mode":"content","-B":1,"-A":1}`))
	if err != nil {
		t.Fatalf("pure-Go multiline grep failed: %v", err)
	}
	if !strings.Contains(mRes.Content, "multi.txt:2:alpha") || !strings.Contains(mRes.Content, "multi.txt:3:beta") || !strings.Contains(mRes.Content, "multi.txt-1-header") {
		t.Fatalf("unexpected multiline grep output: %s", mRes.Content)
	}
	cRes, err := pureGrep.Execute(context.Background(), json.RawMessage(`{"pattern":"alpha\\nbeta","multiline":true,"output_mode":"count"}`))
	if err != nil || !strings.Contains(cRes.Content, "multi.txt:1") {
		t.Fatalf("unexpected multiline count output: err=%v content=%s", err, cRes.Content)
	}

	// Verify pure-Go !glob exclusion filter.
	gRes, err := pureGrep.Execute(context.Background(), json.RawMessage(`{"pattern":"MATCH_TARGET","glob":"*.go,!skip_me.go"}`))
	if err != nil {
		t.Fatalf("pure-Go !glob grep failed: %v", err)
	}
	if !strings.Contains(gRes.Content, "my-app/foo-bar.go") || strings.Contains(gRes.Content, "skip_me.go") {
		t.Fatalf("expected skip_me.go excluded by !glob, got %s", gRes.Content)
	}
}

func TestGlobMultiSegmentAndBraceMatching(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	files := []string{
		"main.go",
		"README.md",
		"pkg/a/service.go",
		"pkg/a/service_test.go",
		"pkg/a/notes.txt",
		"pkg/b/handler.ts",
		"pkg/b/handler.tsx",
	}
	for _, rel := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(full, []byte("package demo\n// NEEDLE_TOKEN\n"), 0o600); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}

	globTool := NewGlobTool(dir)
	res, err := globTool.Execute(context.Background(), json.RawMessage(`{"pattern":"**/*.go"}`))
	if err != nil {
		t.Fatalf("glob **/*.go failed: %v", err)
	}
	for _, want := range []string{"main.go", "pkg/a/service.go", "pkg/a/service_test.go"} {
		if !strings.Contains(res.Content, want) {
			t.Errorf("glob **/*.go missing %q in:\n%s", want, res.Content)
		}
	}
	for _, unwanted := range []string{"README.md", "notes.txt", "handler.ts", "handler.tsx"} {
		if strings.Contains(res.Content, unwanted) {
			t.Errorf("glob **/*.go falsely matched %q in:\n%s", unwanted, res.Content)
		}
	}

	braceRes, err := globTool.Execute(context.Background(), json.RawMessage(`{"pattern":"pkg/**/*.{ts,tsx}"}`))
	if err != nil {
		t.Fatalf("glob brace alternation failed: %v", err)
	}
	if !strings.Contains(braceRes.Content, "pkg/b/handler.ts") || !strings.Contains(braceRes.Content, "pkg/b/handler.tsx") {
		t.Fatalf("glob brace missing expected files: %s", braceRes.Content)
	}
	if strings.Contains(braceRes.Content, "service.go") || strings.Contains(braceRes.Content, "notes.txt") {
		t.Fatalf("glob brace falsely matched non-ts files: %s", braceRes.Content)
	}

	// Verify pure-Go grep multi-segment glob filter excludes non-matching files at the same depth.
	pureGrep := NewPureGoGrepTool(dir)
	gRes, err := pureGrep.Execute(context.Background(), json.RawMessage(`{"pattern":"NEEDLE_TOKEN","glob":"**/*.go,!**/*_test.go"}`))
	if err != nil {
		t.Fatalf("pure-Go grep **/*.go failed: %v", err)
	}
	if !strings.Contains(gRes.Content, "pkg/a/service.go") || !strings.Contains(gRes.Content, "main.go") {
		t.Fatalf("pure-Go grep missing expected .go files: %s", gRes.Content)
	}
	for _, excluded := range []string{"service_test.go", "notes.txt", "README.md", "handler.ts"} {
		if strings.Contains(gRes.Content, excluded) {
			t.Fatalf("pure-Go grep falsely matched %q: %s", excluded, gRes.Content)
		}
	}
}

func TestShellManagerPrunesExitedShells(t *testing.T) {
	t.Parallel()
	mgr := NewShellManager()
	mgr.maxRetainedExit = 2

	dir := t.TempDir()
	ctx := context.Background()
	for range 4 {
		id, err := mgr.Start(ctx, dir, "echo done")
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		for {
			_, code, err := mgr.ReadNew(ctx, id, nil, false, 5*time.Second)
			if err != nil {
				t.Fatalf("ReadNew(%s): %v", id, err)
			}
			if code != nil {
				break
			}
		}
	}
	mgr.mu.RLock()
	count := len(mgr.shells)
	mgr.mu.RUnlock()
	if count > 2 {
		t.Fatalf("expected exited shells bounded to <= 2, got %d", count)
	}
	if pruned := mgr.PruneExited(0); pruned != count {
		t.Fatalf("PruneExited(0) = %d, want %d", pruned, count)
	}
}

func TestBashToolExtraEnvAndRedaction(t *testing.T) {
	dir := t.TempDir()
	binDir := filepath.Join(dir, "custom-bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatalf("mkdir custom-bin: %v", err)
	}

	var cmdStr string
	var bgCmdStr string
	if runtime.GOOS == "windows" {
		stubPath := filepath.Join(binDir, "samplecli.cmd")
		if err := os.WriteFile(stubPath, []byte("@echo off\r\necho samplecli-ok\r\n"), 0o644); err != nil {
			t.Fatalf("write samplecli.cmd: %v", err)
		}
		cmdStr = `samplecli; Write-Output ("CMD=" + $env:SAMPLE_CLI_COMMAND); Write-Output ("TOK=" + $env:SAMPLE_RUN_TOKEN); Write-Output ("BLK=" + $env:UNLISTED_TOKEN); Write-Error ("ERRTOK=" + $env:SAMPLE_RUN_TOKEN)`
		bgCmdStr = `samplecli; Write-Output ("BGTOK=" + $env:SAMPLE_RUN_TOKEN)`
	} else {
		stubPath := filepath.Join(binDir, "samplecli")
		if err := os.WriteFile(stubPath, []byte("#!/bin/sh\necho samplecli-ok\n"), 0o755); err != nil {
			t.Fatalf("write samplecli: %v", err)
		}
		cmdStr = `samplecli && printf 'CMD=%s\nTOK=%s\nBLK=%s\n' "$SAMPLE_CLI_COMMAND" "$SAMPLE_RUN_TOKEN" "$UNLISTED_TOKEN" && printf 'ERRTOK=%s\n' "$SAMPLE_RUN_TOKEN" >&2`
		bgCmdStr = `samplecli && printf 'BGTOK=%s\n' "$SAMPLE_RUN_TOKEN"`
	}

	secretToken := "scoped_tok_secret_value_xyz987"
	extraEnv := map[string]string{
		"PATH":               binDir + string(os.PathListSeparator) + os.Getenv("PATH"),
		"SAMPLE_CLI_COMMAND": filepath.Join(binDir, "samplecli"),
		"SAMPLE_RUN_TOKEN":   secretToken,
		"UNLISTED_TOKEN":     "must_not_enter_child_env",
	}
	extraPass := map[string]struct{}{
		"SAMPLE_RUN_TOKEN": {},
	}

	// Redactor with NO pre-registered secret registry verifies BashTool / BashOutputTool
	// pass allowlisted sensitive ExtraEnv values into SecretRedactor automatically.
	redactor := eventbus.NewSecretRedactor()
	reg, err := tool.NewRegistry()
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	if err := RegisterAll(reg, Dependencies{
		WorkDir:      dir,
		Redactor:     redactor,
		ExtraEnv:     extraEnv,
		ExtraEnvPass: extraPass,
	}); err != nil {
		t.Fatalf("RegisterAll: %v", err)
	}

	bashT, ok := reg.Get("bash")
	if !ok {
		t.Fatal("missing bash tool")
	}
	outT, ok := reg.Get("bash_output")
	if !ok {
		t.Fatal("missing bash_output tool")
	}

	// 1. Foreground execution sees prepended PATH binary + ExtraEnv + allowlisted token,
	//    strips unlisted sensitive env, and redacts token on both stdout and stderr.
	fgArgs, _ := json.Marshal(map[string]any{"command": cmdStr, "timeout": 15})
	fgRes, err := bashT.Execute(context.Background(), fgArgs)
	if err != nil {
		t.Fatalf("foreground bash failed: %v", err)
	}
	if !strings.Contains(fgRes.Content, "samplecli-ok") {
		t.Fatalf("foreground bash did not resolve bare binary from ExtraEnv PATH: %s", fgRes.Content)
	}
	if !strings.Contains(fgRes.Content, "CMD="+filepath.Join(binDir, "samplecli")) {
		t.Fatalf("foreground bash missing SAMPLE_CLI_COMMAND: %s", fgRes.Content)
	}
	if strings.Contains(fgRes.Content, secretToken) {
		t.Fatalf("foreground bash leaked raw allowlisted secret token: %s", fgRes.Content)
	}
	if !strings.Contains(fgRes.Content, "TOK=[REDACTED]") {
		t.Fatalf("expected foreground stdout token to be present in child and redacted: %s", fgRes.Content)
	}
	if !strings.Contains(fgRes.Content, "ERRTOK=[REDACTED]") {
		t.Fatalf("expected foreground stderr token to be present in child and redacted: %s", fgRes.Content)
	}
	if strings.Contains(fgRes.Content, "must_not_enter_child_env") {
		t.Fatalf("unlisted sensitive token entered child env: %s", fgRes.Content)
	}

	// 2. Background execution + bash_output also inherits ExtraEnv/ExtraEnvPass and redacts.
	bgArgs, _ := json.Marshal(map[string]any{"command": bgCmdStr, "run_in_background": true})
	bgRes, err := bashT.Execute(context.Background(), bgArgs)
	if err != nil {
		t.Fatalf("background bash failed: %v", err)
	}
	taskID, _ := bgRes.Metadata["task_id"].(string)
	if taskID == "" {
		t.Fatalf("expected task_id in background bash metadata: %+v", bgRes.Metadata)
	}
	var combined strings.Builder
	for range 10 {
		pollArgs, _ := json.Marshal(map[string]any{"task_id": taskID, "timeout": 5})
		pollRes, pErr := outT.Execute(context.Background(), pollArgs)
		if pErr != nil {
			t.Fatalf("bash_output failed: %v", pErr)
		}
		combined.WriteString(pollRes.Content)
		if codePtr, _ := pollRes.Metadata["exit_code"].(*int); codePtr != nil {
			break
		}
	}
	bgOut := combined.String()
	if !strings.Contains(bgOut, "samplecli-ok") || !strings.Contains(bgOut, "BGTOK=[REDACTED]") {
		t.Fatalf("background bash missing expected output/redaction: %s", bgOut)
	}
	if strings.Contains(bgOut, secretToken) {
		t.Fatalf("background bash_output leaked raw allowlisted secret token: %s", bgOut)
	}
}

func TestBashOutputToolRedactsSecretEvenWhenPruneExitedEvictsTask(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	secretToken := "pruned_bg_secret_token_987654321"

	var bgCmd string
	if runtime.GOOS == "windows" {
		bgCmd = `Write-Output ("LEAK=" + $env:PRUNED_RUN_TOKEN)`
	} else {
		bgCmd = `printf 'LEAK=%s\n' "$PRUNED_RUN_TOKEN"`
	}

	shells := NewShellManager(WithShellExtraEnv(
		map[string]string{"PRUNED_RUN_TOKEN": secretToken},
		map[string]struct{}{"PRUNED_RUN_TOKEN": {}},
	))
	// Force immediate eviction on the first pruneExited after exit (while keeping
	// the task in shells until BashOutputTool reads it by setting TTL after wait).
	redactor := eventbus.NewSecretRedactor()
	bashT := NewBashTool(dir, shells, redactor)
	outT := NewBashOutputTool(shells, redactor)

	bgArgs, _ := json.Marshal(map[string]any{"command": bgCmd, "run_in_background": true})
	bgRes, err := bashT.Execute(context.Background(), bgArgs)
	if err != nil {
		t.Fatalf("start background bash: %v", err)
	}
	taskID, _ := bgRes.Metadata["task_id"].(string)
	if taskID == "" {
		t.Fatalf("expected task_id in metadata: %+v", bgRes.Metadata)
	}

	sh, ok := shells.get(taskID)
	if !ok {
		t.Fatalf("expected background shell %s to be registered", taskID)
	}
	// Wait deterministically for the child to exit before forcing TTL eviction on ReadNew.
	select {
	case <-sh.done:
	case <-time.After(10 * time.Second):
		t.Fatalf("background shell %s did not exit in time", taskID)
	}
	shells.mu.Lock()
	shells.exitedTTL = time.Nanosecond
	shells.mu.Unlock()
	sh.mu.Lock()
	sh.exitedAt = time.Now().Add(-time.Minute)
	sh.mu.Unlock()

	pollArgs, _ := json.Marshal(map[string]any{"task_id": taskID, "timeout": 1})
	pollRes, err := outT.Execute(context.Background(), pollArgs)
	if err != nil {
		t.Fatalf("bash_output Execute: %v", err)
	}
	if strings.Contains(pollRes.Content, secretToken) {
		t.Fatalf("bash_output leaked raw allowlisted token after pruneExited eviction: %s", pollRes.Content)
	}
	if !strings.Contains(pollRes.Content, "LEAK=[REDACTED]") {
		t.Fatalf("expected redacted token output, got: %s", pollRes.Content)
	}
	// Confirm pruneExited actually evicted the task during ReadNewWithSecrets.
	if remaining := shells.ExtraSecrets(taskID); len(remaining) != 0 {
		t.Fatalf("expected task %s to be evicted by pruneExited, still has secrets=%v", taskID, remaining)
	}
}

func TestRegisterAllPreservesPreconfiguredShellManagerEnv(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	secretToken := "precfg_shell_secret_tok_555666"

	var cmdStr string
	if runtime.GOOS == "windows" {
		cmdStr = `Write-Output ("PRE=" + $env:PRECFG_MARKER + " TOK=" + $env:PRECFG_RUN_TOKEN)`
	} else {
		cmdStr = `printf 'PRE=%s TOK=%s\n' "$PRECFG_MARKER" "$PRECFG_RUN_TOKEN"`
	}

	shells := NewShellManager(WithShellExtraEnv(
		map[string]string{
			"PRECFG_MARKER":    "kept-from-shells",
			"PRECFG_RUN_TOKEN": secretToken,
		},
		map[string]struct{}{"PRECFG_RUN_TOKEN": {}},
	))
	redactor := eventbus.NewSecretRedactor()
	reg, err := tool.NewRegistry()
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	// Omit deps.ExtraEnv and deps.ExtraEnvPass so RegisterAll must preserve shells' config.
	if err := RegisterAll(reg, Dependencies{
		WorkDir:  dir,
		Shells:   shells,
		Redactor: redactor,
	}); err != nil {
		t.Fatalf("RegisterAll: %v", err)
	}

	bashT, ok := reg.Get("bash")
	if !ok {
		t.Fatal("missing bash tool")
	}
	outT, ok := reg.Get("bash_output")
	if !ok {
		t.Fatal("missing bash_output tool")
	}

	// Foreground bash must preserve preconfigured shells env and redact token.
	fgArgs, _ := json.Marshal(map[string]any{"command": cmdStr, "timeout": 15})
	fgRes, err := bashT.Execute(context.Background(), fgArgs)
	if err != nil {
		t.Fatalf("foreground bash: %v", err)
	}
	if strings.Contains(fgRes.Content, secretToken) {
		t.Fatalf("foreground bash leaked raw token: %s", fgRes.Content)
	}
	if !strings.Contains(fgRes.Content, "PRE=kept-from-shells TOK=[REDACTED]") {
		t.Fatalf("foreground bash lost preconfigured Shells env: %s", fgRes.Content)
	}

	// Background bash must also preserve preconfigured shells env and redact token.
	bgArgs, _ := json.Marshal(map[string]any{"command": cmdStr, "run_in_background": true})
	bgRes, err := bashT.Execute(context.Background(), bgArgs)
	if err != nil {
		t.Fatalf("background bash: %v", err)
	}
	taskID, _ := bgRes.Metadata["task_id"].(string)
	var bgOut strings.Builder
	for range 10 {
		pollArgs, _ := json.Marshal(map[string]any{"task_id": taskID, "timeout": 5})
		pollRes, pErr := outT.Execute(context.Background(), pollArgs)
		if pErr != nil {
			t.Fatalf("bash_output: %v", pErr)
		}
		bgOut.WriteString(pollRes.Content)
		if codePtr, _ := pollRes.Metadata["exit_code"].(*int); codePtr != nil {
			break
		}
	}
	if strings.Contains(bgOut.String(), secretToken) {
		t.Fatalf("background bash leaked raw token: %s", bgOut.String())
	}
	if !strings.Contains(bgOut.String(), "PRE=kept-from-shells TOK=[REDACTED]") {
		t.Fatalf("background bash lost preconfigured Shells env: %s", bgOut.String())
	}
}
