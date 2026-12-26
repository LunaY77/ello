package loop

import (
	"encoding/json"
	"math"
	"strings"
	"testing"

	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/agent/tool"
)

func makeSettledRound(call agent.ToolCall, res agent.Message) *tool.Round {
	round := tool.NewRound([]agent.ToolCall{call})
	round.Settle(call, res)
	return round
}

func makeSettledMultiRound(calls []agent.ToolCall, results []agent.Message) *tool.Round {
	round := tool.NewRound(calls)
	for i, call := range calls {
		round.Settle(call, results[i])
	}
	return round
}

func intPtr(v int) *int       { return &v }
func int32Ptr(v int32) *int32 { return &v }
func int64Ptr(v int64) *int64 { return &v }

func TestDefaultGuardConfig(t *testing.T) {
	t.Parallel()
	cfg := DefaultGuardConfig()
	if cfg.MaxTurns != 200 {
		t.Fatalf("DefaultGuardConfig().MaxTurns = %d, want 200", cfg.MaxTurns)
	}
	if cfg.RepeatStop != 8 {
		t.Fatalf("DefaultGuardConfig().RepeatStop = %d, want 8", cfg.RepeatStop)
	}
	if cfg.CompactionMinProgress != 3 {
		t.Fatalf("DefaultGuardConfig().CompactionMinProgress = %d, want 3", cfg.CompactionMinProgress)
	}

	resolved := (GuardConfig{}).withDefaults()
	if resolved != cfg {
		t.Fatalf("zero GuardConfig.withDefaults() = %+v, want %+v", resolved, cfg)
	}
	custom := (GuardConfig{MaxTurns: 350, RepeatStop: 6, CompactionMinProgress: 2}).withDefaults()
	if custom.MaxTurns != 350 || custom.RepeatStop != 6 || custom.CompactionMinProgress != 2 {
		t.Fatalf("custom GuardConfig.withDefaults() = %+v, want preserved overrides", custom)
	}
}

