package builtin

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/agent/compaction"
	"github.com/LunaY77/ello/server/pkg/agent/skill"
	"github.com/LunaY77/ello/server/pkg/agent/tool"
	"github.com/LunaY77/ello/server/pkg/eventbus"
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
	f.entries[in.Name] = MemoryEntry{Name: in.Name, Type: in.Type, Description: in.Description, Body: in.Body, Revision: "r1"}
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
	ledger := compaction.NewWorkingLedger(nil, nil)
	reg, err := tool.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	err = RegisterAll(reg, Dependencies{
		WorkDir:        dir,
		Memory:         cb,
		Plan:           ledger,
		Skills:         skill.NewLoader([]skill.SourceDir{{Level: skill.LevelProject, Dir: skillDir}}, nil),
		SubagentRunner: cb,
		Tasks:          cb,
		WebSearcher:    cb,
	})
	if err != nil {
		t.Fatalf("RegisterAll failed: %v", err)
	}
	if len(reg.Names()) != 17 {
		t.Fatalf("expected 17 registered builtin tools, got %d: %v", len(reg.Names()), reg.Names())
	}

	// Memory round-trip.
	mw, _ := reg.Get("memory_write")
	if _, err := mw.Execute(context.Background(), json.RawMessage(`{"name":"rule","description":"d","type":"feedback","body":"b"}`)); err != nil {
		t.Fatalf("memory_write failed: %v", err)
	}
	mr, _ := reg.Get("memory_read")
	if res, err := mr.Execute(context.Background(), json.RawMessage(`{"name":"rule"}`)); err != nil || !strings.Contains(res.Content, "rev r1") {
		t.Fatalf("memory_read failed: %v %s", err, res.Content)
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
