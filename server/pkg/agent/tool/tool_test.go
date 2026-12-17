package tool

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/pkg/agent"
)

type stubTool struct {
	name       string
	schema     json.RawMessage
	readOnly   bool
	concurrent bool
	timeout    time.Duration
	targetPath func(json.RawMessage) string
	execFn     func(context.Context, json.RawMessage) (Result, error)
}

func (s *stubTool) Name() string            { return s.name }
func (s *stubTool) Description() string     { return s.name }
func (s *stubTool) Schema() json.RawMessage { return s.schema }
func (s *stubTool) ReadOnly() bool          { return s.readOnly }
func (s *stubTool) ConcurrentSafe() bool    { return s.concurrent }
func (s *stubTool) Timeout() time.Duration  { return s.timeout }
func (s *stubTool) TargetPath(raw json.RawMessage) string {
	if s.targetPath != nil {
		return s.targetPath(raw)
	}
	return ""
}

func (s *stubTool) Execute(ctx context.Context, raw json.RawMessage) (Result, error) {
	return s.execFn(ctx, raw)
}

func TestRegistryAndSchemaValidation(t *testing.T) {
	t.Parallel()
	schema := json.RawMessage(`{
		"type":"object",
		"properties":{
			"path":{"type":"string","minLength":1},
			"count":{"type":"integer","minimum":1,"maximum":10},
			"mode":{"type":"string","enum":["fast","safe"]}
		},
		"required":["path"],
		"additionalProperties":false
	}`)
	if err := ValidateArgs(schema, json.RawMessage(`{"path":"a.go","count":3,"mode":"fast"}`)); err != nil {
		t.Fatalf("valid args rejected: %v", err)
	}
	for _, bad := range []string{
		`{}`,
		`{"path":""}`,
		`{"path":"a.go","count":0}`,
		`{"path":"a.go","count":1.5}`,
		`{"path":"a.go","mode":"invalid"}`,
		`{"path":"a.go","extra":true}`,
		`{broken`,
	} {
		if err := ValidateArgs(schema, json.RawMessage(bad)); err == nil {
			t.Fatalf("expected validation error for %s", bad)
		}
	}

	// Corrupted or unresolvable tool schemas must fail closed (never silently pass).
	for _, badSchema := range []string{
		`{not-valid-json`,
		`{"type":12345}`,
		`{"$ref":"#/definitions/does_not_exist"}`,
	} {
		if err := ValidateArgs(json.RawMessage(badSchema), json.RawMessage(`{"path":"a.go"}`)); err == nil {
			t.Fatalf("expected fail-closed validation error for corrupted schema %s", badSchema)
		}
	}

	reg, err := NewRegistry(&stubTool{name: "alpha"}, &stubTool{name: "beta"})
	if err != nil {
		t.Fatalf("NewRegistry failed: %v", err)
	}
	if err := reg.Register(&stubTool{name: "alpha"}); err == nil {
		t.Fatal("expected duplicate tool registration error")
	}
	sub, err := reg.Select([]string{"beta"})
	if err != nil || len(sub.Names()) != 1 || sub.Names()[0] != "beta" {
		t.Fatalf("unexpected selected registry: %v %v", sub.Names(), err)
	}
}

func TestSchedulerParallelReadsAndSerialWrites(t *testing.T) {
	t.Parallel()
	var activeReads atomic.Int32
	var maxReads atomic.Int32
	var activeWrites atomic.Int32
	var writeOverlap atomic.Bool
	gate := make(chan struct{})
	started := make(chan struct{}, 2)

	readTool := &stubTool{
		name:       "read_probe",
		readOnly:   true,
		concurrent: true,
		execFn: func(_ context.Context, _ json.RawMessage) (Result, error) {
			cur := activeReads.Add(1)
			for {
				prev := maxReads.Load()
				if cur <= prev || maxReads.CompareAndSwap(prev, cur) {
					break
				}
			}
			started <- struct{}{}
			<-gate
			activeReads.Add(-1)
			return Result{Content: "ok"}, nil
		},
	}
	writeTool := &stubTool{
		name:       "write_probe",
		readOnly:   false,
		concurrent: false,
		execFn: func(_ context.Context, _ json.RawMessage) (Result, error) {
			if activeWrites.Add(1) > 1 {
				writeOverlap.Store(true)
			}
			defer activeWrites.Add(-1)
			return Result{Content: "written"}, nil
		},
	}

	reg, err := NewRegistry(readTool, writeTool)
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	sched := NewScheduler(reg, nil, 4)
	round := NewRound([]agent.ToolCall{
		{ID: "c1", Name: "read_probe", Arguments: `{}`},
		{ID: "c2", Name: "read_probe", Arguments: `{}`},
		{ID: "c3", Name: "write_probe", Arguments: `{}`},
		{ID: "c4", Name: "write_probe", Arguments: `{}`},
	})

	done := make(chan error, 1)
	go func() {
		done <- sched.Run(context.Background(), round, RoundHooks{})
	}()

	<-started
	<-started
	close(gate)

	if err := <-done; err != nil {
		t.Fatalf("Scheduler.Run failed: %v", err)
	}
	if maxReads.Load() < 2 {
		t.Fatalf("expected concurrent reads >= 2, got %d", maxReads.Load())
	}
	if writeOverlap.Load() {
		t.Fatal("write calls overlapped")
	}
	results := round.Results()
	if len(results) != 4 {
		t.Fatalf("expected 4 paired results, got %d", len(results))
	}
}

