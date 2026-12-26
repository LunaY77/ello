package orchestrate_test

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/service/orchestrate/automation"
)

// TestPrecheckHelperProcess acts as a cross-platform subprocess target invoked
// by execPrecheckRunner integration tests without requiring OS-specific shells.
func TestPrecheckHelperProcess(_ *testing.T) {
	mode := ""
	for i, arg := range os.Args {
		if arg == "--helper-mode" && i+1 < len(os.Args) {
			mode = os.Args[i+1]
			break
		}
	}
	if mode == "" {
		return
	}
	switch mode {
	case "flood":
		// Emit thousands of lines to stdout to trigger backpressure if downstream exits early.
		line := strings.Repeat("x", 200) + "\n"
		for range 4000 {
			if _, err := os.Stdout.WriteString(line); err != nil {
				os.Exit(0)
			}
		}
		os.Exit(0)
	case "early-exit":
		// Exit immediately without reading stdin.
		_, _ = os.Stdout.WriteString("early_done\n")
		os.Exit(0)
	case "stderr-1":
		_, _ = os.Stderr.WriteString("err_stage_1\n")
		_, _ = os.Stdout.WriteString("pass\n")
		os.Exit(0)
	case "stderr-2":
		_, _ = os.Stderr.WriteString("err_stage_2\n")
		_, _ = os.Stdout.WriteString("ok\n")
		os.Exit(0)
	case "env-dump":
		_, _ = fmt.Fprintf(
			os.Stdout,
			"ANTHROPIC=%s|OPENAI=%s|ELLO_PRECHECK=%s|GIT_TERMINAL_PROMPT=%s\n",
			os.Getenv("ANTHROPIC_API_KEY"),
			os.Getenv("OPENAI_API_KEY"),
			os.Getenv("ELLO_PRECHECK"),
			os.Getenv("GIT_TERMINAL_PROMPT"),
		)
		os.Exit(0)
	default:
		os.Exit(2)
	}
}

func quoteArgForPrecheck(s string) string {
	return `"` + strings.ReplaceAll(strings.ReplaceAll(s, `\`, `\\`), `"`, `\"`) + `"`
}

func TestExecPrecheckPipelineEarlyExitNoDeadlock(t *testing.T) {
	t.Parallel()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	qExe := quoteArgForPrecheck(exe)
	cmd := fmt.Sprintf(
		"%s -test.run=^TestPrecheckHelperProcess$ -- --helper-mode flood | %s -test.run=^TestPrecheckHelperProcess$ -- --helper-mode early-exit",
		qExe, qExe,
	)
	runner := automation.NewExecPrecheckRunner(nil)
	start := time.Now()
	res := runner.Run(context.Background(), cmd, t.TempDir(), 5*time.Second)
	elapsed := time.Since(start)
	if res.TimedOut || res.Error != "" || res.ExitCode != 0 {
		t.Fatalf("expected clean exit without deadlock, got res=%+v elapsed=%s", res, elapsed)
	}
	if !strings.Contains(res.Output, "early_done") {
		t.Fatalf("expected downstream output 'early_done', got %q", res.Output)
	}
}

func TestExecPrecheckPipelineConcurrentStderrNoRace(t *testing.T) {
	t.Parallel()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	qExe := quoteArgForPrecheck(exe)
	cmd := fmt.Sprintf(
		"%s -test.run=^TestPrecheckHelperProcess$ -- --helper-mode stderr-1 | %s -test.run=^TestPrecheckHelperProcess$ -- --helper-mode stderr-2",
		qExe, qExe,
	)
	runner := automation.NewExecPrecheckRunner(nil)
	res := runner.Run(context.Background(), cmd, t.TempDir(), 5*time.Second)
	if res.TimedOut || res.Error != "" || res.ExitCode != 0 {
		t.Fatalf("expected clean exit, got %+v", res)
	}
	if !strings.Contains(res.Output, "err_stage_1") || !strings.Contains(res.Output, "err_stage_2") {
		t.Fatalf("expected both stage stderr lines preserved, got %q", res.Output)
	}
}

func TestExecPrecheckSanitizesHostSecrets(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-host-secret-999999")
	t.Setenv("OPENAI_API_KEY", "sk-openai-host-secret-888888")

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	cmd := fmt.Sprintf("%s -test.run=^TestPrecheckHelperProcess$ -- --helper-mode env-dump", quoteArgForPrecheck(exe))
	runner := automation.NewExecPrecheckRunner(nil)
	res := runner.Run(context.Background(), cmd, t.TempDir(), 5*time.Second)
	if res.TimedOut || res.Error != "" || res.ExitCode != 0 {
		t.Fatalf("expected clean env-dump exit, got %+v", res)
	}
	if strings.Contains(res.Output, "sk-ant-host-secret") || strings.Contains(res.Output, "sk-openai-host-secret") {
		t.Fatalf("host secret leaked into precheck subprocess env: %q", res.Output)
	}
	want := "ANTHROPIC=|OPENAI=|ELLO_PRECHECK=1|GIT_TERMINAL_PROMPT=0"
	if !strings.Contains(res.Output, want) {
		t.Fatalf("expected sanitized env %q, got %q", want, res.Output)
	}
}