func TestGuardRecordToolRoundTable(t *testing.T) {
	t.Parallel()

	type step struct {
		name     string
		args     string
		outcome  agent.ToolOutcome
		output   string
		exitCode int
	}

	tests := []struct {
		name       string
		repeatStop int
		steps      []step
		wantTripAt int // 1-indexed step where trip occurs; 0 means never trips
	}{
		{
			name:       "ten consecutive different failing calls never trip",
			repeatStop: 6,
			steps: func() []step {
				out := make([]step, 10)
				for i := range out {
					out[i] = step{
						name:    "bash",
						args:    `{"command":"go test ./pkg` + string(rune('a'+i)) + `"}`,
						outcome: agent.OutcomeFailed,
						output:  "compile error",
					}
				}
				return out
			}(),
			wantTripAt: 0,
		},
		{
			name:       "same call with different failing outputs never trips",
			repeatStop: 4,
			steps: []step{
				{name: "bash", args: `{"command":"go test ./..."}`, outcome: agent.OutcomeFailed, output: "FAIL TestA"},
				{name: "bash", args: `{"command":"go test ./..."}`, outcome: agent.OutcomeFailed, output: "FAIL TestB"},
				{name: "bash", args: `{"command":"go test ./..."}`, outcome: agent.OutcomeFailed, output: "FAIL TestC"},
				{name: "bash", args: `{"command":"go test ./..."}`, outcome: agent.OutcomeFailed, output: "FAIL TestD"},
				{name: "bash", args: `{"command":"go test ./..."}`, outcome: agent.OutcomeFailed, output: "FAIL TestE"},
			},
			wantTripAt: 0,
		},
		{
			name:       "identical successful calls never trip",
			repeatStop: 3,
			steps: []step{
				{name: "read", args: `{"path":"a.go"}`, outcome: agent.OutcomeSuccess, output: "package a"},
				{name: "read", args: `{"path":"a.go"}`, outcome: agent.OutcomeSuccess, output: "package a"},
				{name: "read", args: `{"path":"a.go"}`, outcome: agent.OutcomeSuccess, output: "package a"},
				{name: "read", args: `{"path":"a.go"}`, outcome: agent.OutcomeSuccess, output: "package a"},
			},
			wantTripAt: 0,
		},
		{
			name:       "alternating A B tool failures never trip",
			repeatStop: 3,
			steps: []step{
				{name: "edit", args: `{"path":"a.go"}`, outcome: agent.OutcomeFailed, output: "mismatch"},
				{name: "bash", args: `{"command":"go test"}`, outcome: agent.OutcomeFailed, output: "fail"},
				{name: "edit", args: `{"path":"a.go"}`, outcome: agent.OutcomeFailed, output: "mismatch"},
				{name: "bash", args: `{"command":"go test"}`, outcome: agent.OutcomeFailed, output: "fail"},
				{name: "edit", args: `{"path":"a.go"}`, outcome: agent.OutcomeFailed, output: "mismatch"},
				{name: "bash", args: `{"command":"go test"}`, outcome: agent.OutcomeFailed, output: "fail"},
			},
			wantTripAt: 0,
		},
		{
			name:       "identical call with canonical JSON equivalence and identical failure trips",
			repeatStop: 3,
			steps: []step{
				{name: "edit", args: `{"b":2, "a":1}`, outcome: agent.OutcomeFailed, output: "old_string not found"},
				{name: "edit", args: `{"a":1,"b":2}`, outcome: agent.OutcomeFailed, output: "  old_string not found\n"},
				{name: "edit", args: `{"a": 1, "b": 2}`, outcome: agent.OutcomeFailed, output: "old_string not found"},
			},
			wantTripAt: 3,
		},
		{
			name:       "identical bash non-zero exit code with identical output trips",
			repeatStop: 3,
			steps: []step{
				{name: "bash", args: `{"command":"go build ./..."}`, outcome: agent.OutcomeSuccess, exitCode: 1, output: "undefined: foo"},
				{name: "bash", args: `{"command":"go build ./..."}`, outcome: agent.OutcomeSuccess, exitCode: 1, output: "undefined: foo"},
				{name: "bash", args: `{"command":"go build ./..."}`, outcome: agent.OutcomeSuccess, exitCode: 1, output: "undefined: foo"},
			},
			wantTripAt: 3,
		},
		{
			name:       "identical schema validation retry error trips at RepeatStop",
			repeatStop: 3,
			steps: []step{
				{name: "edit", args: `{}`, outcome: agent.OutcomeRetry, output: "missing required field: path"},
				{name: "edit", args: `{}`, outcome: agent.OutcomeRetry, output: "missing required field: path"},
				{name: "edit", args: `{}`, outcome: agent.OutcomeRetry, output: "missing required field: path"},
			},
			wantTripAt: 3,
		},
		{
			name:       "intervening success resets identical failure streak",
			repeatStop: 3,
			steps: []step{
				{name: "bash", args: `{"command":"go test"}`, outcome: agent.OutcomeFailed, output: "FAIL"},
				{name: "bash", args: `{"command":"go test"}`, outcome: agent.OutcomeFailed, output: "FAIL"},
				{name: "edit", args: `{"path":"a.go"}`, outcome: agent.OutcomeSuccess, output: "ok"},
				{name: "bash", args: `{"command":"go test"}`, outcome: agent.OutcomeFailed, output: "FAIL"},
				{name: "bash", args: `{"command":"go test"}`, outcome: agent.OutcomeFailed, output: "FAIL"},
			},
			wantTripAt: 0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			g := NewGuard(GuardConfig{RepeatStop: tc.repeatStop})
			trippedAt := 0
			for i, s := range tc.steps {
				var meta map[string]any
				if s.exitCode != 0 {
					meta = map[string]any{"exit_code": s.exitCode}
				}
				call := agent.ToolCall{ID: "call", Name: s.name, Arguments: s.args}
				msg := agent.NewToolMessage(call.ID, s.name, s.output, s.outcome, meta)
				v := g.RecordToolRound(makeSettledRound(call, msg))
				if v.Action == GuardActionTrip {
					trippedAt = i + 1
					if v.Reason != "repeated_identical_failure" {
						t.Fatalf("step %d: got trip reason %q, want repeated_identical_failure", i+1, v.Reason)
					}
					break
				}
			}
			if trippedAt != tc.wantTripAt {
				t.Fatalf("trippedAt = %d, want %d", trippedAt, tc.wantTripAt)
			}
		})
	}
}