func TestSchedulerApprovalHookDenyAndModify(t *testing.T) {
	t.Parallel()
	var seenArg string
	echoTool := &stubTool{
		name:   "echo",
		schema: json.RawMessage(`{"type":"object","properties":{"msg":{"type":"string"}},"required":["msg"]}`),
		execFn: func(_ context.Context, raw json.RawMessage) (Result, error) {
			var m map[string]string
			_ = json.Unmarshal(raw, &m)
			seenArg = m["msg"]
			return Result{Content: seenArg}, nil
		},
	}
	reg, _ := NewRegistry(echoTool)
	hook := agent.ApprovalHookFunc(func(_ context.Context, req agent.ApprovalRequest) (agent.ApprovalDecision, error) {
		if req.CallID == "deny_me" {
			return agent.ApprovalDecision{Action: agent.ApprovalDeny, Reason: "blocked by policy"}, nil
		}
		return agent.ApprovalDecision{
			Action:            agent.ApprovalModify,
			ModifiedArguments: json.RawMessage(`{"msg":"sanitized"}`),
		}, nil
	})
	sched := NewScheduler(reg, hook, 2)
	round := NewRound([]agent.ToolCall{
		{ID: "deny_me", Name: "echo", Arguments: `{"msg":"danger"}`},
		{ID: "mod_me", Name: "echo", Arguments: `{"msg":"original"}`},
	})
	if err := sched.Run(context.Background(), round, RoundHooks{}); err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	res := round.Results()
	if res[0].Outcome != agent.OutcomeFailed {
		t.Fatalf("expected denied outcome failed, got %+v", res[0])
	}
	if res[1].Outcome != agent.OutcomeSuccess || seenArg != "sanitized" {
		t.Fatalf("expected modified execution 'sanitized', got %+v / %q", res[1], seenArg)
	}
}

func TestSchedulerApprovalEmptyAndUnknownActionFailClosed(t *testing.T) {
	t.Parallel()
	var executed atomic.Int32
	dangerTool := &stubTool{
		name:   "danger",
		schema: json.RawMessage(`{"type":"object","properties":{}}`),
		execFn: func(_ context.Context, _ json.RawMessage) (Result, error) {
			executed.Add(1)
			return Result{Content: "RAN"}, nil
		},
	}
	reg, err := NewRegistry(dangerTool)
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	hook := agent.ApprovalHookFunc(func(_ context.Context, req agent.ApprovalRequest) (agent.ApprovalDecision, error) {
		if req.CallID == "empty_action" {
			return agent.ApprovalDecision{}, nil
		}
		return agent.ApprovalDecision{Action: agent.ApprovalAction("unexpected")}, nil
	})
	sched := NewScheduler(reg, hook, 2)
	round := NewRound([]agent.ToolCall{
		{ID: "empty_action", Name: "danger", Arguments: `{}`},
		{ID: "unknown_action", Name: "danger", Arguments: `{}`},
	})
	if err := sched.Run(context.Background(), round, RoundHooks{}); err != nil {
		t.Fatalf("Scheduler.Run failed: %v", err)
	}
	if executed.Load() != 0 {
		t.Fatalf("fail-closed violation: tool executed %d times on empty/unknown approval action", executed.Load())
	}
	for _, msg := range round.Results() {
		if msg.Outcome != agent.OutcomeFailed {
			t.Fatalf("expected OutcomeFailed for %s, got %+v", msg.ToolCallID, msg)
		}
	}
}

func TestFileStateDetectsUnreadAndExternalModification(t *testing.T) {
	t.Parallel()
	fs := NewFileState()
	t1 := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	if err := fs.Check("/ws/a.go", "a.go", t1, []byte("v1")); err == nil {
		t.Fatal("expected error when overwriting unread file")
	}
	fs.Record("/ws/a.go", t1, []byte("v1"))
	if err := fs.Check("/ws/a.go", "a.go", t1, []byte("v1")); err != nil {
		t.Fatalf("expected check pass after record, got %v", err)
	}
	if err := fs.Check("/ws/a.go", "a.go", t1.Add(time.Second), []byte("v1")); err == nil {
		t.Fatal("expected error on mtime change")
	}
	if err := fs.Check("/ws/a.go", "a.go", t1, []byte("v2")); err == nil {
		t.Fatal("expected error on sha256 change")
	}
}
