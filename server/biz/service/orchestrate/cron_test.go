package orchestrate_test

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/workflow"
	"github.com/LunaY77/ello/server/pkg/errno"
)

func TestCronParserAndNextFire(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 6, 15, 10, 12, 30, 0, time.UTC) // Monday
	tests := []struct {
		name     string
		expr     string
		tz       string
		wantTime time.Time
		wantErr  bool
	}{
		{
			name:     "every 15 minutes",
			expr:     "*/15 * * * *",
			tz:       "UTC",
			wantTime: time.Date(2026, 6, 15, 10, 15, 0, 0, time.UTC),
		},
		{
			name:     "top of every hour",
			expr:     "0 * * * *",
			tz:       "UTC",
			wantTime: time.Date(2026, 6, 15, 11, 0, 0, 0, time.UTC),
		},
		{
			name:     "weekday range MON-FRI",
			expr:     "30 9 * * MON-FRI",
			tz:       "UTC",
			wantTime: time.Date(2026, 6, 16, 9, 30, 0, 0, time.UTC),
		},
		{
			name:     "vixie OR when both DOM and DOW restricted",
			expr:     "0 12 20 * TUE",
			tz:       "UTC",
			wantTime: time.Date(2026, 6, 16, 12, 0, 0, 0, time.UTC),
		},
		{
			name:     "sunday 7 equals 0",
			expr:     "0 8 * * 7",
			tz:       "UTC",
			wantTime: time.Date(2026, 6, 21, 8, 0, 0, 0, time.UTC),
		},
		{
			name:     "iana timezone Asia/Shanghai",
			expr:     "0 20 * * *",
			tz:       "Asia/Shanghai",
			wantTime: time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC),
		},
		{
			name:    "too few fields",
			expr:    "* * * *",
			tz:      "UTC",
			wantErr: true,
		},
		{
			name:    "out of range minute",
			expr:    "60 * * * *",
			tz:      "UTC",
			wantErr: true,
		},
		{
			name:    "zero step rejected",
			expr:    "*/0 * * * *",
			tz:      "UTC",
			wantErr: true,
		},
		{
			name:    "invalid timezone",
			expr:    "0 * * * *",
			tz:      "Mars/Olympus",
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			expr := tc.expr
			got, ok, err := workflow.ComputeNextFireAt(workflow.WorkflowTriggerCron, &expr, tc.tz, base, true)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for expr=%q tz=%q, got nil", tc.expr, tc.tz)
				}
				if !errors.Is(err, errno.WorkflowInvalidSchedule) {
					t.Fatalf("expected WorkflowInvalidSchedule, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !ok {
				t.Fatalf("expected next fire time, got ok=false")
			}
			if !got.Equal(tc.wantTime) {
				t.Fatalf("nextFire=%s, want %s", got.Format(time.RFC3339), tc.wantTime.Format(time.RFC3339))
			}
		})
	}
}

func TestCronMinIntervalAndIntervalParser(t *testing.T) {
	t.Parallel()

	gap, ok, err := workflow.MinCronIntervalSeconds("*/5 * * * *", workflow.CLIMinCadenceSeconds)
	if err != nil || !ok || gap != 300 {
		t.Fatalf("MinCronIntervalSeconds(*/5): gap=%d ok=%v err=%v", gap, ok, err)
	}
	gap15, ok15, err := workflow.MinCronIntervalSeconds("*/15 * * * *", workflow.CLIMinCadenceSeconds)
	if err != nil || !ok15 || gap15 != 900 {
		t.Fatalf("MinCronIntervalSeconds(*/15): gap=%d ok=%v err=%v", gap15, ok15, err)
	}

	sec, err := workflow.ParseIntervalSeconds("15m")
	if err != nil || sec != 900 {
		t.Fatalf("ParseIntervalSeconds(15m): sec=%d err=%v", sec, err)
	}
	if _, err := workflow.ParseIntervalSeconds("0s"); !errors.Is(err, errno.WorkflowInvalidSchedule) {
		t.Fatalf("expected WorkflowInvalidSchedule for 0s, got %v", err)
	}
	if _, err := workflow.ParseIntervalSeconds("400d"); !errors.Is(err, errno.WorkflowInvalidSchedule) {
		t.Fatalf("expected WorkflowInvalidSchedule for 400d (>365d), got %v", err)
	}
}