func TestGuardRecordCompactionStallAndProgress(t *testing.T) {
	t.Parallel()

	g := NewGuard(GuardConfig{CompactionMinProgress: 3})
	// First compaction is always allowed.
	if v := g.RecordCompaction(); v.Action != GuardActionOK {
		t.Fatalf("first compaction unexpectedly tripped: %+v", v)
	}

	// Only 2 tool rounds of progress before a second compaction trips stall guard.
	okCall := agent.ToolCall{ID: "c1", Name: "read", Arguments: `{}`}
	okMsg := agent.NewToolMessage("c1", "read", "ok", agent.OutcomeSuccess, nil)
	g.RecordToolRound(makeSettledRound(okCall, okMsg))
	g.RecordToolRound(makeSettledRound(okCall, okMsg))

	v := g.RecordCompaction()
	if v.Action != GuardActionTrip || v.Reason != "compaction_stall" {
		t.Fatalf("expected compaction_stall trip after 2 rounds, got %+v", v)
	}

	// Sufficient tool progress between compactions succeeds without tripping.
	g2 := NewGuard(GuardConfig{CompactionMinProgress: 3})
	if v := g2.RecordCompaction(); v.Action != GuardActionOK {
		t.Fatalf("first compaction tripped: %+v", v)
	}
	for range 3 {
		g2.RecordToolRound(makeSettledRound(okCall, okMsg))
	}
	if v := g2.RecordCompaction(); v.Action != GuardActionOK {
		t.Fatalf("second compaction after 3 tool rounds should succeed, got %+v", v)
	}
}

func TestNonZeroExitCodeTypesAndEdgeCases(t *testing.T) {
	t.Parallel()

	var nilInt *int
	var nilInt32 *int32
	var nilInt64 *int64

	tests := []struct {
		name     string
		meta     map[string]any
		wantCode string
		wantOK   bool
	}{
		{name: "nil metadata", meta: nil, wantCode: "", wantOK: false},
		{name: "missing key", meta: map[string]any{"other": 1}, wantCode: "", wantOK: false},
		{name: "nil value", meta: map[string]any{"exit_code": nil}, wantCode: "", wantOK: false},
		{name: "int zero", meta: map[string]any{"exit_code": 0}, wantCode: "", wantOK: false},
		{name: "int non-zero", meta: map[string]any{"exit_code": 2}, wantCode: "2", wantOK: true},
		{name: "typed nil *int", meta: map[string]any{"exit_code": nilInt}, wantCode: "", wantOK: false},
		{name: "*int zero", meta: map[string]any{"exit_code": intPtr(0)}, wantCode: "", wantOK: false},
		{name: "*int non-zero", meta: map[string]any{"exit_code": intPtr(1)}, wantCode: "1", wantOK: true},
		{name: "int32 zero", meta: map[string]any{"exit_code": int32(0)}, wantCode: "", wantOK: false},
		{name: "int32 non-zero", meta: map[string]any{"exit_code": int32(127)}, wantCode: "127", wantOK: true},
		{name: "typed nil *int32", meta: map[string]any{"exit_code": nilInt32}, wantCode: "", wantOK: false},
		{name: "*int32 zero", meta: map[string]any{"exit_code": int32Ptr(0)}, wantCode: "", wantOK: false},
		{name: "*int32 non-zero", meta: map[string]any{"exit_code": int32Ptr(-1)}, wantCode: "-1", wantOK: true},
		{name: "int64 zero", meta: map[string]any{"exit_code": int64(0)}, wantCode: "", wantOK: false},
		{name: "int64 non-zero", meta: map[string]any{"exit_code": int64(137)}, wantCode: "137", wantOK: true},
		{name: "typed nil *int64", meta: map[string]any{"exit_code": nilInt64}, wantCode: "", wantOK: false},
		{name: "*int64 zero", meta: map[string]any{"exit_code": int64Ptr(0)}, wantCode: "", wantOK: false},
		{name: "*int64 non-zero", meta: map[string]any{"exit_code": int64Ptr(42)}, wantCode: "42", wantOK: true},
		{name: "uint zero", meta: map[string]any{"exit_code": uint(0)}, wantCode: "", wantOK: false},
		{name: "uint non-zero", meta: map[string]any{"exit_code": uint(3)}, wantCode: "3", wantOK: true},
		{name: "uint64 zero", meta: map[string]any{"exit_code": uint64(0)}, wantCode: "", wantOK: false},
		{name: "uint64 non-zero", meta: map[string]any{"exit_code": uint64(0xC000013A)}, wantCode: "3221225786", wantOK: true},
		{name: "float64 zero", meta: map[string]any{"exit_code": float64(0)}, wantCode: "", wantOK: false},
		{name: "float64 non-zero", meta: map[string]any{"exit_code": float64(1)}, wantCode: "1", wantOK: true},
		{name: "float64 NaN", meta: map[string]any{"exit_code": math.NaN()}, wantCode: "", wantOK: false},
		{name: "float64 +Inf", meta: map[string]any{"exit_code": math.Inf(1)}, wantCode: "", wantOK: false},
		{name: "float64 -Inf", meta: map[string]any{"exit_code": math.Inf(-1)}, wantCode: "", wantOK: false},
		{name: "float64 fractional", meta: map[string]any{"exit_code": float64(1.5)}, wantCode: "", wantOK: false},
		{name: "json.Number zero", meta: map[string]any{"exit_code": json.Number("0")}, wantCode: "", wantOK: false},
		{name: "json.Number non-zero", meta: map[string]any{"exit_code": json.Number("9")}, wantCode: "9", wantOK: true},
		{name: "unsupported string", meta: map[string]any{"exit_code": "1"}, wantCode: "", wantOK: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			gotCode, gotOK := nonZeroExitCode(tc.meta)
			if gotCode != tc.wantCode || gotOK != tc.wantOK {
				t.Fatalf("nonZeroExitCode(%v) = (%q, %v), want (%q, %v)", tc.meta, gotCode, gotOK, tc.wantCode, tc.wantOK)
			}
		})
	}
}