func TestCLIComplianceAndPrecheckSecurity(t *testing.T) {
	t.Parallel()

	shortCron := "*/5 * * * *"
	safeCron := "*/15 * * * *"
	shortInt := "5m"

	// All personal-subscription CLI path, case, suffix, and inline-arg variants must be blocked.
	cliBypassVectors := []string{
		"claude",
		"CLAUDE",
		"Claude",
		"codex",
		"CODEX",
		"agy",
		"antigravity",
		"/usr/bin/claude",
		"./claude",
		`C:\tools\claude.exe`,
		"claude.exe",
		"codex.exe",
		"agy.cmd",
		"agy.bat",
		"claude.sh",
		"claude.ps1",
		"claude --dangerously-skip-permissions",
		"/usr/local/bin/codex exec",
	}
	for _, harness := range cliBypassVectors {
		if err := workflow.EnforceWorkflowCLICompliance(harness, ports.AuthModeSubscription, workflow.WorkflowTriggerCron, &shortCron, workflow.WorkflowOverlapSkip); !errors.Is(err, errno.WorkflowCLIComplianceViolation) {
			t.Fatalf("expected WorkflowCLIComplianceViolation for harness %q (*/5), got %v", harness, err)
		}
		if err := workflow.EnforceWorkflowCLICompliance(harness, ports.AuthModeUnknown, workflow.WorkflowTriggerInterval, &shortInt, workflow.WorkflowOverlapSkip); !errors.Is(err, errno.WorkflowCLIComplianceViolation) {
			t.Fatalf("expected fail-closed WorkflowCLIComplianceViolation for harness %q (5m), got %v", harness, err)
		}
		if err := workflow.EnforceWorkflowCLICompliance(harness, ports.AuthModeSubscription, workflow.WorkflowTriggerCron, &safeCron, workflow.WorkflowOverlapParallel); !errors.Is(err, errno.WorkflowCLIComplianceViolation) {
			t.Fatalf("expected WorkflowCLIComplianceViolation for harness %q (parallel), got %v", harness, err)
		}
	}

	// API key mode and native harness are unrestricted.
	if err := workflow.EnforceWorkflowCLICompliance("claude", ports.AuthModeAPIKey, workflow.WorkflowTriggerCron, &shortCron, workflow.WorkflowOverlapParallel); err != nil {
		t.Fatalf("expected api_key claude allowed, got %v", err)
	}
	if err := workflow.EnforceWorkflowCLICompliance("native", ports.AuthModeUnknown, workflow.WorkflowTriggerCron, &shortCron, workflow.WorkflowOverlapParallel); err != nil {
		t.Fatalf("expected native allowed, got %v", err)
	}

	// Precheck pipeline security: allow pure '|', block all 21+ injection vectors.
	stages, err := workflow.ParsePrecheckPipeline(`git status --porcelain | wc -l`)
	if err != nil || len(stages) != 2 || stages[0][0] != "git" || stages[1][0] != "wc" {
		t.Fatalf("expected 2 stages for pure pipe, got stages=%v err=%v", stages, err)
	}
	injectionVectors := []string{
		"echo hi; rm -rf /",
		"true && id",
		"false || id",
		"echo x > /tmp/a",
		"echo x >> /tmp/a",
		"cat < /etc/passwd",
		"cat << EOF",
		"echo x <> /tmp/a",
		"sleep 1 &",
		"| grep foo",
		"echo hi |",
		"echo $(whoami)",
		`echo "$(id)"`,
		"echo `whoami`",
		"echo \"`id`\"",
		"git status\nwhoami",
		"git status\rwhoami",
		"git status\r\nwhoami",
		"LD_PRELOAD=/tmp/evil.so git status",
		"echo $OPENAI_API_KEY",
		"echo ${OPENAI_API_KEY}",
		`sh -c "id; whoami"`,
		"bash -c id",
		`/bin/sh -c "whoami"`,
		"cmd.exe /c dir",
		"powershell -Command Get-ChildItem",
		"pwsh -c id",
		`python -c "import os"`,
		`node -e "process.exit(0)"`,
	}
	for _, bad := range injectionVectors {
		if _, err := workflow.ParsePrecheckPipeline(bad); !errors.Is(err, errno.WorkflowValidationError) {
			t.Fatalf("expected WorkflowValidationError for %q, got %v", bad, err)
		}
	}
}

func TestEventPatternAndFilterMatching(t *testing.T) {
	t.Parallel()

	if !workflow.MatchesEventPattern("github.pr_*", "github.pr_opened") {
		t.Fatalf("expected glob match")
	}
	if workflow.MatchesEventPattern("github.pr_*", "linear.issue_created") {
		t.Fatalf("unexpected match")
	}

	filter := json.RawMessage(`{"repo":"LunaY77/ello","contains":"ready"}`)
	payload := json.RawMessage(`{"repo":"LunaY77/ello","title":"PR is ready for review"}`)
	if !workflow.MatchesEventFilter(filter, payload, "github.pr_opened") {
		t.Fatalf("expected filter match")
	}
	if workflow.MatchesEventFilter(filter, json.RawMessage(`{"repo":"other/repo","title":"ready"}`), "github.pr_opened") {
		t.Fatalf("expected repo mismatch")
	}
}