func TestGuardBashOutputPointerExitCode(t *testing.T) {
	t.Parallel()

	t.Run("non-zero *int trips at default RepeatStop=8", func(t *testing.T) {
		t.Parallel()
		g := NewGuard(GuardConfig{})
		call := agent.ToolCall{ID: "bo", Name: "bash_output", Arguments: `{"task_id":"bg_1"}`}
		msg := agent.NewToolMessage("bo", "bash_output", "(no new output)\n[exit code: 1]", agent.OutcomeSuccess, map[string]any{
			"task_id":   "bg_1",
			"exit_code": intPtr(1),
		})
		for i := 1; i <= DefaultRepeatStop; i++ {
			v := g.RecordToolRound(makeSettledRound(call, msg))
			if i < DefaultRepeatStop && v.Action != GuardActionOK {
				t.Fatalf("round %d unexpectedly tripped: %+v", i, v)
			}
			if i == DefaultRepeatStop && (v.Action != GuardActionTrip || v.Reason != "repeated_identical_failure") {
				t.Fatalf("round %d expected repeated_identical_failure trip, got %+v", i, v)
			}
		}
	})

	t.Run("typed-nil (*int)(nil) running task never panics or trips", func(t *testing.T) {
		t.Parallel()
		g := NewGuard(GuardConfig{})
		var runningExit *int
		call := agent.ToolCall{ID: "bo", Name: "bash_output", Arguments: `{"task_id":"bg_2"}`}
		msg := agent.NewToolMessage("bo", "bash_output", "(no new output)\n[running]", agent.OutcomeSuccess, map[string]any{
			"task_id":   "bg_2",
			"exit_code": runningExit,
		})
		for i := 1; i <= DefaultRepeatStop+4; i++ {
			if v := g.RecordToolRound(makeSettledRound(call, msg)); v.Action != GuardActionOK {
				t.Fatalf("round %d unexpectedly tripped on running task: %+v", i, v)
			}
		}
	})

	t.Run("*int(0) completed task never trips", func(t *testing.T) {
		t.Parallel()
		g := NewGuard(GuardConfig{})
		call := agent.ToolCall{ID: "bo", Name: "bash_output", Arguments: `{"task_id":"bg_3"}`}
		msg := agent.NewToolMessage("bo", "bash_output", "done\n[exit code: 0]", agent.OutcomeSuccess, map[string]any{
			"task_id":   "bg_3",
			"exit_code": intPtr(0),
		})
		for i := 1; i <= DefaultRepeatStop+4; i++ {
			if v := g.RecordToolRound(makeSettledRound(call, msg)); v.Action != GuardActionOK {
				t.Fatalf("round %d unexpectedly tripped on zero exit_code: %+v", i, v)
			}
		}
	})
}

func TestGuardMultiToolRounds(t *testing.T) {
	t.Parallel()

	t.Run("mixed success and failure round never trips and resets streak", func(t *testing.T) {
		t.Parallel()
		g := NewGuard(GuardConfig{RepeatStop: 3})

		failCalls := []agent.ToolCall{
			{ID: "c1", Name: "bash", Arguments: `{"command":"go test"}`},
			{ID: "c2", Name: "edit", Arguments: `{"path":"a.go"}`},
		}
		failResults := []agent.Message{
			agent.NewToolMessage("c1", "bash", "FAIL", agent.OutcomeFailed, nil),
			agent.NewToolMessage("c2", "edit", "not found", agent.OutcomeFailed, nil),
		}
		mixedResults := []agent.Message{
			agent.NewToolMessage("c1", "bash", "FAIL", agent.OutcomeFailed, nil),
			agent.NewToolMessage("c2", "edit", "applied", agent.OutcomeSuccess, nil),
		}

		// Two identical all-failed rounds followed by a mixed round must reset the streak.
		if v := g.RecordToolRound(makeSettledMultiRound(failCalls, failResults)); v.Action != GuardActionOK {
			t.Fatalf("round 1 unexpectedly tripped: %+v", v)
		}
		if v := g.RecordToolRound(makeSettledMultiRound(failCalls, failResults)); v.Action != GuardActionOK {
			t.Fatalf("round 2 unexpectedly tripped: %+v", v)
		}
		for i := range 5 {
			if v := g.RecordToolRound(makeSettledMultiRound(failCalls, mixedResults)); v.Action != GuardActionOK {
				t.Fatalf("mixed round %d unexpectedly tripped: %+v", i+1, v)
			}
		}
		// Another two all-failed rounds after reset still stay below RepeatStop=3.
		if v := g.RecordToolRound(makeSettledMultiRound(failCalls, failResults)); v.Action != GuardActionOK {
			t.Fatalf("post-reset round 1 unexpectedly tripped: %+v", v)
		}
		if v := g.RecordToolRound(makeSettledMultiRound(failCalls, failResults)); v.Action != GuardActionOK {
			t.Fatalf("post-reset round 2 unexpectedly tripped: %+v", v)
		}
	})

	t.Run("all-failed multi-tool round trips at RepeatStop", func(t *testing.T) {
		t.Parallel()
		g := NewGuard(GuardConfig{RepeatStop: 3})
		calls := []agent.ToolCall{
			{ID: "c1", Name: "bash", Arguments: `{"command":"go test"}`},
			{ID: "c2", Name: "bash_output", Arguments: `{"task_id":"bg_9"}`},
		}
		results := []agent.Message{
			agent.NewToolMessage("c1", "bash", "FAIL", agent.OutcomeFailed, nil),
			agent.NewToolMessage("c2", "bash_output", "[exit code: 2]", agent.OutcomeSuccess, map[string]any{"exit_code": intPtr(2)}),
		}
		for i := 1; i <= 3; i++ {
			v := g.RecordToolRound(makeSettledMultiRound(calls, results))
			if i < 3 && v.Action != GuardActionOK {
				t.Fatalf("round %d unexpectedly tripped: %+v", i, v)
			}
			if i == 3 {
				if v.Action != GuardActionTrip || v.Reason != "repeated_identical_failure" {
					t.Fatalf("round 3 expected repeated_identical_failure trip, got %+v", v)
				}
				if !strings.Contains(v.Message, "bash, bash_output") {
					t.Fatalf("expected both tool names in message, got %q", v.Message)
				}
			}
		}
	})
}
